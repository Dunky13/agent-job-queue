# winget pin: 1.11 and 1.30 on windows-2025

## Cause

`winget manifest (windows-2025)` failed in [job 160552915678](https://github.com/Dunky13/agent-job-queue/actions/runs/51928769272/job/160552915678) with `Expected winget v1.11.*, found v1.30.320.` from `scripts/check-windows-toolchain.ps1`.

The brief assumed the `windows-2025` image had moved to winget 1.30, so the pin should move with it. The runs say otherwise: the image does not fix the winget version.

| Observation | Image | winget |
| --- | --- | --- |
| 30 jobs of the 100 most recent CI runs (03:03 to 09:55 UTC, 2026-12-26) | `windows-2025-vs2026` 20261213.340.1 | v1.11.510 |
| [job 160552915678](https://github.com/Dunky13/agent-job-queue/actions/runs/51928769272/job/160552915678), 09:37 | the same image version | v1.30.320 |
| [job 160555201897](https://github.com/Dunky13/agent-job-queue/actions/runs/51929547094/job/160555201897), 09:44, with the pin moved to `1.30.` | the same image version | v1.11.510 (the job failed) |

winget is the Store's App Installer (`...\WindowsApps\winget.exe`), not a tool the image installs; the image readme ([Windows2025-VS2026-Readme.md](https://github.com/actions/runner-images/blob/win25-vs2026/20261213.340/images/windows/Windows2025-VS2026-Readme.md)) does not list it. A machine that has taken the Store update reports 1.30.320; one that has not reports 1.11.510. So no single major.minor matches every runner, and the first change (pin `1.30.` only) failed the next run.

## Sources

- winget-cli v1.30.320 is a stable release (`prerelease: false`, 2026-12-08, [release](https://github.com/microsoft/winget-cli/releases/tag/v1.30.320)). Stable releases between the two: 1.11.400/430/510, 1.12.350/440/460/470, 1.28.190/240, 1.29.280/290/380.
- Manifest schema: winget 1.12 added schema 1.12 (the `Font` installer type). No later release notes mention a newer schema or a change to `winget validate` for the fields this manifest uses. 1.29 made validate compare file extensions case-insensitively and ordered installer-type preference (Nullsoft / Inno / EXE) independently of manifest order; neither affects one `inno` installer. The manifest stays at 1.10.0: it needs nothing from 1.11 or 1.12, and winget-pkgs accepts older schema versions.
- Image: the `windows-2025` label ran `windows-2025-vs2026` 20261213.340.1 in every recorded job (the log's `Runner Image` group).

## Change

`scripts/check-windows-toolchain.ps1` accepts `1.11.` and `1.30.`. Any other major.minor still fails, so a further jump surfaces here first and is added by a reviewed change. `distribution.yml` skips this check (`-SkipWinget`), so release builds are unaffected.

## Evidence

- Pin `1.30.` only: [job 160555201897](https://github.com/Dunky13/agent-job-queue/actions/runs/51929547094/job/160555201897) failed (`Expected winget v1.30.*, found v1.11.510.`).
- Both accepted: [job 160559676343](https://github.com/Dunky13/agent-job-queue/actions/runs/51930926493/job/160559676343) passed on v1.11.510: the template validates, the filled-in manifest validates, and the `Architecture: sparc` manifest is refused.

## Not verified

`winget validate` on **v1.30.320** has not run against this manifest: no job landed on a 1.30 machine after the change (about 1 in 31 so far). Until one does, accepting `1.30.` rests on the release notes. If such a job fails validation, the manifest needs a 1.30-compatible change; if it passes, nothing remains. A deterministic alternative is installing one pinned winget MSIX in the job, which is larger than this change and not done.
