# Spec: Cross-platform desktop apps

Status: accepted design, December 2026. Decisions: [ADR 0013](../adr/0013-native-desktop-app-per-platform.md) (native app per platform), [ADR 0014](../adr/0014-shell-policy-in-go.md) (shells render, Go decides), [ADR 0015](../adr/0015-windows-install-and-updates.md) (Windows install and updates), [ADR 0016](../adr/0016-linux-packaging-and-updates.md) (Linux packaging and updates).

Agent Queue gets a Windows app (WinUI 3, C#) and a Linux app (GTK 4 with libadwaita, Rust) beside the macOS app (SwiftUI and AppKit). Each feels native on its platform. Someone who knows one finds their way on another because the structure, words, colors, mark and click rule are the same everywhere. This spec fixes what is shared, how each platform expresses it, how shared values stay in sync, how parity is tracked, and the order of work.

## 1. Shared invariants

These hold on every shell, including the web dashboard where it has the feature:

- **Pages, names and order.** The sidebar shows the sections **Queue**, **Learning**, **System**, then a **Settings** heading with the pages **General**, **Scheduling**, **Agents**, **Phone access**, **About and updates**, **Permissions** (`AppDestination` in `native/Shell/WindowCoordinator.swift`, the `Section("Settings")` in `native/Shell/AppShell.swift`). A page that does not apply on a platform keeps its place and explains why.
- **Platform words.** Copy names the platform only where it must. Off macOS, Go and the shells replace "this Mac" and "the Mac" with "this computer" and "the computer", "macOS" with "Windows" or the Linux desktop, and "For this macOS account" with "For this Windows account" or "For this Linux account". The current macOS strings include the page subtitles (`WindowCoordinator.swift`), "Listed while the Mac is short of memory or CPU" (`native/System/SystemSection.swift`) and "For this macOS account" (`native/Settings/AgentIntegration.swift`).
- **Status words and tones** come from Go ([ADR 0014](../adr/0014-shell-policy-in-go.md)): `statusWord`, `tone`, `mark` and the tray count line. No shell computes them.
- **Action state** (visible, enabled, reason, confirmation) and result messages come from Go.
- **Colors.** Tone colors and destructive fills come from [`design/tokens.json`](../../design/tokens.json). Secondary text and link colors also come from the tokens, as an explicit exception to following the platform, because the platform defaults measured below 4.5:1 on the app's surfaces (see the comments in `native/Components/Theme.swift`). The contrast check uses the web surfaces in `tokens.json` as stand-ins until the Windows and Linux scaffolds (WP8, WP9) measure their real Fluent and libadwaita surfaces, light and dark, and add them to the token file so the same check covers them. Every other color (window, surfaces, accent, controls) is the platform's own. In a high-contrast setting the platform's colors replace all token colors: Windows `SystemColor*` resources in contrast themes, and libadwaita's high-contrast colors.
- **The mark** and its five states (idle, running, paused, draining, attention) come from the token geometry; see [icon consistency](../icon-consistency.md).
- **The click rule** from [ADR 0008](../adr/0008-single-window-app-shell.md): a row click opens detail; actions are trailing buttons, context menu items and keys.
- **Copy.** Glossary words in user-facing text ([GLOSSARY.md](../../GLOSSARY.md)); button labels and confirmations are identical apart from platform terms ("menu bar" on macOS, "notification area" on Windows, "tray" on Linux; "log in" on macOS and Linux, "sign in" on Windows).
- **Process model.** The app owns its helpers through `agent-heavy supervise` and a lifeline; closing the main window never stops the queue; quitting the app stops the helpers but not running jobs.
- **Accessibility.** Every control has an accessible name and role, every action is reachable by keyboard, focus order follows the visual order, and status is announced by its word, never by color alone.

## 2. Idiom map

| Concept | macOS (HIG) | Windows (Fluent, WinUI 3) | Linux (GNOME HIG, libadwaita) | Shared invariant |
|---|---|---|---|---|
| Status icon | `NSStatusItem` template image | Notification-area icon (H.NotifyIcon, or `Shell_NotifyIcon`); light or dark variant follows the taskbar theme; first-run hint about the overflow area | StatusNotifierItem through ksni; symbolic icon; primary click opens the window | Mark state from `queue.mark` |
| Status icon menu | Status item menu: Install Update, the update-waiting line, Open Agent Queue, Settings…, the quit explanation, Quit (`MenuBarController.swift`, `QueueAppAction.swift`) | Context menu on right click with the same items | The tray menu (D2): counts, top jobs, **Open window**, an update-available line (no install; the package manager installs), the update-waiting line, Settings…, the quit explanation, **Quit** | Same items, order and quit explanation where they apply |
| Quick panel | Non-activating `NSPanel` | Flyout window anchored to the notification area, Acrylic on Windows 11, solid on Windows 10 | No panel (D2); the tray menu carries its summary | Same counts (`activeText`), top jobs and status pill; gear opens Settings |
| Main window sidebar | SwiftUI sidebar list with a `Settings` section | `NavigationView`, Left mode, a **Settings** header before the six Settings items; built-in Settings item hidden ([NavigationView](https://learn.microsoft.com/en-us/windows/apps/design/controls/navigationview)) | `AdwNavigationSplitView` with a `GtkListBox` in the `navigation-sidebar` style and a **Settings** heading row | Same pages and order (section 1) |
| Inspector | `.inspector` column | Right-hand pane in the page grid; collapses to a separate page when narrow | `AdwOverlaySplitView` with the sidebar at the end; overlays when narrow | Opens on row click; same fields and order |
| Settings pages | Grouped `Form` | Settings cards (`SettingsCard`, `SettingsExpander` from the Windows Community Toolkit) in a single column | `AdwPreferencesPage` with `AdwPreferencesGroup`, `AdwSwitchRow`, `AdwSpinRow`, `AdwComboRow`, `AdwActionRow` | Same groups, labels, order; switches trail the row |
| Confirmation | Sheet with `confirmationDialog` | `ContentDialog` | `AdwAlertDialog` | Title, body and button text from Go's action state |
| Destructive button | Button with destructive role and the destructive fill | Button styled with the destructive fill (Fluent has no destructive style) | Button with the `destructive-action` style class | Same label; destructive is never the default button |
| Primary button | Prominent bordered | `AccentButtonStyle` | `suggested-action` | Same label |
| Context menu | `.contextMenu` | `MenuFlyout` as `ContextFlyout` | `GtkPopoverMenu` from a `GMenu`, opened by secondary click and the Menu key | Same items and order as the row's visible actions |
| Keyboard shortcuts and app commands | Command key, main menu | Ctrl; `KeyboardAccelerator` | Ctrl; application accelerators | Command maps to Ctrl. Settings: Command-comma / Ctrl+comma. Close window: Command-W / Ctrl+W. Quit: Command-Q on macOS, Ctrl+Q on Linux, the tray menu on Windows |
| Notifications | `UNUserNotificationCenter` | `AppNotificationManager` (Windows App SDK) | `GNotification` through `GApplication` | "Update available" on all platforms. Failures and attention states only in Linux background mode, where no icon shows them |
| Start at login | `SMAppService.mainApp` | `HKCU\...\Run` value, reading back the user's Startup apps choice; copy says "sign in" | `$XDG_CONFIG_HOME/autostart` desktop file (default `~/.config/autostart`) | One switch on General; a login launch is tray-only |
| Single instance and reopen | Reopen from Finder shows the window | A second launch activates the running app and shows the window | `GApplication` single instance; a second launch opens the window | Never two apps for one user |
| About and updates | Page plus Sparkle | Page plus NetSparkle core, our own UI | Page with version and "available" notice; the package manager installs | Same page; the update restart goes through Go's gate |
| First-run setup | Menu bar shows "Starting…"; failures, **Retry**, **Stop waiting** in its menu | Tray tooltip, menu and panel show the same | Tray menu, or a notification in background mode | Same words, from `supervise`'s status channel; no setup window for ordinary launches |
| Setup diagnostics | `--setup` window with issues and recoveries (`native/Setup/AgentBootstrap.swift`) | Same window as a WinUI page | Same window as an `AdwPreferencesPage` | Issues and recoveries from `setup next` |
| File reveal | `NSWorkspace.activateFileViewerSelecting` | `explorer.exe /select,` path | `org.freedesktop.FileManager1.ShowItems`, falling back to `GtkFileLauncher` "open containing folder" | "Show in Finder" / "Show in File Explorer" / "Show in Files" |
| Clipboard | `NSPasteboard` | `Clipboard` (WinRT) | `GdkClipboard` | Same copied text |
| App presence | Dock icon only while the main window is open | Taskbar button only while the main window is open | Window in the overview; the app keeps running after the window closes (`GApplication` hold) | Closing the window never stops the queue |
| Backdrop | System materials | Mica, solid fallback below build 22000 ([Mica](https://learn.microsoft.com/en-us/windows/apps/design/style/mica)) | libadwaita window colors | Tokens never override backdrops |
| Screen reader | VoiceOver | Narrator through UI Automation | Orca through AT-SPI | Same accessible names and announcements |

Platform guidelines: [Apple HIG](https://developer.apple.com/design/human-interface-guidelines/), [Windows app design](https://learn.microsoft.com/en-us/windows/apps/design/), [GNOME HIG](https://developer.gnome.org/hig/), [KDE HIG](https://develop.kde.org/hig/).

## 3. Design tokens

### 3.1 Source

[`design/tokens.json`](../../design/tokens.json) is the single source for:

- `space` (4, 8, 12, 16, 24) and `radius` (6, 10), and `layout` (`panelWidth` 360, `contentWidth` 720).
- `color.text`: `positive`, `caution`, `critical`, `secondaryText` and `link`, each with light and dark sRGB values. `color.fill.destructive`: the destructive fill and the text color on it (`textOn`).
- `contrast`: the 4.5:1 minimum, the reference surfaces (the web surfaces for now, Fluent and libadwaita surfaces from WP8 and WP9), and the rule: each text color is checked against every reference surface of its appearance; each fill is checked by its `textOn` against the fill.
- `tone`: which text color each Go `tone` uses.
- `motion`: 250 ms with a cubic-bezier easing and no motion under each platform's reduce-motion setting. macOS keeps its `snappy` spring of that duration; Windows uses the easing as a `KeySpline`; GTK uses a timed animation with the nearest easing; the web uses the `cubic-bezier`.
- `mark`: the 16-unit grid, stroke width, round line caps and joins, butt caps for the dashed plate, SVG path data for the two layers, the plate outline and the solid plate, the dash, the even-odd holes for paused and attention, and which parts each state uses. This replaces the hand-written geometry in `QueueBrand.swift` as the source.
- `platform`: the per-platform layer. Windows and GTK take window surfaces and accent from the system. The web layer carries the dashboard's surface colors, because a browser has no system palette. `highContrast` records that platform contrast colors replace the tokens.

### 3.2 Generator

A Go generator in `internal/tooling` (`tokens.go`), run as `go run ./cmd/queue-tool tokens`, reads the file, validates it (known keys only, the contrast rule above, path data parses), and writes:

| Output | Consumer |
|---|---|
| `native/Components/Tokens.generated.swift` | macOS: `Theme` and `QueueBrand` read it |
| `remote/static/tokens.css` | Dashboard: custom properties, light and `prefers-color-scheme: dark` |
| `windows/AgentQueue/Themes/Tokens.xaml` | Windows: a `ResourceDictionary` with `ThemeDictionaries` for Light, Dark and HighContrast (the last mapping to `SystemColor*`), `Thickness` and `CornerRadius` values, and mark `Geometry` path strings |
| `linux/data/tokens.css` | Linux: GTK CSS `@define-color` values for light and dark, loaded through `GtkCssProvider` and skipped in high contrast |
| `design/mark/*.svg` | Mark per state, used for the Linux symbolic icons and as the input for Windows `.ico` rendering |

Generated files carry a header naming the source and the command. The Windows and Linux paths are placeholders until their scaffolds fix the directory layout.

### 3.3 Drift check

`queue-tool tokens --check` regenerates into memory and fails when any committed output differs. It runs in `scripts/validate.sh` and in a required CI job, so a hand edit or a stale output fails the build, like `TestStatusContractGolden` does for the status fixtures.

### 3.4 Known drift to resolve

The tokens file takes the dashboard's hex values. The Swift `Theme` values differ slightly today; the tokens work package switches Swift to the generated values and re-checks contrast. Every hex value in both columns meets 4.5:1 under the rule in 3.1 (WCAG 2 formula). The Swift dark link uses the system link color, which has no fixed value here; it is checked when Swift switches to the token.

| Token | `tokens.json` (from `app.css`) | `Theme.swift` today |
|---|---|---|
| `caution` light | `#8F4300` | `#8F4200` |
| `critical` dark | `#FFA29B` | `#FF948C` |
| `secondaryText` light, dark | `#525258`, `#BDBDC4` | `#525252`, `#BDBDBD` |
| `link` light, dark | `#0058B0`, `#8CC2FF` | `#004DB8`, system link color |

## 4. Parity matrix

Status values: **done**; **planned**; **deferred**, only with a link to the owner's approval; **n.a.**, with the reason. Later PRs fill the Evidence column with the PR, test or screenshot that proves the cell; a cell moves to done only with evidence.

| Feature | macOS | Windows | Linux | Evidence |
|---|---|---|---|---|
| Supervisor and helpers | done (Swift; moves to `supervise`) | planned (`supervise`) | planned (`supervise`) | |
| Lifecycle (quit, crash and force-quit stop helpers; jobs survive) | done | planned (lifeline pipe and Job Object) | planned (lifeline pipe) | |
| Status icon | done | planned (notification area) | planned (StatusNotifierItem; background mode without a host) | |
| Status icon menu (Install Update, update-waiting line, quit explanation) | done | planned | planned (tray menu) | |
| Quick panel | done | planned (flyout) | n.a.: D2 gives Linux a tray menu instead | |
| Startup states ("Starting…", failures, Retry, Stop waiting) | done | planned | planned (tray menu or notification) | |
| Main window shell (sidebar, inspector) | done | planned | planned | |
| Keyboard shortcuts and app commands | done | planned | planned | |
| Single instance and reopen | done | planned | planned | |
| Queue page | done | planned | planned | |
| Job detail and log | done | planned | planned | |
| File reveal | done | planned | planned | |
| Clipboard copy | done | planned | planned | |
| Learning | done | planned | planned | |
| System (meters, pressure, hogs, advice) | done | planned | planned | |
| Scheduling settings | done | planned | planned | |
| Start at login | done | planned (Run key) | planned (XDG autostart) | |
| Agents integration | done | planned | planned | |
| Phone access | done | planned (firewall rule with one elevation) | planned | |
| Permissions page | done | planned (firewall and notifications) | planned (notifications, tray extension, background mode) | |
| Assist | done | planned (ADR 0007 runner) | planned (ADR 0007 runner) | |
| About and updates | done (Sparkle) | planned (NetSparkle core) | planned (notify only) | |
| Notification: update available | done | planned | planned | |
| Notifications: failures and attention in background mode | n.a.: the status icon always shows them | n.a.: the notification-area icon always exists | planned | |
| First-launch setup | done | planned | planned | |
| Setup diagnostics window and recoveries (`--setup`) | done | planned | planned | |
| Legacy LaunchAgents and pre-Go migration ([ADR 0011](../adr/0011-pre-go-installs-reinstall.md)) | done | n.a.: no earlier Windows install exists | n.a.: no earlier Linux install exists | |
| Accessibility (screen reader, keyboard, contrast settings) | done | planned | planned | |
| Web dashboard served by phone access | done | planned | planned | |
| CLI (`agent-heavy`, `agent-remote`) | done | planned | planned | |
| Queue daemon | done | planned | planned | |
| Resource monitor | done (Mach and libproc) | planned | planned (`/proc`, PSI) | |
| Ownership and census | done | planned (PID plus creation time, named Job Objects) | planned (`/proc` identity) | |
| Remote networking (LAN addresses, certificates) | done | planned | planned | |
| Packaging | done (DMG, ZIP) | planned (per-user installer, rename before copy) | planned (deb, rpm, AUR) | |
| Screenshots, light and dark | done | planned | planned | |

## 5. Work packages

WP1 (Go platform seams so the backend compiles for Windows) and WP2 (Go tests on Linux CI) are in progress. The rest, in order. A package may start once its dependencies have merged. Each package adds its own required CI jobs to `ci-required` as it lands; WP14 only completes the matrix.

| WP | Scope | Depends on | Acceptance check |
|---|---|---|---|
| WP3. Backend Linux runtime | Process identity from `/proc/<pid>/stat` start time and the boot ID; census without BSD `ps` assumptions; resource monitor from `/proc/meminfo`, `/proc/stat`, `/proc/vmstat` and PSI `/proc/pressure/memory`; the running-image rule (ADR 0014 decision 9): every self-spawn executes `/proc/self/exe` with its real `argv[0]` and `PR_SET_NAME`, and a CLI that meets a daemon of another build re-executes the daemon's image; lifeline, plus `PR_SET_PDEATHSIG` for helpers only, set from a goroutine locked to its OS thread because the signal fires when the creating thread exits ([golang/go#27505](https://github.com/golang/go/issues/27505)), never for workers; the `paths.json` record with its private-file checks and strict schema, written only by setup, and the fixed `/run/user/<uid>` socket with owner and mode checks (ADR 0016); a per-platform environment allowlist. Required Linux CI jobs | WP1, WP2 | Full runtime partitions, including real-daemon acceptance, pass with race detection on Ubuntu, Debian and Fedora; a daemon started with one environment and a CLI with another `XDG_STATE_HOME` and no `XDG_RUNTIME_DIR` use the same paths and socket, and `agent-heavy run` sees the same drain state; a missing, symlinked, foreign-owned or malformed record fails closed; after the binary on disk is replaced, a new worker runs the daemon's build, the new CLI re-executes into the daemon's build, and `ps` and `pgrep` show `agent-heavy`, not `exe` |
| WP4. Backend Windows runtime | The daemon and its helpers run in a kill-on-close Job Object that allows breakaway (`JOB_OBJECT_LIMIT_BREAKAWAY_OK`, not silent breakaway); if `supervise` cannot join it (nesting fails when either job sets UI limits), it keeps the lifeline as its only guard and reports that. Each worker is created with breakaway, so it leaves that job and every parent job up to the first one that forbids breakaway ([nested jobs](https://learn.microsoft.com/en-us/windows/win32/procthread/nested-jobs)): normally it leaves the helpers' job entirely, and inside a terminal's or IDE's job that forbids breakaway it stays in that job and every job above it. The worker then assigns itself to its own named Job Object (Go exposes no thread handle for a suspended start, so self-assignment is the join method) before it starts the command; if that fails, the queue job is refused. The worker's job has an owner-only DACL, no kill-on-close, is reopenable by name so a restarted daemon can cancel a re-adopted job, and allows breakaway: a build tool that creates processes with `CREATE_BREAKAWAY_FROM_JOB` would otherwise fail with access denied, and such a process escapes cancellation just as a process that leaves its process group does on macOS. Also: `LockFileEx` locks; owner-only DACLs for private files; AF_UNIX socket in a DACL-protected directory (named pipe only if AF_UNIX falls short); folders from `SHGetKnownFolderPath`; identity from PID plus creation time; cancellation by `CTRL_BREAK_EVENT` through a hidden console (Ctrl+C is disabled in new process groups) and then Job Object termination; monitor from `GlobalMemoryStatusEx` and process counters; helper environment allowlist including `SystemRoot`, `USERPROFILE`, `LOCALAPPDATA`, `APPDATA`, `TEMP`, `PATHEXT` and `ComSpec`. Required Windows CI jobs | WP1 | Runtime partitions pass on `windows-2022` and `windows-2025`; a reused PID with a different creation time is refused; a re-adopted job tree is cancelled after a daemon restart; a daemon started inside a job without `JOB_OBJECT_LIMIT_BREAKAWAY_OK` starts, tracks and cancels a worker, and the queue job keeps running after the app is killed; a failed self-assignment refuses the queue job; a command that starts a process with `CREATE_BREAKAWAY_FROM_JOB` runs; `supervise` inside a job with UI limits starts with the lifeline only and reports it |
| WP5. Remote networking | LAN address discovery and certificate SANs on Linux and Windows; the Windows firewall rule, raised by `agent-remote enable` with one elevation (ADR 0015) | WP3, WP4 | `internal/remote` tests pass on both; as a standard Windows user, `agent-remote enable` prompts once and a phone on the LAN opens the dashboard; the same on Linux. The app's switch for it is checked in WP10 |
| WP6a. Status words, tones and actions in Go | ADR 0014 decisions 2 to 5: `statusWord`, `tone`, `mark`, `activeText`, `actions` with `visible`, result messages, learning, system and scheduling copy. Swift and the dashboard switch to the fields | WP1 | Contract fixtures regenerated; Swift, dashboard and browser tests render the fixture words, visibility and action states unchanged; the Swift and JavaScript copies of those rules are deleted |
| WP6b. Supervise, update gate and setup in Go | ADR 0014 decisions 6 to 8: `agent-heavy supervise` with its lifeline, status channel, commands, build pinning (the app refuses to start `supervise`, and `supervise` refuses to start `agent-remote serve`, from a changed build) and the paths it reads from setup's record; the update gate command; `setup next`. macOS keeps `AgentSupervisor.swift` and `QueueUpdateGate` until these pass; then switches and deletes them, and AGENTS.md's helper description is updated | WP3, WP4, WP6a | On macOS, Linux and Windows: killing the app with SIGKILL or Task Manager makes every helper exit while jobs keep running; the restart throttle holds; a running daemon is adopted; `supervise` without a valid lifeline refuses to start; with a changed build on disk, neither `supervise` nor `agent-remote serve` is started or restarted |
| WP7. Tokens generator | Section 3: generator, outputs for Swift and CSS, drift check in validate and CI; resolve the drift table | none | `queue-tool tokens --check` is required in CI; macOS and dashboard screenshots show no unintended change |
| WP8. Windows app scaffold | WinUI 3 C#, unpackaged, self-contained Windows App SDK 2.7; NavigationView with all nine pages as placeholders; CLI client; starts `agent-heavy supervise`; notification-area icon with the mark and the overflow hint; token `ResourceDictionary`; measured Fluent surfaces added to the token contrast check; contract fixture tests in C#; spike deciding H.NotifyIcon or `Shell_NotifyIcon` for the panel. Required build and test jobs | WP4, WP6b, WP7 | Builds on `windows-2025`; launches on Windows 11 and Windows 10 22H2 (VM); quitting or killing the app stops the helpers |
| WP9. Linux app scaffold | Rust, gtk4-rs and libadwaita-rs with a libadwaita 1.5 minimum and the system accent only on 1.6 or later; split view with all nine pages and the Settings heading; CLI client; supervisor child; ksni tray with background mode; GTK token CSS; measured libadwaita surfaces added to the token contrast check; contract fixture tests in Rust. Required build and test jobs | WP3, WP6b, WP7 | Builds and runs on Ubuntu 24.04 (libadwaita 1.5), Ubuntu 26.04, Debian 13, current Fedora and Arch; accent follows the system on 1.6 or later and stays default on 1.5; tray works on KDE and Ubuntu; background mode verified on stock Fedora GNOME |
| WP10. Feature ports | One PR per parity row group: Queue, job detail, file reveal and clipboard; Learning; System; Settings pages; quick panel or tray menu; notifications; start at login; agents integration; phone access; assist; first-launch setup and diagnostics; keyboard shortcuts | WP8 or WP9; WP5 for phone access | The parity cell gains evidence: fixture screenshots and a scripted walkthrough of the same flow as on macOS; on Windows, turning on the app's phone-access switch prompts for elevation exactly once |
| WP11. Linux packaging | nFPM deb and rpm, signed apt and dnf repositories on Pages, AUR `agent-queue-bin`, repository key tests | WP9 | Install, launch, upgrade and remove smoke tests in Ubuntu 24.04, Ubuntu 26.04, Debian 13, current Fedora, Arch and best-effort EL10 containers; apt and dnf each refuse repository metadata with a bad or missing signature and a package with a bad or missing signature |
| WP12. Windows packaging | Per-user Inno Setup installer that renames in-use executables before copying, Authenticode signing in the distribution workflow, winget manifest | WP8, the certificate in place | Install and uninstall without administrator rights on a standard user account; signatures verify with `signtool verify /pa`; an install over a running `agent-heavy run` leaves it running and puts the new file at the same path; `.old-*` files are removed at a later launch once unused; `winget validate` passes and the manifest installs in Windows Sandbox |
| WP13. Updates | Windows: NetSparkle core, `appcast-windows.xml` and its detached signature signed by `queue-pages`, Pages verification of both feed formats, separate Ed25519 key. Linux: availability notice and restart after a package upgrade. Both through Go's update gate | WP6b, WP10 (About and updates page), WP11, WP12 | An update from build N to N+1 with a running job keeps the job and its output (ADR 0005), on Windows and on Linux after `apt upgrade` and `dnf upgrade`; on Linux, with the app left running after the upgrade, a newly dispatched job runs the old build's worker, and status, actions, `agent-heavy run` from a terminal and the gate keep working through re-execution into the daemon's build; a terminal `agent-heavy run` on Windows survives the update; phone access keeps working on Windows after an update with no new firewall prompt; a tampered installer, an unsigned or tampered feed and a wrong-key signature are each refused |
| WP14. CI matrices | Completes the matrix: `windows-11-arm` and `ubuntu-24.04-arm` when arm64 is in scope; all jobs feed `ci-required` | WP3, WP4, WP8, WP9, WP11, WP12 | A deliberately broken change fails each new required job |
| WP15. Screenshots | Fixture-driven capture for Windows and Linux, light and dark, matching the macOS set, for the README and the parity Evidence column | WP10 | One screenshot per main page and the quick panel or tray menu per OS and appearance |
| WP16. Accessibility | Accessible names and roles from shared copy; keyboard navigation and focus order; high-contrast handling from the tokens; macOS Increase Contrast decision | WP10 | VoiceOver, Narrator (UI Automation) and Orca (AT-SPI) walkthroughs of the Queue page, a confirmation and Settings; every action reachable by keyboard; Windows contrast themes and libadwaita high contrast show platform colors |

## 6. Sources

Checked on 2026-12-17.

- Windows App SDK [downloads and versions](https://learn.microsoft.com/en-us/windows/apps/windows-app-sdk/downloads), [overview and Windows 10 1809 floor](https://learn.microsoft.com/en-us/windows/apps/windows-app-sdk/), [self-contained deployment](https://learn.microsoft.com/en-us/windows/apps/package-and-deploy/self-contained-deploy/deploy-self-contained-apps), [unpackaged WinUI apps](https://learn.microsoft.com/en-us/windows/apps/package-and-deploy/unpackage-winui-app), [app notifications](https://learn.microsoft.com/en-us/windows/apps/develop/notifications/app-notifications/app-notifications-quickstart), [WindowsAppSDK#6071](https://github.com/microsoft/WindowsAppSDK/issues/6071).
- Windows design: [Fluent](https://learn.microsoft.com/en-us/windows/apps/design/), [NavigationView](https://learn.microsoft.com/en-us/windows/apps/design/controls/navigationview), [Mica](https://learn.microsoft.com/en-us/windows/apps/design/style/mica), [notification area](https://learn.microsoft.com/en-us/windows/win32/shell/notification-area), [`Shell_NotifyIcon`](https://learn.microsoft.com/en-us/windows/win32/api/shellapi/nf-shellapi-shell_notifyiconw), [H.NotifyIcon](https://github.com/HavenDV/H.NotifyIcon), [`StartupTask`](https://learn.microsoft.com/en-us/uwp/api/windows.applicationmodel.startuptask).
- Windows packaging and signing: [MSIX flexible virtualization](https://learn.microsoft.com/en-us/windows/msix/desktop/flexible-virtualization), [App Installer](https://learn.microsoft.com/en-us/windows/msix/app-installer/app-installer-file-overview), [winget manifests](https://learn.microsoft.com/en-us/windows/package-manager/package/manifest), [Inno Setup `PrivilegesRequired`](https://jrsoftware.org/ishelp/topic_setup_privilegesrequired.htm), [code signing options](https://learn.microsoft.com/en-us/windows/apps/package-and-deploy/code-signing-options), [distribution feature status (SmartScreen)](https://learn.microsoft.com/en-us/windows/apps/package-and-deploy/distribution-feature-status), [Windows 10 lifecycle](https://learn.microsoft.com/en-us/lifecycle/products/windows-10-home-and-pro), [Job Objects](https://learn.microsoft.com/en-us/windows/win32/procthread/job-objects), [`LockFileEx`](https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-lockfileex), [AF_UNIX on Windows](https://devblogs.microsoft.com/commandline/af_unix-comes-to-windows/), [hosted runner images](https://github.com/actions/runner-images).
- Updaters: [NetSparkleUpdater](https://github.com/NetSparkleUpdater/NetSparkle), [WinSparkle](https://winsparkle.org/), [Velopack](https://docs.velopack.io/) and [velopack#975](https://github.com/velopack/velopack/issues/975).
- Linux design and toolkits: [GNOME HIG](https://developer.gnome.org/hig/), [KDE HIG](https://develop.kde.org/hig/), [libadwaita styles and appearance](https://gnome.pages.gitlab.gnome.org/libadwaita/doc/1-latest/styles-and-appearance.html), [Settings portal](https://flatpak.github.io/xdg-desktop-portal/docs/doc-org.freedesktop.portal.Settings.html), [gtk-rs](https://gtk-rs.org/), [Relm4](https://relm4.org/), [gotk4](https://github.com/diamondburned/gotk4), [PyGObject](https://pygobject.gnome.org/), [Gir.Core](https://gircore.github.io/), [ksni](https://docs.rs/ksni), [libayatana-appindicator-glib](https://github.com/AyatanaIndicators/libayatana-appindicator-glib), [AppIndicator GNOME extension](https://extensions.gnome.org/extension/615/appindicator-support/).
- Linux platform and packaging: [StatusNotifierItem](https://specifications.freedesktop.org/status-notifier-item/latest/), [XDG Base Directory](https://specifications.freedesktop.org/basedir-spec/latest/), [XDG autostart](https://specifications.freedesktop.org/autostart-spec/latest/), [desktop entry file naming](https://specifications.freedesktop.org/desktop-entry/latest/file-naming.html), [desktop notifications](https://specifications.freedesktop.org/notification-spec/latest/), [nFPM](https://nfpm.goreleaser.com/), [Debian repository format](https://wiki.debian.org/DebianRepository/Format), [third-party repositories](https://wiki.debian.org/DebianRepository/UseThirdParty), [Fedora packaging guidelines](https://docs.fedoraproject.org/en-US/packaging-guidelines/), [AUR submission guidelines](https://wiki.archlinux.org/title/AUR_submission_guidelines), [GitHub Pages limits](https://docs.github.com/en/pages/getting-started-with-github-pages/github-pages-limits), Debian [libadwaita](https://sources.debian.org/src/libadwaita-1/) and GTK 4 versions, [Ubuntu 26.04 libadwaita](https://www.ubuntuupdates.org/package/core/resolute/main/updates/libadwaita-1), Ubuntu 24.04 libadwaita 1.5.0 and GTK 4.14 from the Launchpad archive, [golang/go#27505](https://github.com/golang/go/issues/27505).
- Sandboxes: [Flatpak sandbox permissions](https://docs.flatpak.org/en/latest/sandbox-permissions.html), [bubblewrap](https://github.com/containers/bubblewrap), [snap confinement](https://documentation.ubuntu.com/security/security-features/privilege-restriction/snap-confinement/), [classic confinement](https://snapcraft.io/docs/explanation/security/classic-confinement/).
