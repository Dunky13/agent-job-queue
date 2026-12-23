# WP14 CI matrices

Spec: [cross-platform desktop](../specs/cross-platform-desktop.md), WP14. Decisions: [ADR 0013](../adr/0013-native-desktop-app-per-platform.md) D3 (support floor, arm64 as a stretch goal).

## Result

- **Audit of `ci.yml`.** No job has a path filter, a job-level `if:` or `continue-on-error`; the only conditional steps are cache saves and evidence uploads. `ci-required` needs every job and accepts `success` only, so a job GitHub skips (a failed `needs`, an empty matrix) turns the aggregate red. Existing tests already pinned the first three and the Windows runners. The gaps were the distro jobs (`linux-distro-tests`, `linux-app`, `linux-package-tests`, `linux-repo-tests`): their distributions, commands and runners were not pinned, and no test refused a matrix `include` or `exclude`.
- **Closed in `internal/tooling/workflow_test.go`.** `TestWindowsAndLinuxJobsCoverTheSupportedMatrix` pins, for every Windows and Linux job, the runner, the distributions (by name and by digest), the scopes, the command that tests the platform, and the absence of `include` and `exclude`; `linux-app-deny` must still run cargo-deny. `TestRequiredCheckCoversEveryValidation` pins the whole aggregate script and its `RESULTS` input. Dropping archlinux from `linux-app` fails the first one (checked by hand).
- **arm64 is not in scope, owner decision pending.** `windows-11-arm` and `ubuntu-24.04-arm` are not added: the owner's brief does not put arm64 in scope and ADR 0013 D3 calls it a stretch goal. The spec's WP14 row and parity matrix say so; it needs an owner decision, then a runner entry per job.

## Evidence: a deliberately broken change fails each required job

Three throwaway pull requests (#206, #210, #212) broke one area each; none was merged, all are closed and their branches deleted.

**Run 1** (#206), [50596711217](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217): 15 jobs red, `ci-required` red ([job](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156143074152)).

| Breakage | Red job | Why |
|---|---|---|
| Go test failing on Windows only | Windows tests (windows-2022, `other`) [156122309377](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122309377), (windows-2025, `other`) [156122309440](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122309440) | `--- FAIL: TestWindowsDeliberatelyBroken` |
| Go test failing on Linux only | Linux tests (ubuntu-24.04, debian:13, fedora:45; `https`) [156122308888](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122308888) and two more | `--- FAIL: TestLinuxDeliberatelyBroken` |
| Rust test | Linux app, all four environments, e.g. [native 156122309189](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122309189) | `test deliberately_broken ... FAILED` |
| C# test | Windows app tests [156122309216](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122309216) | `ThisTestIsBroken [FAIL]` |
| AppStream metadata (`<summary>` removed) | Linux packages (build and lint) [156122309165](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122309165) | `component-summary-missing`; the package-test jobs that need it were skipped, which also fails the aggregate |
| winget manifest (`Architecture: sparc`) | winget manifest [156122309039](https://github.com/Dunky13/agent-job-queue/actions/runs/50596711217/job/156122309039) | schema error on `Architecture` |

**Run 2** (#210), [51294773720](https://github.com/Dunky13/agent-job-queue/actions/runs/51294773720): the jobs run 1 left green, 14 red, `ci-required` red ([job](https://github.com/Dunky13/agent-job-queue/actions/runs/51294773720/job/158554122793)).

| Breakage | Red job | Why |
|---|---|---|
| The launch check (`pages -eq 9` made `10`) | Windows app build and launch [158454655081](https://github.com/Dunky13/agent-job-queue/actions/runs/51294773720/job/158454655081) | `queue-light: 9 pages, expected 9` (the message still prints the original constant; the check now wants 10) |
| The supervisor acceptance (the quit scenario expects `forced`) | Windows app supervisor acceptance [158454655172](https://github.com/Dunky13/agent-job-queue/actions/runs/51294773720/job/158454655172) | `supervise ended 'graceful', expected 'forced'` |
| The installer: `[UninstallDelete]` really removed (the section is empty) | Windows installer acceptance [158454655198](https://github.com/Dunky13/agent-job-queue/actions/runs/51294773720/job/158454655198) | `uninstall left renamed images: [...agent-heavy.old-...exe ...]`, from the standard-user case, so the assertion itself went red, not the compile |
| A denied crate (`serde` banned in `linux/deny.toml`) | Linux app dependencies (cargo deny) [158454655281](https://github.com/Dunky13/agent-job-queue/actions/runs/51294773720/job/158454655281) | `error[banned]: crate 'serde = 1.0.230' is explicitly banned` |
| Repository signing tampered (the apt `InRelease` and the rpm signing skipped) | Linux repository keys on fedora:45 and almalinux:10, e.g. [fedora:45 158454655318](https://github.com/Dunky13/agent-job-queue/actions/runs/51294773720/job/158454655318) | dnf: `FAILED  good: the good repository did not install the package` (`OpenPGP check ... has failed`). On the three apt distributions the harness itself stopped while building its fixtures (`sed: can't read .../InRelease`), so no apt client ran and those three reds are collateral; run 3 covers apt |
| A package that passes build and lint but cannot install (a dependency that does not exist, in the deb and rpm metadata) | Linux package on ubuntu:24.04, ubuntu:26.04, debian:13, fedora:45 and almalinux:10, e.g. [debian:13 158467562286](https://github.com/Dunky13/agent-job-queue/actions/runs/51294773720/job/158467562286), [fedora:45 158467562400](https://github.com/Dunky13/agent-job-queue/actions/runs/51294773720/job/158467562400) | `nothing provides agent-queue-nonexistent-dependency` (dnf), the unmet `Depends` (apt); Linux packages (build and lint) stayed green |

The Arch package job stayed green in run 2: its package is built from the `PKGBUILD`, not the nfpm metadata that was broken. Run 3 covers it.

**Run 3** (#212), [51325650933](https://github.com/Dunky13/agent-job-queue/actions/runs/51325650933): a narrower apt break and the Arch path. Both closed and deleted afterwards.

| Breakage | Red job | Why |
|---|---|---|
| The apt `InRelease` kept but altered after it was signed (`Components: main` changed) | Linux repository keys on ubuntu:24.04 [158559725524](https://github.com/Dunky13/agent-job-queue/actions/runs/51325650933/job/158559725524), ubuntu:26.04 [158559725495](https://github.com/Dunky13/agent-job-queue/actions/runs/51325650933/job/158559725495), debian:13 [158559725747](https://github.com/Dunky13/agent-job-queue/actions/runs/51325650933/job/158559725747) | All three print `FAILED  good: the good repository did not install the package`, the primary assertion. apt's own refusal is in each log: `BADSIG` on both Ubuntu jobs, and sqv's `Message has been manipulated` on debian:13. (`bad-package: refused, but not for the signature` also prints, first, only because the harness ran the scenarios in directory order; it now runs `good` first.) The rpm half was intact: fedora:45 and almalinux:10 stayed green |
| The generated PKGBUILD depends on a package that does not exist | Linux package (archlinux) [158574171110](https://github.com/Dunky13/agent-job-queue/actions/runs/51325650933/job/158574171110) | makepkg, `.SRCINFO` and namcap passed (namcap only warned); `pacman -U` stopped with `error: failed to prepare transaction (could not satisfy dependencies)`. The other five package jobs stayed green: this break lives in the PKGBUILD only |

`ci-required` was not waited for in run 3: the macOS queue held it for hours, and the aggregate was shown red in runs 1 and 2.

## Not done

- arm64 runners (not in scope, owner decision pending).
- Lint went red in run 1 as collateral, not as a planned break: the one-line broken test file was not gofmt-clean. In run 2 Lint (like seven other macOS jobs) was cancelled because no hosted runner picked it up; it never ran.
- The scratch runs broke Windows, Linux and the two packaging jobs only; macOS jobs are outside WP14.

## Next

1. The owner decides on arm64; then add the runner entries and extend the pins in `TestWindowsAndLinuxJobsCoverTheSupportedMatrix`.
