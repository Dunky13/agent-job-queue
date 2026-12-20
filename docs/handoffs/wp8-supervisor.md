# WP8 supervisor follow-up

PR: Dunky13/agent-job-queue#179 (the follow-up to #174). Spec: [cross-platform desktop](../specs/cross-platform-desktop.md), WP8. Decisions: [ADR 0014](../adr/0014-shell-policy-in-go.md#the-windows-apps-side-of-decisions-8-and-9-wp8-supervisor), [ADR 0015](../adr/0015-windows-install-and-updates.md).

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
| Startup states | `SupervisorTests`, and the launch check's captures: the window's bar (`startup-starting-*`, `startup-failed-*`) and the open notification-area menu (`tray-menu-failed-*`) |

## Review round 1 (independent review of 0e61fa37)

| Finding | Closed by |
|---|---|
| 1 Killing supervise by process tree kills running queue jobs | `Session.Kill` is `TerminateJobObject`, never a tree walk; the launch-time cleanup kills only the process just started. The acceptance job's `forced` scenario quits with a one-millisecond grace while a job runs, and the job survives. |
| 2 Path search hijack | Windows skips empty `Path` entries, strips quotes, and treats `/`, `\` and `:` in a command as a path; Unix is unchanged. Tests on both. |
| 3 No automatic recovery | `HelperSupervisor` restarts `supervise` ten seconds after its previous start (an unreadable build, or `supervise` ending), with the Mac's sentences; a build that really differs waits for the update. Tests with a fake clock. |
| 4 Acceptance proof gaps | Three scenarios (kill, Quit, forced Quit); the helpers are re-listed right before the kill; the report carries `superviseConfined` (`IsProcessInJob`) and the status lines; a failed `AssignProcessToJobObject` makes the launch fail visibly; logs and diagnostics are saved on every run. |
| Found by the acceptance runs | The resource scheduler exited 125 under supervise (`Cannot safely access resource history`): its history database was opened through a bare drive path, so `profiles_collection.go`, `profiles_store.go` and `queue_identity.go` now use `sqlitePath`. The Quit scenario first failed because the launch check's own timer had stopped at the startup report, so the quit hook never saw the job (08e579d4 fixed that). The status reader also gives up two seconds after supervise exits (`ExitDrain`), as the Mac bounds its own drain; that bound is parity, not the fix. What makes the exit depend on the process alone is not redirecting supervise's standard error. (An earlier version of this note and of the commit message for fc2d1513 blamed a surviving worker holding the pipe; CI history does not support that.) A queue job's `Path` lookup failed (Windows spells it `Path`; item 2). |
| 5 Holder parent-age race | The walk compares the start times it noted (`parentIsOlder`). |
| 6 Inheritable write end | The pipe is made non-inheritable; only the read end is then marked. |
| 7 Session lifetimes | The reader owns disposal; the exit code is read when the process ends; a second Stop is the same stop. |
| 8 Concurrent sends, double Quit | Sends are serialized; Quit is idempotent. |
| 9 Launch after Quit | Checked after the build is read. |
| 10 The fixture backend moved nothing | It applies Run next; the real `ChangeAsync` path moves the focused row to the front and the proof asserts the row, the sentence and the focus, then puts the queue back. |
| 11 Evidence wording | Tray menu captures added; the Mac images are labelled "Mac reference, different state"; the Startup states row is "planned" until Stop waiting. |
| 12 Old images vs an aborted install | The app takes the installer's named mutex with a zero-timeout wait around its cleanup and skips it when it cannot (ADR 0015); the test holds the mutex on another thread. |
| Nits | Ordinal case-insensitive path comparison; per-type strict status lines and no nulls; the hidden-timer proof uses the real hide step; the old-image test locks a file. |

## Review round 2 (independent review of 17918805)

| Finding | Closed by |
|---|---|
| 1 Quit-hang diagnosis | Corrected above and in the PR body; `Exited` depends on the process handle alone (standard error is not redirected); the drain is kept as Mac parity with an honest comment. |
| 2 Quit and forced pass even if the app crashes | The scripts assert exit code 0, no `crash.log`, the recorded way supervise ended (`graceful` or `forced`) and the helpers re-read at quit time. |
| 3 Installer lock check-then-act | `InstallerLock.Run` holds the mutex around the cleanup; access denied and an abandoned mutex are handled; ADR 0015 records the other-session scope. |
| 4 Retry undoing a Quit | Refused once a stop has begun; test. |
| 5 Two `sqlitePath` sites without tests | `TestWindowsProfileStoreConnectionOpensItsHistoryByFileURI`, `TestWindowsQueueStoreOpensReadOnlyByFileURI`. |
| 6 Launch-failure sentence | The Mac's, with the cause in `Diagnostic`; ADR 0014 records the fatal job-assignment policy. |
| Nits | A failed launch disposes its process and closes the read end once; the session disposes its streams; a test that the walk rejects a reused parent id; the tray-menu capture waits for the menu window and fails if it never opens; the stale scheduler comment; `lastStart` is set after the build check as on the Mac; the explicit `.` rule is in the `searchDirectories` comment. |

## Remaining work

- Windows 11 and Windows 10 22H2 manual launches: NOT PERFORMED.
- The installer (WP12) and the updater (WP13): the `.old-<UTC stamp><digits>.exe` holder case, `-p:AgentQueueBuild=N` in the release pipeline, Stop waiting in the update flow, and the update lines in the menu.
- The quick panel, Fluent context menu, Settings pages and the rest of WP10.
