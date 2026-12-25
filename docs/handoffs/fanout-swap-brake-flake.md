# Fan-out acceptance flake: the swap brake restarted by a slow controller tick

Test: `TestRealDaemonTwelveSmallConfidentJobsReachHighConcurrencyQuickly` (`internal/backend/scheduler_acceptance_test.go`). Failure seen on `macos-15-intel` core-3, run 51860466690, job 160334164368 (PR #231).

## Result

- The brake was engaged by its missing-history rule, not by swap. That is deduced from the code, not observed in the log (see Evidence). The test's controller reads a fixture host that reports zero swap, and its brake is released before the test starts, so the only way it re-engages is a sample more than 10 s after the previous one, or a sample that is earlier on the wall clock.
- The most likely source of a gap is the product's own tick, which did work proportional to the number of running jobs: two `ps -axo` listings per job, and one acquisition of the global lock per job, a lock the workers poll for their leases. This PR makes that work constant per tick. The gap in CI was never measured, so the link from that work to the CI failure is an inference.
- Product changes in this PR: one process table per tick, one lock acquisition per tick for marker validation, a brake that measures time on the steady clock, and decision wording that no longer says "swapping" while the brake only observes.
- The first version of this PR bridged a stall in the test (`calmThrough`). That is removed: the acceptance test now exercises the real product path, and the diagnostics below name a gap if one recurs.

## Evidence

- The host is already deterministic. `startAcceptanceController` builds `NewController(gate, NewResourceSampler(root, &admissionFixtureBackend{...}))`; the fixture reports `swapUsedBytes`, `swapInBytes` and `swapOutBytes` as 0 and a fixed pressure, and `releaseBrake` pre-feeds a calm minute. Real host swap, a cumulative-counter artifact or a first-sample artifact on macOS Intel never reaches that controller.
- The decision for an engaged brake was the fixed "Waiting for swapping to settle" whatever the brake's reason, so job 4's line in the CI log read like swapping although the brake was observing.
- What the CI log shows (from the independent review of this PR): the test started at 23:06:38.4 and the grants expire at about 23:06:58.7, so they were issued about 10.3 s into the test (the `expiresIn` spread across jobs is capture order, each line computing it later than the last). The failing-state process ages show the workers of jobs 2 to 11 started between 06:48 and 06:51 and their commands between 06:52 and 06:59, so going from grant to command took 4 to 10 s and job 10 started at its grant's expiry. Slow worker start-up on an overloaded runner explains job 4's missing grant by itself and is not evidence of a stalled controller.
- The 72.77 s is about 7 s of setup, the 60 s `acceptanceWaitStartedExplained` deadline and about 3.5 s of dump. It does not need a stall to explain it.
- Two paths hold job 4 once the brake is engaged: the controller's own decision, and the worker's claim, which refuses a published engaged brake or a published `sampledAt` older than 10 s (`schedulingPermit`, `scheduler.go`). The log cannot tell them apart.
- The log cannot tell a slow tick from a wall clock step either; it has no timestamp of a gap. Both restart the old brake: it ordered samples by wall time, so a step backwards of any size, or forwards by more than 10 s, restarted it for 60 s with the host observed throughout.
- Mechanism, reproduced by injection (not a CI measurement): a 12 s sleep placed in the controller's tick loop before the resume made the old test fail after 62 s with the brake "Observing swap activity ...", job 4 `Queued`, and the log line "the released swap brake engaged again ... after a 12.166s gap". The injection was removed.
- Cost of a tick, measured on an idle 12-core Apple Silicon Mac with 12 running jobs (the reviewer measured 678 ms and 22 `ps` spawns at fan-out before this change). Sampling every group now costs about 20 ms in total; what remains of a 400 to 650 ms tick is waiting for the global lock, which is polled in 50 ms steps while 12 workers poll it for their leases (marker validation, the scheduling lock and the lease lock: three acquisitions per tick, whatever the job count). That wait is the part that can grow on a loaded runner; it no longer multiplies with the jobs.

## What changed

1. One process table per pass (`ResourceSampler.BeginPass`/`EndPass`, optional `ProcessLister` on the macOS and Linux backends). `Controller.Tick` opens a pass, so every `Group` call answers from one `ps -axo` (macOS) or one `/proc` scan (Linux), and a failed listing is the answer for the whole pass instead of a retry per job. Inside a pass the table also serves as the read after sampling; each process is still checked against its group when its counters are read (`getpgid` on macOS, `/proc` stat on Linux). Outside a pass `Group` reads before and after as it did. Windows reads a Job Object per group, which is one query, so it has no table to share.
2. One lock acquisition for marker validation (`validateMarkers`), released before any sampling. It used to be taken once per running job inside the tick's loop.
3. The brake's clock. `swapSample.at` is now the sampler's steady clock. A sample is `skipped` when the wall clock ran ahead of the steady clock by more than `maxClockDrift` (1 s) since the previous sample: the steady clock stops while the Mac sleeps, so this keeps sleep as missing history, and a forward step of the wall clock reads the same way. A step backwards no longer restarts the brake. Decision recorded in ADR 0006 (amendment under Consequences). The spec (`learning-adaptive-redesign.md`, "Restart") says restart means a controller start or restart; the 10 s gap rule is an implementation reading of "missing history never reads as calm" and stays.
4. Wording. `admissionContext.brakeObserving` carries the brake's reason; an observing brake gives `decisionBrakeObserving` ("Waiting for the swap brake to finish observing"), real swapping keeps "Waiting for swapping to settle". Both are in `resourceShortages`, so hogs are still named when jobs are held by either, as before. The claim path (`schedulingPermit`) passes the same fields; it discards the text. No Swift, Rust or C# fixture carries decision text (they carry the brake's own reason), so none changed; `hogs_test.go` covers both reasons.
5. Diagnostics. The acceptance controller logs every tick longer than its interval (the first 25, then a count), the longest tick, and any tick after which a released brake engaged again, with the gap and the reason. The stalled-state report prints the brake.

## Tests

- `TestGroupSamplingReadsOneProcessTablePerPass` (1 and 12 groups read one table and make no per-group reads) and `TestGroupSamplingSharesAFailedProcessTable`.
- The fan-out test asserts at most one process table per tick and no per-group reads while 12 jobs run, through the real daemon and the platform's real process table.
- `TestClocksSkippedOnlyWhenTheWallClockRunsAheadOfTheSteadyOne`, `TestSwapBrakeRestartsOnASkippedSampleAndKeepsOrderOnTheSteadyClock`, `TestResourceDecisionNamesWhyTheBrakeHolds`, and the updated `TestControllerHoldsExtrasUntilTheRestartedBrakeHasObservedAWindow` and hog tests.
- Not added: a count of lock acquisitions per tick.

## Siblings

- Every other controller test uses a fake sampler backend, so none reads real host swap or pressure. The tests that sample the real host (`monitor_linux_test.go`, `monitor_windows_test.go`, `main_windows_test.go`) test the sampler and do not drive admission.
- The two acceptance tests that keep the brake engaged on purpose (`startAcceptanceControllerWithBrake(..., true)`) are unchanged.

## Not verified

- The length of the CI tick that restarted the brake, or whether it was a tick at all and not a wall clock step. Nothing in the log or in this PR observes it.
- How long `ps -axo` and lock waits take on the hosted Intel runner.
- Windows and Linux behaviour of the new pass beyond the compile (`go vet` for both) and the Linux listing's code path; the real-daemon acceptance run was on macOS.

## Next steps

- Independent re-review, then ready and merge.
- If the flake recurs, the log now carries the longest tick, every tick over the interval, and any brake re-engagement with its gap.
