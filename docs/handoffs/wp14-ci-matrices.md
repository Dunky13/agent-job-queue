# WP14 CI matrices

Spec: [cross-platform desktop](../specs/cross-platform-desktop.md), WP14. Decisions: [ADR 0013](../adr/0013-native-desktop-app-per-platform.md) D3 (support floor, arm64 as a stretch goal).

## Result

- **Audit of `ci.yml`.** No job has a path filter, a job-level `if:` or `continue-on-error`; the only conditional steps are cache saves and evidence uploads. `ci-required` needs every job and accepts `success` only, so a job GitHub skips (a failed `needs`, an empty matrix) turns the aggregate red. Existing tests already pinned the first three and the Windows runners. The gaps were the Linux jobs: their distributions and scopes, their commands and their runners were not pinned, and no test refused a matrix `include` or `exclude`.
- **Closed in `internal/tooling/workflow_test.go`.** `TestWindowsAndLinuxJobsCoverTheSupportedMatrix` pins, for every Windows and Linux job, the runner, the distributions (by name and by digest), the scopes, the command that tests the platform, and the absence of `include` and `exclude`; `linux-app-deny` must still run cargo-deny. `TestRequiredCheckTreatsASkippedJobAsAFailure` pins the aggregate. Dropping archlinux from `linux-app` fails the first one (checked by hand).
- **arm64 is deferred.** `windows-11-arm` and `ubuntu-24.04-arm` are not added: the owner's brief does not put arm64 in scope and ADR 0013 D3 calls it a stretch goal. The spec's WP14 row and parity matrix say so; it needs an owner decision, then a runner entry per job.

## Evidence: a deliberately broken change fails each required job

Throwaway pull request #206 (scratch branch `scratch/wp14-deliberately-broken`, based on this branch) broke one area at a time in a single commit. It was never merged; it is closed and its branch deleted. One CI run, [50596711217](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217): 15 jobs red, 46 green, 1 skipped, and `ci-required` red.

| Breakage | Job that went red | Why it failed |
|---|---|---|
| A Go test that fails only on Windows (`internal/paths`, `TestWindowsDeliberatelyBroken`) | [Windows tests (windows-2022, other)](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122309377), [Windows tests (windows-2025, other)](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122309440) | `--- FAIL: TestWindowsDeliberatelyBroken`; the Linux and macOS Go jobs of the same package stayed green |
| A Go test that fails only on Linux (`TestLinuxDeliberatelyBroken`) | [Linux tests (ubuntu-24.04, https)](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122308888), [(debian:13, https)](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122309012), [(fedora:45, https)](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122309406) | `--- FAIL: TestLinuxDeliberatelyBroken` |
| A Rust test (`linux/tests/deliberately_broken.rs`) | [Linux app (native)](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122309189), [(debian:13)](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122309274), [(fedora:45)](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122309219), [(archlinux)](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122309351) | `test deliberately_broken ... FAILED` on all four environments |
| A C# test | [Windows app tests (windows-2025)](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122309216) | `DeliberatelyBrokenTests.ThisTestIsBroken [FAIL]` |
| The installer (the `[UninstallDelete]` section removed, leaving an invalid section tag) | [Windows installer acceptance (windows-2025)](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122309122) | ISCC: "Invalid section tag" while building the installers, so it is a compile failure, not one of the acceptance's own assertions. Those have each passed on real changes |
| The AppStream metadata (`<summary>` removed) | [Linux packages (build and lint)](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122309165) | `appstreamcli`: `component-summary-missing`; the six `Linux package (...)` jobs that need it were skipped ([one entry](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156124870028)), and a skipped job fails the aggregate |
| The winget manifest (`Architecture: sparc`) | [winget manifest (windows-2025)](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122309039) | `winget validate`: schema error on `Architecture` |
| Collateral: the one-line Windows test file was not gofmt-clean | [Lint](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122308882) | "Go files need formatting" |
| The aggregate | [ci-required](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156143074152) | red |

## Not done

- arm64 runners (deferred above).
- The installer break fails at compile time rather than in an acceptance assertion; the assertions themselves are exercised by the passing acceptance on every change.
- The scratch run broke Windows, Linux and the two packaging jobs only; macOS jobs are outside WP14.

## Next

1. The owner decides on arm64; then add the runner entries and extend the pins in `TestWindowsAndLinuxJobsCoverTheSupportedMatrix`.
