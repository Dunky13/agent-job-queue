# WP6b: supervise, the update gate and setup next in Go

## Goal

[ADR 0014](../adr/0014-shell-policy-in-go.md) decisions 6 to 8: the policy the Swift app held for its helpers, the update restart and setup moves into Go, so the Windows and Linux apps start with presentation only ([spec](../specs/cross-platform-desktop.md#5-work-packages), WP6b). The macOS app is the first shell to use them.

## Result

- `agent-heavy supervise` (`internal/backend/supervise*.go`): lifeline refusal, per-helper lifelines, the restart throttle, adoption of a running daemon, private bounded logs, the graceful then forced stop, the status channel on stdout and the commands on stdin. The protocol is in the ADR's "Decisions 6 to 8 as built".
- Build pinning in both directions: `supervise` refuses to launch `agent-remote serve` when `agent-remote version --build` on disk differs from its own build (new `agent-remote version --build`), and the macOS client refuses to launch `supervise` when `agent-heavy version --build` differs from the app's build.
- `agent-heavy update-gate run|cancel|release` (`update_gate.go`): the drain, the marker, the prepare retry every minute and keeping a lapsed drain closed. With no daemon it reports ready at once, so the paused restart of ADR 0005 applies (the Linux "To settle" question).
- `agent-heavy setup next --json` (`setup_next.go`): install, repair, wait, ask or none, over the existing preflight report and approved-repair rule.
- Lock-holder ownership is the chain app, `supervise`, helper (`install_holder_unix.go`), with the Linux ` (deleted)` rule for the recorded path alone.
- macOS: `QueueHelperSupervisor` is a thin client of `supervise` and `QueueUpdateGateClient` of `update-gate`. The Swift restart policy, drain marker and gate logic and their tests are deleted; their rules are Go tests.
- Both "To settle here" questions are settled in the ADR (Linux gate with no daemon; Windows holder check and adoption beside a renamed `.old-*` image).

## Evidence

| Check | Where |
| --- | --- |
| Restart throttle from the previous start, adoption, phone access on and off, retry, graceful then forced stop, refused changed build at every launch | `TestSupervise*` (engine, fake clock, no sleeps) |
| `supervise` without a valid lifeline refuses and starts nothing | `TestSuperviseRefusesToStartWithoutAValidLifeline` |
| SIGKILL of the parent ends supervise and every helper while a queue job keeps running | `TestKillingTheParentEndsEveryHelperWhileJobsKeepRunning` (test parent in its own process) |
| A running daemon is adopted, not duplicated | `TestSuperviseAdoptsARunningDaemon` |
| A changed build is neither launched nor relaunched | `TestSuperviseNeverLaunchesAPhoneServiceWhoseBuildChanged` |
| The chain, including ` (deleted)` on Linux | `TestHolderChainFollowsAppSuperviseHelper`, and the managed removal tests on macOS with the real chain |
| The gate and the no-daemon path against a real daemon | `TestUpdateGate*` |
| Linux | The same tests passed in a Debian 13 container as an unprivileged user (arm64 locally; CI runs the Debian, Fedora and Ubuntu partitions) |
| macOS client | `native/tests/SupervisorTests.swift` (real stand-in process, pipes and lifeline), `UpdateTests.swift`, `BootstrapUITests.swift` (supervised quit) |

## Remaining work

- Windows: `supervise` compiles (`GOOS=windows go vet ./...`) and its helper launch joins a kill-on-close Job Object and uses a new process group (`supervise_windows.go`), but nothing of it has run on Windows, and the gate's no-daemon check returns false (`update_gate_windows.go`) until WP4b part 2 (PR 169) wires the daemon. When it merges: merge `origin/main`, add the Windows test parent (the harness-port PR) and run the five acceptance checks above on `windows-2025`, then put the Windows runs in the evidence table.
- The Windows holder check and `.old-*` waiting are decided in the ADR; WP12 tests them with the installer.
- The Rust and C# apps embed their own build and compare it with `version --build` (WP8, WP9).
- The setup decision for macOS still validates the app bundle and its files in Swift (`QueueBootstrapEnvironment.inspect`); `setup next` takes over the preflight half only.
- A real-app run (the built bundle force quit, every helper gone, a queue job still running) is pending. It was not run on the development Mac because a live Agent Queue.app there owns the same bundle identifier, launchd and Service Management names and the queue the work itself runs on; it needs a separate user account or a VM. The Linux holder chain has a constructor (`installLinuxChain`) and tests; the Linux app (WP9) names its own executable and wires it.
