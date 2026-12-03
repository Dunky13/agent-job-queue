# Drain restart test flake

## Symptoms

`TestRealDaemonDrainQueuedCallerSurvivesRestartAndRunsAfterUndrain` failed twice on `macOS tests (macos-15-intel, core-2)` with `the restarted queue must be paused with the queued job not started: <nil>`:

- Run 46476428205, attempt 1 (main at ed29b37).
- Run 47098665737 (main at dc511ff).

## Root cause

The test was out of date. Since #110, a default-lane caller whose job is queued withdraws it when the restarted queue comes up paused, and runs the command itself. [Upgrade recovery](../upgrade-recovery.md) documents this for a drain too. The test still required the job to wait for `undrain`, so it passed only when its check ran before the caller noticed the pause. The product was not changed.

## Fix

The test is now `TestRealDaemonDrainQueuedCallersSurviveAPausedRestart`. It waits for each documented result instead of checking early:

- The default-lane caller runs its command outside the queue, once, with its exit status.
- A queued lane job stays queued until `undrain`, then runs once.

A job with no caller attached also waits for `undrain` or `resume`. The old test never covered that case and this one does not either.

No timeout changed. The entry in `scripts/backend-test-weights.tsv` was renamed.

## Evidence

Local Apple Silicon, race build:

| Check | Result |
| --- | --- |
| Old test with a 3 s sleep before its check | 5 of 5 failed with the CI message; the caller's output showed the withdrawal |
| New test | 20 of 20 passed |
| New test, `GOMAXPROCS=1` | 10 of 10 passed |
| New test at background priority (`taskpolicy -b`) | 10 of 10 passed |
| New test, lane callers changed to attempt a withdrawal | 5 of 5 failed, as wanted |
| New test, that change plus a daemon that allows a lane withdrawal | 5 of 5 failed, as wanted |

Not checked locally: Intel hardware.
