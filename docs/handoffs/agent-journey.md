# Agent journey fixes

## Result

Fixes from an audit of how agents use the queue on main.

- **Adaptive fan-out.** A confident running job or pending grant no longer holds extras back until it has two complete samples. Until its first complete measurement it reserves its whole margined predicted peak, on top of what the host already uses. A worker that joins the slot after a tick sampled reserves the estimate it was ranked with instead of the unknown reservation. Unknown and low-confidence jobs still block. Every confident extra that fits starts in the same interval, each reserving its full peak before the next is judged; the worker's recheck reserves current grants at their prediction. Confident estimates, exact or family, no longer take the cold-start 1 GiB and 2 core floor, because they rest on measured peaks with a 1.25 or 1.5 margin; estimates that are not confident keep it.
- **Restart pause.** Only a pause the operator chose passes commands through. The daemon marks the pause it takes after an unclean restart (crash, or an update installed at quit) in `state/restart-pause`, and the snapshot reports `pausedByRestart`. That queue accepts submissions, refuses `withdraw`, and callers wait until `resume` or `undrain`, which clear the mark. An operator pause already in place stays deliberate. This supersedes the restart case in [paused-queue-passthrough.md](paused-queue-passthrough.md).
- **`agent-heavy wait JOB_ID`** re-attaches to a queued, running or finished job, streams its log from the start and exits with its status. It installs no signal handlers, so stopping it never cancels the job. `run` prints the wait command next to the job ID.
- **Job stderr** still reaches the caller on stdout. Evidence: the daemon gives the worker one log file for both streams (`queue_daemon.go`, `cmd.Stdout = log`, `cmd.Stderr = log`), and `logs`, `wait`, the app and the phone view all read that one ordered log. Two streams cannot keep their relative order, so this is documented with the `sh -c 'tool --json > out.json'` workaround.
- **Agent instruction** uses the full `agent-heavy` path for `status` and says what to do on a tool timeout. The first instruction text is still recognized: install replaces it in place, remove removes it. PATH setup is documented.
- **Nested runs** inside a running queued job run inline in the outer job's slot. A marker that names no running job (for example a command run outside the queue) is refused as before; a nested `--lane` run exits 125.
- **Smaller fixes.** Admin command usage errors exit 2; `run` and `wait` keep 125, because wrapped tools often exit 2; `profiles` keeps its documented 125. The worker's limit recheck counts held leases. A worker waiting for admission reads as "Starting, waiting for its slot". Fixed mode's reason no longer says it is collecting history. Docs no longer claim the source revision splits variants.
- **Legacy owner.** The always-printed `Exclusive legacy owner` line is removed. The slot guard behind it stays, because a half-removed or corrupt slot still blocks every worker (AcquireLease fails closed); status, app and phone describe that state without calling it legacy. The `legacyOccupied` wire field keeps its name.

## Evidence

- Twelve 8-second confident jobs above limit 2, real daemon, production 2 s interval (an ad hoc run of the acceptance fixture): on main, peak 4 running and 48.4 s; with one start per interval, peak 6 and 28.5 s; with every fitting extra per interval, peak 12 and 11.1 s.
- `TestRealDaemonTwelveSmallConfidentJobsReachHighConcurrencyQuickly` (150 ms test interval): on main, 23 intervals from the floor to 12 running; now 3. `TestControllerStartsEveryFittingExtraInOneInterval` and `TestControllerCumulativeReservationStopsAtTheHeadroom` cover one interval.
- Restart pause: `TestRealDaemonCrashRetainsOwnershipAndPausesRestart`, `TestRealDaemonDrainQueuedCallersSurviveAPausedRestart`, `TestRealDaemonCrashKeepsAnOperatorPauseDeliberate`; the deliberate case stays covered by `TestRealDaemonPausedQueuePassesCommandsThrough`.
- `TestRealDaemonWaitReattachesToARunningAndAFinishedJob`, `TestRealDaemonNestedRunInsideAQueuedJobRunsInline`, `TestIntegrationUpgradesAnEarlierInstructionInPlace`, `TestSchedulingPermitCountsHeldLeasesAgainstTheLimit`.

## Remaining

- The app's paused banner does not yet tell the restart pause from an operator pause; the CLI does. That needs a wire field and fixture regeneration.
- Owner checks: a real crash or install-at-quit on the installed app, confirming callers stay queued, and re-saving agent instructions to pick up the new text.
