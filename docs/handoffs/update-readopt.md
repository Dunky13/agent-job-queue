# Updates re-adopt running jobs

## Symptoms and goal

An update waited for an empty queue (ADR 0004), which on a busy queue could mean hours. The goal (spec section 10, ADR 0005) is that an update drains intake, restarts the app and daemon, and the new daemon re-adopts the running jobs, so callers keep their output and exit status.

## Result

- `agent-heavy update-restart prepare --json | cancel` (`internal/backend/update_restart.go`). The daemon stops dispatching in memory, waits until no row is starting, and writes the private marker `update-restart.json` (version, boot, daemon identity, build, preparedAt, expiresAt). The CLI polls every 200 ms for up to 30 s; when it gives up it cancels and reports a failed cancel instead of claiming dispatch resumed. A prepare error also cancels.
- The next daemon resumes without pausing only for a valid marker: private regular file, same boot, unexpired, old daemon gone, understood version, build between `minimumAdoptableBuild` (390) and its own build. The build comes from `build-info.json`. Otherwise it logs why, removes the marker and pauses as before.
- After its first successful tick the daemon deletes the marker and forgets which rows it adopted, so only workers lost during the gap get the "worker lost during update" note (exit 125). A later death is an ordinary loss.
- Install-on-quit is declined by the app and takes the paused restart, because the app may stay closed longer than a marker's expiry.
- `QueueUpdateGate` in `native/AgentUpdates.swift` drains, prepares and installs without waiting for the queue; a failed or cancelled session runs `update-restart cancel` and logs a failure to do so.
- Review fixes: `token` removed from the marker, log-open and marker-removal errors reported on stderr, `minimumAdoptableBuild` set above the latest release build, spec 10.1 and ADR 0005 amended, `docs/updates.md` and `docs/updates.html` regenerated, the idle-gate sections of `docs/specs/sparkle-updates.md` marked superseded.

## Evidence

| Check | Result |
| --- | --- |
| `scripts/test-go-runtime.sh core-1`, `core-2`, `installer` through `agent-heavy run` | pass |
| `bash scripts/test-native.sh` through `agent-heavy run` | pass |
| `npm run test:web` | pass |
| Re-adoption with a private daemon: output written during the restart gap reaches the caller, exit status preserved, the queued job waits for the adopted job | `TestRealDaemonUpdateRestartReadoptsRunningJobs` |
| Worker lost in the gap, adopted set cleared after the first tick, prepared daemon starts nothing for 20 ticks, CLI refusal cancels and reports a failed cancel | `update_restart_test.go` |

## Remaining work

- The manual update record is still pending: install build N, run a long job, update to N+1 through Sparkle, and confirm the job keeps its output and exit status with the queue not paused. Nothing here ran a real Sparkle update.
- `minimumAdoptableBuild` must be at or below the first main build that contains this change. Check it against the actual build number before release (latest seen at review: 389).
- Not checked on Intel hardware or on screen (menu line "waiting for starting jobs").

## Next steps

1. Merge, let CI number the build, and confirm `minimumAdoptableBuild <= that build`.
2. Run the manual N to N+1 update and record the result here.
