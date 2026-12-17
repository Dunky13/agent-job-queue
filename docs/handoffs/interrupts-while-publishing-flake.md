# `TestRealDaemonWorkerSurvivesInterruptsWhilePublishing` missed its start deadline (daemon lock held across sysctl)

## Symptom

Hosted CI run 50150137068, job 154645386636 (`macos-15-intel`, backend shard 1/3, race), the first test of the shard on a docs-only PR: `acceptance_test.go:366: isolated queue condition did not become true before deadline`, empty private daemon output, FAIL after 9.03s. The job's worker never wrote the `worker` file within 8s. The client streams the job log and exits 125 when its job fails, so a worker that failed to start would also have ended the client; the old wait did not look at either. Other `TestRealDaemon*` tests in the same job ran in 0.2 to 8s, so the runner was not uniformly slow.

## Fixed cause (read from code, not observed)

`checkLeaseOwners` runs every second (`leaseOwnerCheckInterval`). It took `d.mu` and ran `d.bootIdentity()`, an exec of `sysctl` bounded by 5s plus the 1s `WaitDelay`, before it knew whether any lease existed. Every request and the 100ms tick need `d.mu`, so a slow first `sysctl` on a cold VM stalled submission and worker launch. A failure left the cache empty and was dropped when no lease existed, so it repeated every second under the lock and logged nothing. The first check lands about a second after start, when the test client submits.

The same class existed on four sibling paths, which also ran `ps` and `sysctl` under `d.mu`. All are fixed here.

## Fix

Rule: while the daemon serves, nothing under `d.mu` runs `ps` or `sysctl`, and nothing under it waits on a command (`launch` still starts the worker process under it, as main does). `queue_preflight.go` holds the mechanism.

- **Boot identity:** `resolveBoot` runs `sysctl` outside the lock, once from the owner loop at start and again each second only while unknown (one `sysctl` at a time; concurrent callers share a success; after a failure each waiter tries again in turn), and logs a failure through the existing once-a-minute limit. Only a success is cached, because the boot cannot change within a daemon process. `knownBoot` never runs a command and refuses while it is unknown.
- **Owner loop:** `ownerCheck` resolves boot, then `checkLeaseOwners` uses the cache and returns early when no lease has an owner.
- **Lease acquire:** the owner's `ps` runs in `gather`, before the request takes `d.mu`.
- **Prepare restart:** the daemon's own identity is computed outside the lock and cached (pid, group, birth and boot cannot change).
- **Cancel, kill, pause, resume:** `gather` reads the row and verifies the worker group outside the lock. `signal` consumes that verdict only if it is for the same row, attempt and worker group. Otherwise it returns `errQueueChanged` and signals nothing, and `serveControl` retries up to 8 times, gathering again before each relock so the retry sees the row as it is now. (An earlier version retried under the same lock with the stale gather, so a cancel that raced a worker's claim left the job cancelled but running; `TestServingCancelGathersAgainWhenTheWorkerClaimsAfterTheFirstGather` pins this.) The refusal and settled-row logic of `cancel-ownership-race.md` is unchanged, since only the source of the verdict moved.
- **Adopted rows after a restart:** `verifyRows` verifies each running row without a child outside the lock, just before each tick. A row with no verdict yet stays occupied and nothing is settled or signalled.
- **Start recheck:** `leaseStillFits` read the scheduling view, which ran `sysctl`, under the lock. It now uses `schedulingViewBoot` with the cached boot and refuses while unknown.
- Fail-closed holds: a missing verdict or an unknown boot identity refuses; nothing is decided on unverified ownership. Direct calls, as unit tests make, still verify inline because `d.serving` is false.

## Remaining hypothesis

The worker execs `ps` twice and `sysctl` twice before its command (`identityCommand`, 5s plus 1s `WaitDelay`, fail-closed to exit 125). If a cold first exec on a fresh VM exceeds that, the worker exits 125 and the client exits 125. This is unconfirmed. Nothing here proposes raising the bound or retrying.

## Diagnostics

On any failure the fixture records the processes descended from the daemon and the clients and the unfinished store rows, SIGQUITs the daemon and live clients so their stacks show the stuck state, waits for the daemon and each live client to finish its dump, then kills the groups started by the daemon or a client, plus recorded worker groups whose identity still verifies (so workers of an earlier daemon are not leaked). Process groups killed are every group a daemon or client started, including a launched but unclaimed worker, plus recorded worker groups whose identity still verifies. It prints the daemon log before the dump, the dump itself, the tail of each job log, each client's output (tailed), and any read error. This covers every wait in the file. A live job that never started is a symptom to explain from those stacks, not a cause.

## Validation

- `TestSlowBootIdentityDoesNotBlockRequests`: a held lease with a live owner, the cached boot cleared, a blocked stub; the owner check starts, a request needing `d.mu` is served within a bound, and the lease stays held afterwards. With `d.mu` put back around `resolveBoot` in `ownerCheck` it fails after 5s ("a request waited for the boot identity command"); it passes on the fix.
- `TestOwnerCheckWithUnknownBootRefusesAndKeepsLeasesHeld` and `TestStartRecheckNeverRunsTheBootCommandUnderTheLock`: with the boot unknown and a stub that fails the test if called, the owner check refuses and keeps the lease held, and the controller's start recheck refuses; the recheck test fails on the old `SchedulingView` call.
- `TestUnknownBootIdentityRefusesLeaseOwners`: an acquire with the boot identity unknown refuses with the cause (`sysctl timed out`) on lane `qa`, nothing is cached, and the retry succeeds.
- `TestServingLeaseAcquireNeedsItsGatheredOwner`, `TestServingSignalUsesTheGatheredVerdictOnly`, `TestServingTickVerifiesAdoptedRowsOutsideTheLock`: while serving, an ungathered request refuses, the gathered verdict gives the same refusals as the inline check, and a row without a verdict stays running until `verifyRows` supplies one.
- Not reproduced: the original failure did not recur in 40 sequential and 150 parallel runs (6 at a time, 24 CPU hogs, arm64, `-race`). The fix is argued from the code and tests, not shown to remove the hosted failure.
- Focused backend `-race` run and `scripts/validate.sh` with `GOTOOLCHAIN=go1.27.5`: results are in the PR description.
