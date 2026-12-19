# WP8 supervisor follow-up

PR: Dunky13/agent-job-queue (the follow-up to #174). Spec: [cross-platform desktop](../specs/cross-platform-desktop.md), WP8. Decisions: [ADR 0014](../adr/0014-shell-policy-in-go.md#the-windows-apps-side-of-decisions-8-and-9-wp8-supervisor), [ADR 0015](../adr/0015-windows-install-and-updates.md).

## Result

- The Windows app starts `agent-heavy supervise` under a lifeline pipe and a kill-on-close Job Object, after pinning the build (`HelperSupervisor`, `BuildPin`, `WindowsSuperviseLauncher`). The status channel is parsed strictly against lines Go serializes (`supervise-status.json`). The window's bar and the notification-area menu show "Starting…", a failure with Go's reason, and Retry; the menu's quit explanation is true again (Quit stops the helpers gracefully and leaves running jobs).
- Setup's lock-holder chain exists on Windows (`install_holder_windows.go`, shared walk in `install_holder.go`): image path, creation time and command line of the holder, supervise and the app.
- The app removes `agent-heavy.old-*.exe` and `agent-remote.old-*.exe` at launch (`OldImages`).
- The review carry-over from #174: the swap proof moves the row that actually moves and a real action goes through `ChangeAsync` against the recorded backend; focus restore leaves alone an operator who moved on and falls back to the page's first control; a hook hides the window and asserts the elapsed timer stops and runs again.

## Evidence

| Acceptance item | Where |
|---|---|
| Quitting or killing the app (`TerminateProcess`) stops supervise and every helper while a queue job keeps running | `windows-app-supervise` runs `scripts/test-windows-app-supervise.ps1` on `windows-2025` with the real published app and the real Go helpers |
| Setup accepts the real app, `supervise`, helper chain as the lock holder | the same job runs `TestRealAppChain` against the real daemon's process id; `TestWindowsHolderChainFollowsAppSuperviseHelper` builds the chain from real processes |
| Build pinning | `SupervisorTests` (a differing or unreadable build never launches) |
| `.old-*` removal | `OldImages` tests, and the acceptance script plants two and asserts they are gone after launch |
| Startup states | `SupervisorTests`, and the launch check's startup captures (`startup-starting-*`, `startup-failed-*`) |

## Remaining work

- Windows 11 and Windows 10 22H2 manual launches: NOT PERFORMED.
- The installer (WP12) and the updater (WP13): the `.old-<random>.exe` holder case, `-p:AgentQueueBuild=N` in the release pipeline, Stop waiting in the update flow, and the update lines in the menu.
- The quick panel, Fluent context menu, Settings pages and the rest of WP10.
