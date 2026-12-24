# Lint, the vulnerability scan and the tooling tests on Linux (PR 223)

GitHub has been short of Apple Silicon macOS runners since December 23, and most cancelled CI runs were jobs waiting for one. Lint, the Go vulnerability scan and the tooling tests check source and scripts, not built binaries, so they move to `ubuntu-24.04`. What only a Mac can check stays on a Mac, in one job on an Intel runner.

## What moved and what stayed

| Job | Before | After | Why it stays on a Mac, if it does |
|---|---|---|---|
| Lint | macos-15 | ubuntu-24.04 | none. shellcheck is pinned to 0.12.0 (the Mac runner's version; the image's 0.9.0 misses SC2327 and SC2328, in the scripts and, through actionlint, in the workflow `run:` blocks) from its release tarball, checked against its published SHA-256; actionlint 1.7.12 comes from `go install`; zsh from apt |
| Go vulnerability scan | macos-15 | ubuntu-24.04, and again in the macOS job | the Linux scan covers the Linux build only. The macOS job runs the same command natively, with cgo, so the call graph of the macOS-only files is scanned as before |
| Tooling tests, 3 shards | macos-15 | ubuntu-24.04 | the 90 tests that do not call a macOS tool |
| Source checks on macOS, new | parts of the jobs above | macos-15-intel, one job | `go vet` (Linux vet skips the four macOS-only files and the three macOS-only test files; `monitor_darwin.go` uses cgo, so no cross-check from Linux can read it), the vulnerability scan, and the 41 tooling tests named `TestMacOS*`, `TestAppleSigning*` or `TestBuildApp*`, which run the signing, notarization and build scripts against the tools a Mac has (16 of them fail on Linux; the other 25 pass there and stay with their siblings) |
| Design tokens | ubuntu-24.04 | x64 and `ubuntu-24.04-arm` | `TestAppIconBytesAreIdenticalOnEveryPlatform` exists to catch the arm64 floating-point fusing; the jobs that ran it on arm64 (the tooling shards on macos-15) moved to x64, so the tokens job now runs it on both. The job now also requires the test's `--- PASS` line in its log, because `go test` passes with "no tests to run" when `-run` matches nothing. This is the only Linux arm64 job (the Apple Silicon macOS jobs are arm64 too); the WP14 decision on arm64 runners for the apps is unchanged |

`scripts/test-go-tooling.sh SHARD` runs a third of the non-macOS tests and `... macos` the macOS ones; a new test falls into one set by its name, so none goes unrun (`TestGoToolingMacOSPartitionAndLinuxShardsCoverTheInventoryExactlyOnce`). `validate.sh` runs both partitions. `ci-required` needs the macOS job. The workflow tests pin each job's runner, command and Go cache path, tie the macOS job's vet line to `scripts/lint.sh`'s, and pin the shellcheck release and the tokens matrix.

## Coverage compared

The merged job `Source checks on macOS` ran green on the final head (run [51614131543](https://github.com/Dunky13/agent-job-queue/actions/runs/51614131543), 7 minutes 20 seconds on `macos-15-intel`): `go vet` clean, `govulncheck` "Your code is affected by 0 vulnerabilities", and the macOS tooling partition 41 of 131 tests, 41 passed, 0 failed, 0 skipped. The Linux shards and the table below come from earlier runs of the same tests.

| | macOS before (run [50754718525](https://github.com/Dunky13/agent-job-queue/actions/runs/50754718525)) | After (runs [51594519196](https://github.com/Dunky13/agent-job-queue/actions/runs/51594519196), [51591319960](https://github.com/Dunky13/agent-job-queue/actions/runs/51591319960)) |
|---|---|---|
| Tooling tests | 127 top-level tests in 3 shards, 127 passed | 131: Linux shards 30 + 30 + 30 passed, macOS partition 41 passed, 0 failed, 0 skipped (the package gained four tests between the runs) |
| Lint | `scripts/lint.sh` with shellcheck 0.12.0 and actionlint 1.7.12 | the same script with the same two tool versions |
| Vulnerability scan | the CI command, natively on macOS | the same command on Linux and again on macOS |

## Each moved job still catches a broken input on Linux

In a Linux container with a modified repository copy (nothing pushed; the container's shellcheck was 0.10, so the CI image's 0.9.0 and the pinned 0.12.0 were not the versions used):

| Input | Result |
|---|---|
| clean tree | `lint exit: 0` |
| an unformatted Go file | "Go files need formatting", exit 1 |
| a shell script with an unquoted variable and `$(ls)` | shellcheck SC2046, SC2086, SC2154, exit 1 |
| an unknown key in a workflow job | actionlint "unexpected key", exit 1 |
| a module pinned to `golang.org/x/net` v0.17.0 (HTTP/2 rapid reset), served with `http2.ConfigureServer` | govulncheck "affected by 6 vulnerabilities", exit 1 |
| the old tooling shards on Linux | 16 failures in the macOS-script tests, which is why they stay on a Mac |

## Darwin-only code

A vet error planted in `internal/remote/lan_darwin.go`: `go vet` on the Mac fails, `go vet` in the Linux container passes (it never reads the file). A `GOOS=darwin CGO_ENABLED=0` cross-vet from Linux would see `lan_darwin.go` but not `monitor_darwin.go`, so the vet stays on a Mac. A `govulncheck` built for the host can scan for `GOOS=darwin` from Linux (`go run` cannot, since it builds the tool for darwin), but with cgo off it leaves out `monitor_darwin.go` too, so the scan also runs in the macOS job.

## Changes to scripts, and one difference to know

- Ubuntu's shellcheck 0.9.0 reports SC2015 on two lines the Mac accepted (`scripts/test-linux-package-inner.sh` and `validate.sh`); both are rewritten as `if` statements. The `validate.sh` rewrite is not only a lint fix: a failing `dotnet --list-sdks` now stops `validate.sh` instead of taking the skip branch, which fails closed. The other rewrite is equivalent to the original.
- Pinning shellcheck 0.12.0 on Linux also makes this SC2015 report disappear in CI; the rewrites stay because they are clearer, and 0.9.0 is what a developer's Ubuntu box has.

## Not done

- The Intel runners are scarce too if the shortage widens; the one job asks for one runner per run.
