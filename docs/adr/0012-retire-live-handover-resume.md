---
status: accepted
---

# Retire finishing a live handover

PR #67 (build 220, 2026-11-03) stopped setup from starting a live handover but kept the code that finishes one an older release left behind. This removes that code too: the installer journal resume, the daemon's receipt adoption and its `prepare-handover`, `commit-handover` and `cancel-handover` operations, the caller and worker handover follow paths, the client handover identity in submissions, runtime generations under `~/Applications/Agent Queue Runtimes`, and the setup branch that registered helpers with Service Management for a resumed build.

It was dead in practice:

- Only builds 150 to 212 (2026-10-27 to 2026-11-02) could begin a handover. Build 220 also removed `handover-capabilities` and `handover-status`, so no older installer can begin one toward a later build.
- A journal binds one exact target executable, itself one of those builds. Every app launch since build 220 runs setup, which either finished such a journal through `finish-pending-installation` or has refused with `pending-installation` since then. A released receipt from an earlier boot could not be finished by any build.
- Nothing else reached it: no native, script, remote or CI caller remains, and the managed resume test was the only content of the slowest CI partition.

## Consequences

- A leftover `live-upgrade.json` or `run/handover.json` is ignored. Setup no longer refuses on it, and the daemon starts with ordinary crash recovery: an unclean restart pauses the queue, running rows are re-verified with `VerifyGroupIdentity`, and an uncertain attempt is never retried. That replaces a daemon that exited 125 on every start.
- Leftover runtime generations are no longer reclaimed. Once no job from before the upgrade runs, `~/Applications/Agent Queue Runtimes` and `~/.local/share/agent-heavy/runtime-generations` can be deleted by hand.
- An older installer that still tries to resume gets "Unknown queue operation" for the handover operations, which it already reads as "use the drained path".
- Older callers still send `client_handover_protocol` and `client_handover_caller`; the daemon ignores them. The queue schema is unchanged. This keeps the [ADR 0005](0005-update-readopts-running-jobs.md) compatibility rules. Its runtime-generation fallback is gone, so a running worker must not execute files from the replaced bundle.
- The `installer` runtime partition is removed from CI and `scripts/test-go-runtime.sh`, and `TestInstallerPackagedLiveResume` from the packaged checks.
- Upgrades from older Go builds keep the drained path, relocation, pending installations and the retirement of launchd definitions ([ADR 0011](0011-pre-go-installs-reinstall.md)).

## Considered options

- **Keep resume for the six-day window.** It keeps about 2,200 lines of code and 3,500 of tests, and a CI job that took 15 of its 20 minutes on Intel, for journals that are already finished or cannot finish.
- **Keep a reader that deletes stale journals, receipts and generations.** Deleting a retained bundle safely needs the attempt and caller custody checks this removes. Ignoring the files fails closed through ordinary recovery, and the folders are visible to remove by hand.
