# Linux client test: `a_status_this_app_does_not_understand_fails_visibly` flake

Failing run: CI run 51846987447 on main (01870f6f), job "Linux app (debian:13)", `linux/tests/client.rs:94`: `assertion failed: matches!(client.status(), Err(ClientError::Contract(_)))`, 8 passed, 1 failed. The same test passed on the PR's own CI and on Arch in later runs.

## Result

- Test harness fix only; `linux/src/client.rs` is unchanged. The client reports a spawn failure as `Unavailable("Could not start ...: Text file busy")`, which is correct.
- `linux/tests/client.rs`: the stand-in scripts are now written by `scripts()` (the former body of `controller`), and `a_missing_controller_says_so` calls it before it spawns.
- The failing assertion now prints the actual result (`other => panic!("{other:?}")`), like its sibling tests, so a recurrence names the variant.

## Root cause

The helper writes every stand-in script once under a `OnceLock`, so that no test forks while a script is open for writing (a forked child inherits the write handle until it execs, and Linux refuses to exec that file with ETXTBSY meanwhile). Every test that uses a stand-in waits on that lock. `a_missing_controller_says_so` does not use a stand-in, so it never waited: it spawns `/nonexistent/agent-heavy` immediately, concurrently with the initialising test's writes. If its child is forked while a script is open for writing and has not yet exec'd or exited when the initialising test (or one released by the lock) execs that script, the exec fails with ETXTBSY. `Client::run` maps a spawn error to `ClientError::Unavailable`, so the test saw `Err(Unavailable(..))` instead of `Err(Contract(..))`, and the bare `matches!` hid it.

## Evidence

- The CI log shows `a_missing_controller_says_so ... ok` and the failure on the same millisecond, about 1 ms into the run, and the 1.01 s run time belongs to the deadline test. So the failure was instant: not `Deadline` (8 s), not `Overflow`, and a stand-in that is a bare `echo` cannot exit nonzero (`Failed`). An instant spawn error is `Unavailable`.
- Mechanism, reproduced deterministically (debian trixie, rust 1.95): a thread forks a child with a slow `pre_exec` while a script is open for writing, the writer closes, then `Client::run` execs the script. Result: `Err(Unavailable("Could not start /tmp/mech-106: Text file busy (os error 26)"))`. That is exactly the value for which the CI assertion fails.
- The natural race could NOT be reproduced: 3000 runs of the two tests alone, and 2400 runs of the whole file (without the 1 s deadline test) across 6 parallel loopers on one CPU, before the fix, produced zero failures. The window is microseconds wide (the child lives from fork to a failed exec), so CI's one failure is a rare event, and the evidence that it is this event is the timing above plus the mechanism, not a captured ETXTBSY from CI (the old assertion did not print the value).
- After the fix, the same 2400-run stress also produced zero failures, which proves nothing by itself given the baseline; the fix is justified by construction: no child is forked before every script is closed.

## Sibling tests

- `linux/tests/manager.rs` has the same helper shape and all of its tests spawn only through `scenario()`, so it already waits; its per-run `build` file is data and is never executed.
- `linux/tests/locate.rs` has one test and no concurrency; `supervise.rs` and `contract.rs` write no executables; `gtk.rs` is a custom harness that writes none.

## Open

- If this test fails again, the panic now shows the variant. A `Text file busy` there would mean another forking path (not a test in this binary) overlaps the write.
