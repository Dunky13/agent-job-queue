---
status: accepted
---

# Pre-Go installs are not upgraded

The queue moved to Go on 2026-10-20. Setup still carried a second installer for what came before: it drained and imported Pueue, parsed Python source to find the shared lease, retired the virtual environment and rewrote `pueue.yml`. The owner decided to remove that. A pre-Go user reinstalls from the DMG.

Setup, recovery and removal now refuse a pre-Go install before they change anything, and name the [removal steps](../install.md#remove-a-pre-go-install). An install is pre-Go when the account has no `installation.json` and no `queue.sqlite3`, and has `agent_heavy.py`, saved Pueue state or a `pueued` launch agent. Every Go install has one of the first two, so leftovers of an earlier Pueue move are ignored.

## Consequences

- `pueue.yml` is no longer read or written. A fresh install never created it, and the rewrite only changed a callback that `pueued` runs.
- The callback and phone access recoveries are gone, with `cancel-job`, `reset-callback`, `--recover disable-phone-access`, which could no longer succeed, `--disable-phone-access`, `--keep-custom-callback` and `--expected-revision`, and the native controls for them.
- A Homebrew cask removal once deleted the menu launch agent without unloading it. Setup no longer adopts that job; it refuses until a logout or restart clears it.
- Upgrades from older Go builds stay: launchd definitions, relocation and pending installations. Live handover stayed too until [ADR 0012](0012-retire-live-handover-resume.md). "Legacy" in the code that remains means those.
- These names stay because current installs hold them: `legacy-slot.json`, `AGENT_HEAVY_LEGACY_SLOT`, `AGENT_HEAVY_CONFIG` with its `pueue.yml` default (service definitions from older Go builds carry it, and plugins live beside it), and `pueue/task_logs` for imported history.
- A queue import that an older build wrote but no daemon ever read (`legacy-queue-import.json`) is no longer imported. The file is left in place.

## Considered options

- Keep the migration behind a minimum version. It keeps the code and its tests for an install base that had nearly two months to upgrade.
- Ignore old installs and set up beside them. Two queues would then share one machine and one set of command wrappers.
