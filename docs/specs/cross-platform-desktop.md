# Cross-platform desktop apps

Status: design, December 2026. Decisions: [ADR 0013](../adr/0013-native-desktop-app-per-platform.md) (native app per platform), [ADR 0014](../adr/0014-shell-policy-in-go.md) (shells render, Go decides), [ADR 0015](../adr/0015-windows-install-and-updates.md) (Windows install and updates), [ADR 0016](../adr/0016-linux-packaging-and-updates.md) (Linux packaging and updates).

Agent Queue gets a Windows app (WinUI 3, C#) and a Linux app (GTK 4 with libadwaita, Rust as proposed) beside the macOS app (SwiftUI and AppKit). Each feels native on its platform. Someone who knows one finds their way on another because the structure, words, colours, mark and click rule are the same everywhere. This spec fixes what is shared, how each platform expresses it, how shared values stay in sync, how parity is tracked, and the order of work.

## 1. Shared invariants

These hold on every shell, including the web dashboard where it has the feature:

- **Pages, names and order.** The sidebar shows the sections **Queue**, **Learning**, **System**, then the Settings pages **General**, **Scheduling**, **Agents**, **Phone access**, **About and updates**, **Permissions** (`AppDestination` in `native/Shell/WindowCoordinator.swift`). Page subtitles use the same sentences, with "this Mac" replaced by "this computer" off macOS. A page that does not apply on a platform keeps its place and explains why (for example Permissions on Linux).
- **Status words and tones** come from Go ([ADR 0014](../adr/0014-shell-policy-in-go.md)): `statusWord` and `tone` per job and for the queue. No shell computes them.
- **Action state** (enabled, reason, confirmation) and result messages come from Go.
- **Colours** for tones, secondary text, links and destructive fills come from [`design/tokens.json`](../../design/tokens.json). Every other colour (window, surfaces, accent) is the platform's own.
- **The mark** and its five states (idle, running, paused, draining, attention) come from the token geometry; see [icon consistency](../icon-consistency.md).
- **The click rule** from [ADR 0008](../adr/0008-single-window-app-shell.md): a row click opens detail; actions are trailing buttons, context menu items and keys.
- **Copy.** Glossary words in user-facing text ([GLOSSARY.md](../../GLOSSARY.md)); button labels and confirmations are identical apart from platform terms ("menu bar" on macOS, "notification area" on Windows, "tray" on Linux).
- **Process model.** The app owns its helpers through `agent-heavy supervise` and a lifeline; closing the main window never stops the queue; quitting the app stops the helpers but not running jobs.

## 2. Idiom map

| Concept | macOS (HIG) | Windows (Fluent, WinUI 3) | Linux (GNOME HIG, libadwaita) | Shared invariant |
|---|---|---|---|---|
| Status icon | `NSStatusItem` template image | Notification-area icon (H.NotifyIcon, or `Shell_NotifyIcon`), light and dark icon variants | StatusNotifierItem through ksni; symbolic icon | Mark state from `queue.mark` |
| Quick panel | Non-activating `NSPanel` | Flyout window anchored to the notification area, Acrylic on Windows 11, solid on Windows 10 | No panel: a tray menu with job counts, the top jobs, **Open window**, **Quit** (D2). No tray host: background mode with notifications | Same counts, top jobs and status pill; gear opens Settings |
| Main window sidebar | SwiftUI sidebar list | `NavigationView`, Left mode, a **Settings** header before the six Settings items; built-in Settings item hidden | `AdwNavigationSplitView` with a `GtkListBox` in the `navigation-sidebar` style; a separator before Settings | Same pages and order (section 1) |
| Inspector | `.inspector` column | Right-hand pane in the page grid; collapses to a separate page when narrow | `AdwOverlaySplitView` with the sidebar at the end; overlays when narrow | Opens on row click; same fields and order |
| Settings pages | Grouped `Form` | Settings cards (`SettingsCard`, `SettingsExpander` from the Windows Community Toolkit) in a single column | `AdwPreferencesPage` with `AdwPreferencesGroup`, `AdwSwitchRow`, `AdwSpinRow`, `AdwComboRow`, `AdwActionRow` | Same groups, labels, order; switches trail the row |
| Confirmation | Sheet with `confirmationDialog` | `ContentDialog` | `AdwAlertDialog` | Title, body and button text from Go's action state |
| Destructive button | Button with destructive role and `destructiveFill` | Button styled with `destructiveFill` (Fluent has no destructive style) | Button with the `destructive-action` style class | Same label; destructive is never the default button |
| Primary button | Prominent bordered | `AccentButtonStyle` | `suggested-action` | Same label |
| Context menu | `.contextMenu` | `MenuFlyout` as `ContextFlyout` | `GtkPopoverMenu` from a `GMenu`, opened by secondary click and the Menu key | Same items and order as the row's trailing buttons |
| Keyboard shortcuts | Command key | Ctrl; `KeyboardAccelerator` | Ctrl; application accelerators | Command maps to Ctrl. Settings: Command-comma / Ctrl+comma. Close window: Command-W / Ctrl+W. Quit: Command-Q on macOS, Ctrl+Q on Linux, the tray menu on Windows |
| Notifications | `UNUserNotificationCenter` | `AppNotificationManager` (Windows App SDK) | `GNotification` through `GApplication` | Same events and text; clicking opens the relevant page |
| Open at login | `SMAppService.mainApp` | `HKCU\...\Run` value, reading back the user's Startup apps choice | `~/.config/autostart` desktop file | One switch on General; login launch is tray-only |
| About and updates | Page plus Sparkle | Page plus NetSparkle core, our own UI | Page with version and "available" notice; no installer (package manager) | Same page; update restart goes through Go's gate |
| First-run setup | Menu bar shows "Starting…"; diagnostic window only with `--setup` | Tray tooltip and panel show "Starting…" | Tray tooltip, or a notification without a host | Same words; no setup window for ordinary launches |
| File reveal | `NSWorkspace.activateFileViewerSelecting` | `explorer.exe /select,` path | `org.freedesktop.FileManager1.ShowItems`, falling back to `GtkFileLauncher` "open containing folder" | "Show in Finder" / "Show in File Explorer" / "Show in Files" |
| Clipboard | `NSPasteboard` | `Clipboard` (WinRT) | `GdkClipboard` | Same copied text |
| App presence | Dock icon only while the main window is open | Taskbar button only while the main window is open | Window in the shell's overview; app keeps running after the window closes (`GApplication` hold) | Closing the window never stops the queue |
| Backdrop | System materials | Mica, solid fallback below build 22000 | libadwaita window colours | Tokens never override backdrops |

Platform guidelines: [Apple HIG](https://developer.apple.com/design/human-interface-guidelines/), [Windows app design](https://learn.microsoft.com/en-us/windows/apps/design/), [GNOME HIG](https://developer.gnome.org/hig/), [KDE HIG](https://develop.kde.org/hig/).

## 3. Design tokens

### 3.1 Source

[`design/tokens.json`](../../design/tokens.json) is the single source for:

- `space` (4, 8, 12, 16, 24) and `radius` (6, 10), and `layout` (`panelWidth` 360, `contentWidth` 720).
- `color`: `positive`, `caution`, `critical`, `secondaryText`, `link` and `destructiveFill`, each with light and dark sRGB values.
- `contrast`: the 4.5:1 minimum and the reference surfaces it is checked against, light and dark.
- `tone`: which colour each Go `tone` uses.
- `motion`: 250 ms, the "snappy" curve, and no motion under each platform's reduce-motion setting.
- `mark`: the 16-unit grid, stroke width, SVG path data for the two layers, the plate outline and the solid plate, the dash, the even-odd holes for paused and attention, and which parts each state uses. This replaces the hand-written geometry in `QueueBrand.swift` as the source.
- `platform`: the per-platform layer. Windows and GTK take window surfaces and accent from the system. The web layer carries the dashboard's surface colours, because a browser has no system palette.

### 3.2 Generator

A Go generator in `internal/tooling` (`tokens.go`), run as `go run ./cmd/queue-tool tokens`, reads the file, validates it (known keys only, every colour pair meets `contrast.minimum` on every listed surface, path data parses), and writes:

| Output | Consumer |
|---|---|
| `native/Components/Tokens.generated.swift` | macOS: `Theme` and `QueueBrand` read it |
| `remote/static/tokens.css` | Dashboard: custom properties, light and `prefers-color-scheme: dark` |
| `windows/AgentQueue/Themes/Tokens.xaml` | Windows: a `ResourceDictionary` with `ThemeDictionaries` for Light and Dark, `Thickness` and `CornerRadius` values, and mark `Geometry` path strings |
| `linux/data/tokens.css` | Linux: GTK CSS `@define-color` values for light and dark, loaded through `GtkCssProvider` |
| `design/mark/*.svg` | Mark per state, used for the Linux symbolic icons and as the input for Windows `.ico` rendering |

Generated files carry a header naming the source and the command. The Windows and Linux paths are placeholders until their scaffolds fix the directory layout.

### 3.3 Drift check

`queue-tool tokens --check` regenerates into memory and fails when any committed output differs. It runs in `scripts/validate.sh` and in a required CI job, so a hand edit or a stale output fails the build, like `TestStatusContractGolden` does for the status fixtures.

### 3.4 Known drift to resolve

The tokens file takes the dashboard's hex values. The Swift `Theme` values differ slightly today; the tokens work package switches Swift to the generated values and re-checks contrast. Every value in both columns meets 4.5:1 on the reference surfaces (measured with the WCAG 2 formula).

| Token | `tokens.json` (from `app.css`) | `Theme.swift` today |
|---|---|---|
| `caution` light | `#8F4300` | `#8F4200` |
| `critical` dark | `#FFA29B` | `#FF948C` |
| `secondaryText` light, dark | `#525258`, `#BDBDC4` | `#525252`, `#BDBDBD` |
| `link` light, dark | `#0058B0`, `#8CC2FF` | `#004DB8`, system link colour |

## 4. Parity matrix

Status values: **done**, **planned**, **n.a.** (with the reason). Later PRs fill the Evidence column with the PR, test or screenshot that proves the cell; a cell moves to done only with evidence.

| Feature | macOS | Windows | Linux | Evidence |
|---|---|---|---|---|
| Supervisor and helpers | done | planned (Go supervisor) | planned (Go supervisor) | |
| Lifecycle (quit, crash and force-quit stop helpers; jobs survive) | done | planned (lifeline pipe and Job Object) | planned (lifeline pipe) | |
| Status icon and quick panel | done | planned (notification-area flyout) | planned (tray menu, background mode without host; no panel by D2) | |
| Startup menu ("Starting…", failures, Retry) | done | planned | planned (tray menu or notification) | |
| Main window shell (sidebar, inspector) | done | planned | planned | |
| Queue page | done | planned | planned | |
| Job detail and log | done | planned | planned | |
| Learning | done | planned | planned | |
| System (meters, pressure, hogs) | done | planned | planned | |
| Scheduling settings | done | planned | planned | |
| Open at login | done | planned (Run key) | planned (XDG autostart) | |
| Agents integration | done | planned | planned | |
| Phone access | done | planned (firewall prompt documented) | planned | |
| Permissions page | done | planned (Windows Firewall and notifications) | planned (notifications and tray extension) | |
| Assist | done | planned | planned | |
| About and updates | done (Sparkle) | planned (NetSparkle core) | planned (notify only, package manager installs) | |
| First-launch setup | done | planned | planned | |
| Notifications | done | planned | planned | |
| CLI (`agent-heavy`, `agent-remote`) | done | planned | planned | |
| Queue daemon | done | planned | planned | |
| Resource monitor | done (Mach and libproc) | planned | planned (`/proc`, PSI) | |
| Ownership and census | done | planned (PID plus creation time) | planned (`/proc` identity) | |
| Remote networking (LAN addresses, certificates) | done | planned | planned | |
| Packaging | done (DMG, ZIP) | planned (per-user installer) | planned (deb, rpm, AUR) | |
| Screenshots, light and dark | done | planned | planned | |

## 5. Work packages

WP1 (Go platform seams so the backend compiles for Windows) and WP2 (Go tests on Linux CI) are in progress. The rest, in order. A package may start once its dependencies have merged.

| WP | Scope | Depends on | Acceptance check |
|---|---|---|---|
| WP3. Backend Linux runtime | Process identity from `/proc/<pid>/stat` start time and the boot ID; census without BSD `ps` assumptions; resource monitor from `/proc/meminfo`, `/proc/stat`, `/proc/vmstat` and PSI `/proc/pressure/memory`; lifeline plus `PR_SET_PDEATHSIG` as a second guard; XDG paths and the `$XDG_RUNTIME_DIR` socket | WP1, WP2 | The full runtime partitions, including real-daemon acceptance, pass with race detection on Ubuntu, Debian and Fedora runners or containers |
| WP4. Backend Windows runtime | Job Objects (kill-on-close for helpers; workers break away), `LockFileEx` locks, owner-only DACLs for private files, AF_UNIX socket in a DACL-protected directory (named pipe only if AF_UNIX falls short), identity from PID plus creation time, cancellation by console control event then Job Object termination, monitor from `GlobalMemoryStatusEx` and process counters | WP1 | Runtime partitions pass on `windows-2022` and `windows-2025`; a fail-closed test shows a reused PID with a different creation time is refused |
| WP5. Remote networking | LAN address discovery and certificate SANs on Linux and Windows; Windows Firewall prompt behaviour documented on the Permissions page | WP3, WP4 | `internal/remote` tests pass on both; a phone on the LAN opens the dashboard from a Linux and a Windows host |
| WP6. Policy into Go | ADR 0014: `statusWord`, `tone`, `mark`, `actions` and result messages; `setup next`; the update gate command; `supervise`; `assist`. Swift and the dashboard switch to the fields | WP1 | Contract fixtures regenerated; Swift, dashboard and browser tests render the fixture words and action states unchanged; Swift copies of the rules deleted |
| WP7. Tokens generator | Section 3: generator, outputs for Swift and CSS, drift check in validate and CI; resolve the drift table | none | `queue-tool tokens --check` is required in CI; the macOS and dashboard screenshots show no unintended change |
| WP8. Windows app scaffold | WinUI 3 C#, unpackaged, self-contained Windows App SDK 2.7; NavigationView with all nine pages as placeholders; CLI client; starts `agent-heavy supervise`; tray icon with the mark; token `ResourceDictionary`; contract fixture tests in C#; spike deciding H.NotifyIcon or `Shell_NotifyIcon` for the panel | WP4, WP6, WP7 | Builds on `windows-2025`; launches on Windows 11 and Windows 10 22H2 (VM); quitting or killing the app stops the helpers |
| WP9. Linux app scaffold | Rust, gtk4-rs and libadwaita-rs on the 1.6 API (pending owner confirmation of ADR 0013's sub-decisions); split view with all nine pages; CLI client; supervisor child; ksni tray with background fallback; GTK token CSS; contract fixture tests in Rust | WP3, WP6, WP7 | Builds on Debian 13, Ubuntu 26.04, current Fedora and Arch containers; tray works on KDE and Ubuntu; background mode verified on stock Fedora GNOME |
| WP10. Feature ports | One PR per parity row group: Queue and job detail; Learning; System; Settings pages; quick panel or tray menu; notifications; open at login; agents integration; phone access; assist; first-launch setup | WP8 or WP9 | The parity matrix cell gains evidence: fixture screenshots and a scripted walkthrough of the same flow as on macOS |
| WP11. Linux packaging | nFPM deb and rpm, signed apt and dnf repositories on Pages, AUR `agent-queue-bin` | WP9 | Install, launch, upgrade and remove smoke tests in Debian 13, Ubuntu 26.04, current Fedora, Arch and best-effort EL10 containers |
| WP12. Windows packaging | Per-user Inno Setup installer, Authenticode signing in the distribution workflow, winget manifest | WP8, owner's certificate choice | Install and uninstall without administrator rights on a standard user account; signatures verify with `signtool verify /pa` |
| WP13. Updates | Windows: NetSparkle core, `appcast-windows.xml` from the Pages tool, separate Ed25519 key. Linux: availability notice and restart after a package upgrade. Both through Go's update gate | WP6, WP11, WP12 | An update from build N to N+1 with a running job keeps the job and its output (as ADR 0005), on Windows and on Linux after `apt upgrade` and `dnf upgrade` |
| WP14. CI matrices | Required jobs: Go runtime on `windows-2022` and `windows-2025` (and `windows-11-arm` when arm64 is in scope); Linux distro containers for package install smoke tests; Windows and Linux app builds and fixture tests; tokens drift check. All feed `ci-required` | WP3, WP4, WP8, WP9 | A deliberately broken change fails each new required job |
| WP15. Screenshots | Fixture-driven capture for Windows and Linux, light and dark, matching the macOS set, for the README and the parity Evidence column | WP10 | One screenshot per main page and the quick panel or tray menu per OS and appearance |

## 6. Open items for the owner

- Confirm ADR 0013 sub-decision (a): Rust for the Linux app.
- Confirm ADR 0013 sub-decision (b): libadwaita on the 1.6 API.
- Choose the Windows code-signing certificate provider and identity (ADR 0015).
- Confirm ADR 0014, ADR 0015 and ADR 0016, which are proposed.

## 7. Sources

Checked on 2026-12-17.

- Windows App SDK [downloads and versions](https://learn.microsoft.com/en-us/windows/apps/windows-app-sdk/downloads), [overview and Windows 10 1809 floor](https://learn.microsoft.com/en-us/windows/apps/windows-app-sdk/), [self-contained deployment](https://learn.microsoft.com/en-us/windows/apps/package-and-deploy/self-contained-deploy/deploy-self-contained-apps), [unpackaged WinUI apps](https://learn.microsoft.com/en-us/windows/apps/package-and-deploy/unpackage-winui-app), [app notifications](https://learn.microsoft.com/en-us/windows/apps/develop/notifications/app-notifications/app-notifications-quickstart), [WindowsAppSDK#6071](https://github.com/microsoft/WindowsAppSDK/issues/6071).
- Windows design: [Fluent](https://learn.microsoft.com/en-us/windows/apps/design/), [NavigationView](https://learn.microsoft.com/en-us/windows/apps/design/controls/navigationview), [Mica](https://learn.microsoft.com/en-us/windows/apps/design/style/mica), [notification area](https://learn.microsoft.com/en-us/windows/win32/shell/notification-area), [`Shell_NotifyIcon`](https://learn.microsoft.com/en-us/windows/win32/api/shellapi/nf-shellapi-shell_notifyiconw), [H.NotifyIcon](https://github.com/HavenDV/H.NotifyIcon), [`StartupTask`](https://learn.microsoft.com/en-us/uwp/api/windows.applicationmodel.startuptask).
- Windows packaging and signing: [MSIX flexible virtualization](https://learn.microsoft.com/en-us/windows/msix/desktop/flexible-virtualization), [App Installer](https://learn.microsoft.com/en-us/windows/msix/app-installer/app-installer-file-overview), [winget manifests](https://learn.microsoft.com/en-us/windows/package-manager/package/manifest), [code signing options](https://learn.microsoft.com/en-us/windows/apps/package-and-deploy/code-signing-options), [distribution feature status (SmartScreen)](https://learn.microsoft.com/en-us/windows/apps/package-and-deploy/distribution-feature-status), [Windows 10 lifecycle](https://learn.microsoft.com/en-us/lifecycle/products/windows-10-home-and-pro), [Job Objects](https://learn.microsoft.com/en-us/windows/win32/procthread/job-objects), [`LockFileEx`](https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-lockfileex), [AF_UNIX on Windows](https://devblogs.microsoft.com/commandline/af_unix-comes-to-windows/), [hosted runner images](https://github.com/actions/runner-images).
- Updaters: [NetSparkleUpdater](https://github.com/NetSparkleUpdater/NetSparkle), [WinSparkle](https://winsparkle.org/), [Velopack](https://docs.velopack.io/) and [velopack#975](https://github.com/velopack/velopack/issues/975).
- Linux design and toolkits: [GNOME HIG](https://developer.gnome.org/hig/), [KDE HIG](https://develop.kde.org/hig/), [libadwaita styles and appearance](https://gnome.pages.gitlab.gnome.org/libadwaita/doc/1-latest/styles-and-appearance.html), [Settings portal](https://flatpak.github.io/xdg-desktop-portal/docs/doc-org.freedesktop.portal.Settings.html), [gtk-rs](https://gtk-rs.org/), [Relm4](https://relm4.org/), [gotk4](https://github.com/diamondburned/gotk4), [PyGObject](https://pygobject.gnome.org/), [Gir.Core](https://gircore.github.io/), [ksni](https://docs.rs/ksni), [libayatana-appindicator-glib](https://github.com/AyatanaIndicators/libayatana-appindicator-glib), [AppIndicator GNOME extension](https://extensions.gnome.org/extension/615/appindicator-support/).
- Linux platform and packaging: [StatusNotifierItem](https://specifications.freedesktop.org/status-notifier-item/latest/), [XDG Base Directory](https://specifications.freedesktop.org/basedir-spec/latest/), [XDG autostart](https://specifications.freedesktop.org/autostart-spec/latest/), [desktop notifications](https://specifications.freedesktop.org/notification-spec/latest/), [nFPM](https://nfpm.goreleaser.com/), [Debian repository format](https://wiki.debian.org/DebianRepository/Format), [third-party repositories](https://wiki.debian.org/DebianRepository/UseThirdParty), [Fedora packaging guidelines](https://docs.fedoraproject.org/en-US/packaging-guidelines/), [AUR submission guidelines](https://wiki.archlinux.org/title/AUR_submission_guidelines), [GitHub Pages limits](https://docs.github.com/en/pages/getting-started-with-github-pages/github-pages-limits), Debian [libadwaita](https://sources.debian.org/src/libadwaita-1/) and GTK 4 versions, [Ubuntu 26.04 libadwaita](https://www.ubuntuupdates.org/package/core/resolute/main/updates/libadwaita-1).
- Sandboxes: [Flatpak sandbox permissions](https://docs.flatpak.org/en/latest/sandbox-permissions.html), [bubblewrap](https://github.com/containers/bubblewrap), [snap confinement](https://documentation.ubuntu.com/security/security-features/privilege-restriction/snap-confinement/), [classic confinement](https://snapcraft.io/docs/explanation/security/classic-confinement/).
