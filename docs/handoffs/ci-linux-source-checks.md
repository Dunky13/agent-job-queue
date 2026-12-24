# Lint, the vulnerability scan and the tooling tests on Linux

GitHub has been short of Apple Silicon macOS runners since December 23, and most cancelled CI runs were jobs waiting for one. Lint, the Go vulnerability scan and the tooling tests check source and scripts, not built binaries, so they move to `ubuntu-24.04`. What only a Mac can check stays on a Mac, on Intel runners.

## What moved and what stayed

| Job | Before | After | Why it stays on a Mac, if it does |
|---|---|---|---|
| Lint | macos-15 | ubuntu-24.04 | none: shellcheck is on the runner image, zsh comes from apt, actionlint 1.7.12 (the Mac runner's version) from `go install` |
| Go vulnerability scan | macos-15 | ubuntu-24.04 | none |
| Tooling tests, 3 shards | macos-15 | ubuntu-24.04 | the 88 tests that do not call a macOS tool |
| Tooling tests (macOS), new | part of the shards | macos-15-intel | 41 tests, `TestMacOS*`, `TestAppleSigning*` and `TestBuildApp*`, that run the signing, notarization and build scripts against the tools a Mac has. 16 of them failed on Linux when I ran the old shards there; the other 25 passed, and stay with their siblings |
| Go vet (darwin), new | part of Lint | macos-15-intel | `internal/backend/monitor_darwin.go` uses cgo, so no Linux cross-vet can read it; Linux `go vet` also skips the three other darwin-only files |

`scripts/test-go-tooling.sh` partitions the package: `test-go-tooling.sh SHARD` runs a third of the non-macOS tests, `test-go-tooling.sh macos` runs the macOS ones, and `validate.sh` runs both. A new test lands in one set or the other by its name, so none can go unrun (`TestGoToolingMacOSPartitionAndLinuxShardsCoverTheInventoryExactlyOnce`). `ci-required` needs both new jobs.

## Coverage compared

| | macOS before (run [50754718525](https://github.com/Dunky13/agent-job-queue/actions/runs/50754718525)) | Linux and Intel after (run [51594519196](https://github.com/Dunky13/agent-job-queue/actions/runs/51594519196), [51591319960](https://github.com/Dunky13/agent-job-queue/actions/runs/51591319960)) |
|---|---|---|
| Tooling tests | 127 top-level tests in 3 shards, 127 passed | 131: Linux shards 30 + 30 + 30 passed, macOS partition 41 passed, 0 failed, 0 skipped (the package gained four tests in between) |
| Lint | boundary check, gofmt, vet, eslint, shellcheck, zsh -n, actionlint | the same `scripts/lint.sh`; vet on Linux covers the Linux files, vet-darwin the darwin ones |
| Vulnerability scan | the CI command | the CI command, "affected by 0 vulnerabilities" on Linux |

## Each moved job still catches a broken input on Linux

Run in a Linux container (golang:1.26, shellcheck 0.10, zsh 5.9, actionlint 1.7.12, Node 26.12.1) with the repository copy modified:

| Input | Result |
|---|---|
| clean tree | `lint exit: 0`, the same checks as the Mac |
| an unformatted Go file | "Go files need formatting", exit 1 |
| a shell script with an unquoted variable and `$(ls)` | shellcheck SC2046, SC2086, SC2154, exit 1 |
| an unknown key in a workflow job | actionlint "unexpected key", exit 1 |
| a module pinned to `golang.org/x/net` v0.17.0 (HTTP/2 rapid reset), served with `http2.ConfigureServer` | govulncheck "affected by 6 vulnerabilities", exit 1 |
| the old tooling shards on Linux | 16 failures in the macOS-script tests, which is why they stay on a Mac |

## Darwin-only code

A vet error planted in `internal/remote/lan_darwin.go`: `go vet` on the Mac fails, `go vet` in the Linux container passes (it never reads the file). A `GOOS=darwin CGO_ENABLED=0` cross-vet from Linux would see `lan_darwin.go` but not `monitor_darwin.go`, so the darwin job stays.

## One difference to know

The Ubuntu runner's shellcheck is 0.9.0, the Mac runner's was newer. 0.9.0 reports SC2015 on two lines the Mac run accepted (`scripts/test-linux-package-inner.sh` and my own `validate.sh`); both are rewritten as `if` statements.

## Not done

- The Go vulnerability scan covers the packages as built for Linux. The four macOS-only files import only the standard library and `golang.org/x/sys/unix`, so no module they use goes unscanned (module advisories do not depend on the platform), but a standard-library vulnerability that only exists in macOS code paths would not be reported. `govulncheck` for `GOOS=darwin` from Linux does not work (`go run` builds the tool for darwin and cannot start it), and cgo for `monitor_darwin.go` needs a Mac. If that gap matters, add a scan to the darwin job.
- The Intel runners are scarce too, if the shortage widens.
