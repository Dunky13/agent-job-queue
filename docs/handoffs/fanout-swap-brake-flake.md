# Fan-out acceptance flake: the swap brake restarted by a stalled controller

Test: `TestRealDaemonTwelveSmallConfidentJobsReachHighConcurrencyQuickly` (`internal/backend/scheduler_acceptance_test.go`). Failure seen on `macos-15-intel` core-3, run 51860466690, job 160334164368 (PR #231).

## Result

- Root cause: the test's controller is not swap-dependent (see below). A tick stall longer than 10 s on a loaded runner restarted the swap brake, which then held every extra job for a full 60 s observation window, longer than the test waits.
- Fix (test only): the acceptance controller bridges a stall with the calm samples its calm fixture host would have reported (`calmThrough`), so the brake it was started with released stays released. The assertion is unchanged: 12 of 12 started, peak 12, within four intervals of the resume.
- No product change. The product behaviour (missing history never reads as calm) is intended and is covered by `TestSwapBrakeTreatsAGapOrAnIncompleteSampleAsMissingHistory`.

## Evidence

- The host is already deterministic. `startAcceptanceController` builds `NewController(gate, NewResourceSampler(root, &admissionFixtureBackend{...}))`; the fixture backend reports `swapUsedBytes`, `swapInBytes` and `swapOutBytes` as 0 and a fixed pressure, and `releaseBrake` pre-feeds a calm minute. The real host's swap never reaches that controller, so the swap rate, a cumulative-counter artifact or a first-sample artifact on macOS Intel cannot be the cause.
- The only ways `swapBrake.observe` re-engages with zero swap are its history rules (`swap_brake.go`): a sample more than `brakeMaxSampleGap` (10 s) after the previous one, or a sample earlier than the previous one, calls `restart`, which engages with the reason "Observing swap activity before running jobs above the limit" and releases only after 30 s calm and 60 s of history.
- The decision text for an engaged brake is the fixed "Waiting for swapping to settle" (`resourceDecision`), whatever the brake's reason, so the CI log's `job 4` line read like swapping although the brake was observing.
- The CI timeline fits a stall. The grants of jobs 2, 3 and 5 to 11 were issued about 12 s into the test (`expiresIn` of about -47 s at capture, 10 s grant lifetime); job 4 had none and its worker was still before its command. A stall longer than 10 s expires an unclaimed grant (`resourceGrantSeconds`), restarts the brake, and the 60 s window ran past the test's 60 s wait (72.77 s total against 3 to 4 s normally).
- Reproduced deterministically, then removed: a 12 s sleep in the controller's tick loop, placed before the resume, makes the unfixed test fail after 62 s with `swap brake: map[engaged:true reason:Observing swap activity ...]`, job 4 `Queued` and the new log line "the released swap brake engaged again: ... after a 12.166s gap". With `calmThrough` the same stall passes (15 s, all 12 started, brake "Swap is calm").
- `TestCalmThroughKeepsAReleasedBrakeReleasedAcrossAControllerStall` pins the mechanism: a 30 s stall engages an unbridged released brake and does not engage a bridged one.

## Diagnostics added

- The stalled-state report prints the scheduler view's `brake` (engaged and reason).
- The acceptance controller logs, at test end, every tick after which a released brake was engaged again, with the gap since the previous tick and the brake's reason. If a runner ever shows a gap `calmThrough` cannot bridge (a wall clock stepped backwards), it is named there.

## Siblings

- Every `startAcceptanceController` and `startAcceptanceControllerEvery` caller with the brake released gets the same bridge. The two callers that keep the brake engaged on purpose (`startAcceptanceControllerWithBrake(..., true)`) are untouched.
- Every other `NewController` test uses a fake sampler backend (`admissionFixtureBackend`, `failingResourceBackend`, `scheduler_headroom` fixtures), so none reads real host swap or pressure. The tests that sample the real host (`monitor_linux_test.go`, `monitor_windows_test.go`, `main_windows_test.go`) test the sampler and do not drive admission.
- Brake holding extras when swapping is reported stays covered by `TestSwapBrakeEngagesOnSwapOutSwapInAndGrowth`, `TestControllerHoldsExtrasUntilTheRestartedBrakeHasObservedAWindow` and the real-daemon `TestRealDaemonFloorRunsUnderCriticalPressureTheBrakeAndOverHeadroom`.

## Noted, not changed

- "Waiting for swapping to settle" is also shown while the brake is only observing after a restart (and after a sleep or a stalled controller). Naming the brake's own reason in the decision would be clearer; it is a product wording change and out of scope here.
- A controller stall of more than 10 s in production, such as wake from sleep, holds extra jobs for about a minute. That is the designed behaviour.

## Next steps

- Independent review of this PR, then ready and merge.
- If the flake ever recurs, the log now carries the brake state and the stall gap.
