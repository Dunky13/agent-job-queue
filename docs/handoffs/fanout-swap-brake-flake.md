# Fan-out acceptance flake: the swap brake restarted by a slow controller tick

Test: `TestRealDaemonTwelveSmallConfidentJobsReachHighConcurrencyQuickly` (`internal/backend/scheduler_acceptance_test.go`). Failure seen on `macos-15-intel` core-3, run 51860466690, job 160334164368 (PR #231).

## Result

- The brake was engaged by its missing-history rule, not by swap. That is deduced from the code, not observed in the log (see Evidence). The test's controller reads a fixture host that reports zero swap, and its brake is released before the test starts, so the only way it re-engages is a sample more than 10 s after the previous one, or a sample that is earlier on the wall clock.
- The most likely source of a gap is the product's own tick: it did work proportional to the number of running jobs (two `ps -axo` listings per job and one acquisition of the lease lock per job) and it waited for coordination locks that workers poll every 500 ms, holding one of them across a daemon request, with a lock timeout of 10 s that is the same size as the gap that restarts the brake. The review measured every slow local tick as a lock wait (258 to 356 ms). The gap in CI was never measured, so the link from this to the CI failure is an inference.
- Product changes in this PR: both listings per tick, not per job; a tick that waits at most 1 s for each lock and otherwise skips admission; workers that no longer hold `lease.lock` across the daemon request; lock polling that backs off from 1 ms instead of 50 ms steps; a brake that measures time on the steady clock; and decision wording that no longer says "swapping" while the brake only observes.
- The first version of this PR bridged a stall in the test (`calmThrough`). That is removed: the acceptance test now exercises the real product path, and the diagnostics below name a gap if one recurs.

## Evidence

- The host is already deterministic. `startAcceptanceController` builds `NewController(gate, NewResourceSampler(root, &admissionFixtureBackend{...}))`; the fixture reports `swapUsedBytes`, `swapInBytes` and `swapOutBytes` as 0 and a fixed pressure, and `releaseBrake` pre-feeds a calm minute. Real host swap, a cumulative-counter artifact or a first-sample artifact on macOS Intel never reaches that controller.
- The decision for an engaged brake was the fixed "Waiting for swapping to settle" whatever the brake's reason, so job 4's line in the CI log read like swapping although the brake was observing.
- What the CI log shows (from the independent review of this PR): the test started at 23:06:38.4 and the grants expire at about 23:06:58.7, so they were issued about 10.3 s into the test (the `expiresIn` spread across jobs is capture order, each line computing it later than the last). The failing-state process ages show the workers of jobs 2 to 11 started between 06:48 and 06:51 and their commands between 06:52 and 06:59, so going from grant to command took 4 to 10 s and job 10 started at its grant's expiry. Slow worker start-up on an overloaded runner explains job 4's missing grant by itself and is not evidence of a stalled controller.
- The 72.77 s is about 7 s of setup, the 60 s `acceptanceWaitStartedExplained` deadline and about 3.5 s of dump. It does not need a stall to explain it.
- Two paths hold job 4 once the brake is engaged: the controller's own decision, and the worker's claim, which refuses a published engaged brake or a published `sampledAt` older than 10 s (`schedulingPermit`, `scheduler.go`). The log cannot tell them apart.
- The log cannot tell a slow tick from a wall clock step either; it has no timestamp of a gap. Both restart the old brake: it ordered samples by wall time, so a step backwards of any size, or forwards by more than 10 s, restarted it for 60 s with the host observed throughout.
- Mechanism, reproduced by injection (not a CI measurement): a 12 s sleep placed in the controller's tick loop before the resume made the old test fail after 62 s with the brake "Observing swap activity ...", job 4 `Queued`, and the log line "the released swap brake engaged again ... after a 12.166s gap". The injection was removed.
- Cost of a tick, measured on an idle 12-core Apple Silicon Mac with 12 running jobs (the reviewer measured 678 ms and 22 `ps` spawns at fan-out before this PR's first change). Sampling every group is about 20 ms in total. The rest of a 400 to 650 ms tick was waiting for the global locks, which were polled in 50 ms steps while 12 workers polled `lease.lock` every 500 ms and held it across a daemon request; the review measured `scheduling.lock` 305 ms during submission, `lease.lock` 356 ms at fan-out and 258 ms when jobs finished, each in a slow tick, and ticks without a lock wait at 150 to 170 ms. After this PR the longest tick of five fan-out runs on the same Mac was 244 to 418 ms (it was 500 to 650 ms before the lock changes). In production the tick runs every 2 s, so a starved tick is a brake gap.

## What changed

1. Both process listings per tick, not per job. `ResourceSampler.Groups` samples every running job's group together: one table before the reads and one after the last, from `ps -axo` (macOS) or `/proc` (Linux) through the optional `ProcessLister` interface. A failed listing is the answer for every group instead of a retry per job. The read after sampling is a fresh table, so the ownership check ("changed during sampling") is what it was. `Controller.Tick` reads the groups once after validating the markers (`sampleGroups`), and `SampleRun` uses that sample. Windows has no table to share: a backend without `ProcessLister` is asked for each group's members before and after its read, which is two Job Object queries per group per tick (cheap, but linear in the jobs).
2. One lock acquisition for marker validation (`validateMarkers`), released before any sampling. It was one per running job.
3. Bounded lock waits in the tick (`controllerLockWait`, 1 s each, three at most). A busy lock ends the tick without admission (`skipAdmission`): the tick has already sampled the host and the brake has seen it, nothing is granted or started (fail closed), no status is published, the skip is logged, and grants already published keep their 10 s expiry. The next tick starts on schedule, so the lock wait can no longer open a brake gap. Rule recorded in the ADR 0006 amendment.
4. `AcquireLease` no longer holds `lease.lock` across the daemon request. When the permit needs the queue it reports `errPermitNeedsSnapshot`, the lock is released, the snapshot is read, and the whole check runs again under the lock. The slot members change only under that lock, so the count the permit uses is exact; the snapshot is as old as a daemon round trip, as the daemon's state always is by the time it is read. `scheduling.lock` stays held across a submission request: installers and queue changes use it as "a queue change is running", so dropping it is not safe without a design of its own.
5. `LockPrivate` waits with a backoff from 1 ms to 20 ms (`lockPollStep`) instead of fixed 50 ms steps. Not a blocking `flock`: neither macOS nor Linux promises fair waiters, and a blocking wait cannot be cancelled by the operation's context without a helper goroutine.
6. The brake's clock. `swapSample.at` is the sampler's steady clock. A sample is `skipped` when the wall clock ran ahead of the steady clock by more than `maxClockDrift` (1 s) since the previous sample. Go's steady clock stops during sleep on macOS (`mach_absolute_time`) and Linux (`CLOCK_MONOTONIC`), so a sleep of any length is missing history there; on Windows it counts sleep, so a sleep under 10 s is not noticed (not before either) and a longer one restarts the brake through the 10 s gap rule. A forward step of the wall clock reads like a sleep; a step backwards no longer restarts the brake. The spec (`learning-adaptive-redesign.md`, "Restart") says restart means a controller start or restart; the 10 s gap rule is an implementation reading of "missing history never reads as calm" and stays. ADR 0006 amended.
7. Wording. `admissionContext.brakeObserving` carries the brake's reason; an observing brake gives `decisionBrakeObserving` ("Waiting for the swap brake to finish observing"), real swapping keeps "Waiting for swapping to settle". Both are in `resourceShortages`, so hogs are still named when jobs are held by either, as before. The claim path passes the same fields and discards the text. No Swift, Rust or C# fixture carries decision text, so none changed.
8. Diagnostics. The acceptance controller logs every tick longer than its interval (the first 25, then a count), the longest tick, any brake re-engagement with its gap and reason, and the duration of a tick that failed. The stalled-state report prints the brake.

## Tests

- `TestGroupsReadTheProcessTableTwiceForAnyNumberOfGroups` (1 and 12 groups: two tables, no per-group reads; a backend without a table is asked 4 times for 2 groups), `TestGroupsCheckOwnershipAgainstATableTakenAfterTheReads`, `TestGroupsShareAFailedProcessTable`.
- The fan-out test asserts at most two process tables per tick and no per-group reads while 12 jobs run, through the real daemon and the platform's real `resourceProcessTable` (not on Windows, which has none).
- `TestControllerSkipsAdmissionWhenALockStaysBusyAndStillSamplesTheHost` (for `scheduling.lock` and `lease.lock`: the tick returns within a bound far below the lock's own timeout, the brake has the host sample, nothing is admitted, the other lock is released, the next tick admits). Fails with unbounded waits.
- `TestAcquireLeaseDoesNotHoldTheLeaseLockAcrossTheDaemonRequest`: the lease lock is free while the snapshot is requested. Fails if the request runs under the lock.
- `TestLockPollStepBacksOffFromAMillisecond`.
- `TestControllerRestartsTheBrakeOnASleepButNotOnAWallClockStepBack` drives the controller's own clocks, so it fails if the `skipped` wiring in `Tick` is dropped. `TestClocksSkipped...` and `TestSwapBrakeRestartsOnASkippedSample...` cover the rule and the brake.
- `TestResourceDecisionNamesWhyTheBrakeHolds`, and the updated headroom and hog tests.
- Not added: a count of lock acquisitions per tick.

## Siblings

- Every other controller test uses a fake sampler backend, so none reads real host swap or pressure. The tests that sample the real host (`monitor_linux_test.go`, `monitor_windows_test.go`, `main_windows_test.go`) test the sampler and do not drive admission.
- The two acceptance tests that keep the brake engaged on purpose (`startAcceptanceControllerWithBrake(..., true)`) are unchanged.

## Not verified

- The length of the CI tick that restarted the brake, or whether it was a tick at all and not a wall clock step. Nothing in the log or in this PR observes it.
- How long `ps -axo`, the daemon request and the lock waits take on the hosted Intel runner, and how long a worker's request takes under real load.
- Windows and Linux runtime behaviour of the sampler and the lock changes beyond compile and vet; the real-daemon acceptance run was on macOS.
- The controller still holds `scheduling.lock` and `lease.lock` across its own daemon requests (`ActiveSnapshot` and `start`) while it admits. That is bounded for the workers by nothing but the daemon's answer time; it was not changed.

## Next steps

- Independent re-review, then ready and merge.
- If the flake recurs, the log carries the longest tick, every tick over the interval, any skipped tick ("Scheduler tick skipped") and any brake re-engagement with its gap.
