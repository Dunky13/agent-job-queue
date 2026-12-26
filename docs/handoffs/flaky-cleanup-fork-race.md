# Cleanup fork-race test flake

## Symptom

`TestCleanupLeavesNoForkRaceStraggler` failed once on `macOS tests (macos-15-intel, core-2)` for a PR that does not touch the backend (run 51979461624, job 160712319246):

```
queue_corrupted_unix_test.go:666: cleanup 17: Cannot verify the owned process group; retaining its lock
```

Rounds 1 to 16 passed. The failing round took no 4 second wait, so the error came from the first check after the kill.

## Root cause: product bug

`Cleanup` verifies the group, SIGKILLs it, then polls `GroupExists` until the group is gone. Darwin answers the zero-signal probe `kill(-pgid, 0)` with EPERM while a group exists but none of its members can be signalled. That holds for zombies and for members still exiting. `groupExistsWith` accepts EPERM as "gone" only when the listing shows nothing but the same zombies (or nothing at all). A group the SIGKILL has just hit, with some members zombie and others still exiting (listed as non-`Z`), matches neither, so it returned the fixed "Cannot verify" error. `Cleanup` returned that error from its wait loop at once and kept the job's lock, although the group was about to disappear. A busy forking job on a slow host can hit this.

Ruled out:

- Pgid reuse: the message is the EPERM branch, which only runs on an existing group, and the marker's pid and birth checks come first.
- A forked-late member rejected as unknown: the member check lives in `verifyGroupIdentityBoot` and produces a different message ("Process group ownership cannot be verified...").
- A reaped member: the all-zombie and shrinking-zombie cases are already handled by `retainedZombieSubset`.

## Fix

- `groupExistsWith` returns the sentinel `errGroupLivenessUndecided` (same message) for that undecided EPERM case. Nothing else about the verdict changed: it still never reports the group gone and never lets a caller signal on it.
- `Cleanup`'s post-signal wait moved into `waitGroupDeparture`. An undecided verdict means "still leaving": the existing wait window (4 seconds after SIGKILL) keeps polling. If the window ends undecided, the error is returned and the lock is retained. Any other error still ends the wait at once. Verification before a signal, and the check after a failed signal, are unchanged and strict.

No timeout, sleep or retry count changed. The poll interval and window are the ones that were already there.

## Tests

- `TestGroupLivenessLeavingMembersAreUndecided`: a zombie plus a non-zombie member under EPERM is reported undecided, not gone.
- `TestWaitGroupDepartureOutlastsUndecidedVerdicts`: injected verdicts (undecided, undecided, gone) end without error.
- `TestWaitGroupDepartureFailsClosed`: a group that stays undecided to the deadline returns the error; any other error ends the wait on the first check.

## Not verified

- I could not reproduce the failure. On Apple Silicon, 1200 rounds of the flaky test (with and without CPU load) passed before and after the change. A probe loop saw EPERM in 135 of 150 kills, so the window is real, but its snapshot ran after the group was reaped and never saw the mixed zombie plus exiting state. That state is inferred from the XNU rule (EPERM when no member is signalable) and from the fixed message in the log, not observed.
- Hosted macOS Intel results are listed on the PR.
