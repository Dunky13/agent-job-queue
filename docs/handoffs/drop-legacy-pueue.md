# Drop the pre-Go upgrade path

## Goal and scope

Remove the Pueue, Homebrew-era and Python-era migration and upgrade paths, as the owner decided. A pre-Go user removes the old install and reinstalls from the DMG ([ADR 0011](../adr/0011-pre-go-installs-reinstall.md)). This follows the "Legacy Pueue migration" row in [cut-pass.md](cut-pass.md) and sits on `dunky13/cut-pass`.

Current Go install, upgrade, repair, uninstall, live handover, relocation, Sparkle and DMG flows are meant to behave as before.

## `pueue.yml`

No Go installer ever created it: the pre-bundle `writeConfig` returned early without a file, and a fresh install only checked that it was absent. The one write on an upgrade changed a callback that only `pueued` runs. Both the read and the write served Pueue alone, so both are gone.

## What a pre-Go user sees

Setup stops with **Remove the old install, then reinstall**, says what it found, says nothing was changed and links [the removal steps](../install.md#remove-a-pre-go-install). Recovery and `--unregister-services` refuse with the same message.

## Cut

- Pueue drain, snapshot reading, job cancellation, import (`importLegacy`) and callback rewrite and review.
- Python detection, runtime retirement, lease parsing from Python source, Python service definitions and CLI wrappers, the phone access recovery.
- Adoption of a menu job orphaned by a Homebrew cask removal, and the installer's Homebrew environment.
- `--recover disable-phone-access` with its `remote-migration` issue: after the cut neither path to it could succeed.
- The process-list host query and `installLoadedPID`, which only those paths used.
- The matching native controls: `cancel-job`, `reset-callback`, configuration revisions, `--keep-custom-callback` and the pre-report phone access button.
- `gopkg.in/yaml.v3` is out of the shipped executables. It stays in `go.mod` because `internal/tooling` tests parse workflows with it.

## Kept

- Older Go builds: their launchd definitions, service backups and restoration, live handover, relocation and pending installations.
- `legacy-slot.json`, `AGENT_HEAVY_LEGACY_SLOT`, the `pueue.yml` default of `AGENT_HEAVY_CONFIG` and `pueue/task_logs` for imported history.
- `PUEUE_*` stays excluded from job environments and learning identities, so existing learning variants do not change.
- Release recovery scripts still recognize the old `Verify Homebrew delivery` job name in past CI runs.

## LoC before -> after

Measured against `84553e4`.

| Area | Lines before -> after |
|---|---|
| Go | 33465 -> 32019 |
| Go tests | 50395 -> 48606 |
| Swift | 7126 -> 7074 |
| Swift tests | 7886 -> 7792 |
| Total | 98872 -> 95491 |

## Validation

Run through `agent-heavy` with `GOTOOLCHAIN=go1.26.11`, after the independent review's fixes.

| Step | Result | Seconds |
|---|---|---|
| lint (includes `check-source`, vet, ShellCheck, actionlint) | PASS | 12 |
| go core-1 / core-2 | PASS / PASS | 210 / 211 |
| go https / installer | PASS / PASS | 62 / 83 |
| go tooling 1 / 2 | PASS / PASS | 212 / 200 |
| test-native | PASS | 119 |
| bootstrap UI | PASS | 27 |
| build-app | PASS | 90 |
| test-installer | PASS | 122 |

`build-go` (28 s), the Linux queue-preview and queue-tool builds and `test:web` passed before those fixes, which touch neither.

NOT-COVERED: hosted CI, Intel hardware, `govulncheck`, `test:browser` and the resume and menu bar UI suites (no dashboard or queue window changes), `test-dmg`, a real pre-Go install (the refusal is tested with private fixtures), and a Sparkle update from the previous build.

## PR notes

- The setup window loses the legacy callback caption, the job cancellation button and the standalone phone access button. Those states can no longer be produced, so there is no before and after pair; the new refusal is an ordinary issue card.
