---
status: accepted
---

# Updates restart the daemon and re-adopt running jobs

This supersedes [ADR 0004](0004-update-restarts-only-an-idle-queue.md). ADR 0004 restarted the app for an update only when the queue was idle, because the restarted daemon paused the queue and a job that finished while no daemon ran left markers that blocked setup. PR #116 fixed the setup block. What remains is the unclean-restart rule (`queue_daemon.go:261`), which pauses the queue whenever jobs were running.

The worker is already the durable unit. It runs in its own process group, writes its output to a file, publishes its outcome to the queue store and does not follow the app's lifeline. The daemon tick already re-verifies running rows with `VerifyGroupIdentity` and settles dead ones. So an update now drains intake, asks the daemon to prepare a restart, and lets Sparkle relaunch. The daemon writes a private `update-restart.json` marker bound to the boot, the old daemon's identity and the drain's expiry. The marker records the old daemon's build. A new daemon that finds a valid marker from an adoptable build resumes without pausing and deletes the marker after its first successful tick. The existing tick then re-verifies running workers, and the exit code always comes from the store: the worker's published outcome, or 125 when it vanished without one. D5 also named `kqueue` `NOTE_EXITSTATUS`. That part is cut as unnecessary, because the tick notices a dead worker within 100 ms and the worker's own wait status is not the job's exit code. The prepare step stops dispatch only briefly: a cancelled or failed Sparkle session, or 10 minutes without a quit, resumes it and removes the marker. The app then releases its drain. Sparkle and the DMG are unchanged. The full sequence is in the [spec](../specs/learning-adaptive-redesign.md#10-in-place-updates-r18-r19-d5).

## Consequences

- An update no longer waits for an empty queue. Running jobs keep running and return their own exit status and full output to attached callers. Queued jobs wait for the few seconds of relaunch and setup.
- A missing, expired or foreign marker, or one from a build outside the adoptable range, falls back to the existing paused restart. A failure is therefore no worse than today.
- The previous build's worker and client meet the new daemon and store, so three compatibility rules bind every later change:
  - Queue store migrations stay additive at the same schema version, because `ensureQueueSchema` rejects unknown versions.
  - Daemon socket operations stay backward compatible.
  - A change that cannot keep either rule raises the daemon's `minimumAdoptableBuild`, so that one update takes the paused restart.
  - A running worker must not execute files from the replaced bundle. The runtime-generation fallback was retired by [ADR 0012](0012-retire-live-handover-resume.md).
- Install-on-quit takes the paused restart: the app declines Sparkle's immediate-install offer, so there is no prepare and no marker. The app may stay closed longer than a marker's expiry, so a marker written then could not be trusted.
- The idle-choice alert and its polling in `AgentUpdates.swift` are removed. `agent-heavy idle` stays because `drain --wait` shares it.
- Runs that span the restart are recorded as incomplete learning, as for any sampling gap.

## Considered options

- **Keep the idle gate.** It is safe, but an update on a busy queue waits hours, which the owner rejected (R19).
- **A long-lived runner process outside the bundle owns every worker.** It gives exact exit status and no adoption step. It needs a frozen protocol, its own versioning and an install location outside the app, which is a large packaging and notarization change.
- **Re-exec handover with descriptor passing.** This is what `queue_handover.go` did before PR #67, and it was retired because an app-supervised daemon cannot outlive the app. Workers write to files and the store, so no descriptors need passing.
