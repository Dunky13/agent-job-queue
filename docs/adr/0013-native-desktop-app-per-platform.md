---
status: accepted
---

# A native desktop app per platform

Agent Queue ships only on macOS. The owner wants the same app on Windows and Linux, with one design language that still feels native on each platform: Fluent on Windows, the Human Interface Guidelines on macOS, and the GNOME and KDE guidelines on Linux. Someone who knows the app on one OS should find their way immediately on another. The Go backend already carries the queue, the scheduler, learning and phone access. The Swift app reaches it only by spawning `agent-heavy ... --json` and `agent-remote ...` (`native/Client/QueueClient.swift`), and it supervises the daemon, scheduler and phone-access helpers with a lifeline pipe on fd 3 (`native/Shell/AgentSupervisor.swift`). A new shell therefore needs no new backend API, only the platform runtime the backend still lacks.

The owner decided:

- **D1. A native app per platform.** macOS stays Swift with SwiftUI and AppKit. Windows uses WinUI 3 on the Windows App SDK in C#. Linux uses GTK 4.
- **D2. Tray.** Linux gets a native tray menu through StatusNotifierItem (AppIndicator): job counts, the top jobs, **Open window** and **Quit**. When no tray host runs, which is stock GNOME on Fedora, Debian and Arch, the app runs in the background and uses notifications. Windows gets a real notification-area flyout panel like the macOS panel.
- **D3. Support floor.** Windows 10 22H2 and Windows 11 on x64, with arm64 as a stretch goal. The current Ubuntu LTS, Debian stable, the current Fedora and Arch. RHEL, AlmaLinux and Rocky Linux are best effort. macOS is unchanged.
- **D4. Updates.** Linux updates through package managers: signed apt and dnf repositories and an AUR PKGBUILD; the app only notifies. Windows gets a Sparkle-like in-app updater.
- **D5. Native packages, no Flatpak or Snap.** The reason is stated precisely below.
- **Linux binding language.** Rust with gtk4-rs and libadwaita-rs, without Relm4 at first.
- **libadwaita.** The Linux app uses libadwaita with a minimum of 1.5, which Ubuntu 24.04 LTS ships and supports until 2029. It follows the system accent color only when libadwaita 1.6 or later is present at run time.

The shared design language is fixed in the [cross-platform desktop spec](../specs/cross-platform-desktop.md): the same page names and order, status words, colors, mark states and the click rule from [ADR 0008](0008-single-window-app-shell.md). Policy moves into Go so every shell renders rather than decides ([ADR 0014](0014-shell-policy-in-go.md)). Installation and updates are [ADR 0015](0015-windows-install-and-updates.md) for Windows and [ADR 0016](0016-linux-packaging-and-updates.md) for Linux; the Windows implementation choices (packaging model, sign-in launch, tray library, SDK pin) are recorded in ADR 0015.

## Why no Flatpak or Snap (D5)

The daemon's process ownership is fail-closed. It records each worker's PID, birth time and process group, and it trusts a process only when a complete process-table listing shows that identity (`internal/census`). A listing it cannot trust, or a recorded process it cannot see, never reads as a process that exited. The app owns the helpers, and agents submit jobs with `agent-heavy run` from their own terminals, outside the app.

- **Flatpak** runs every app through bubblewrap with a new PID namespace. The sandbox "has no access to processes outside the sandbox" ([Flatpak sandbox permissions](https://docs.flatpak.org/en/latest/sandbox-permissions.html); bubblewrap's `--unshare-pid`, [bubblewrap](https://github.com/containers/bubblewrap)). A daemon started by the sandboxed app would see neither the callers nor any process started outside it, and its PIDs would not match the host's, so ownership checks would fail closed on every job. The sandbox's `/usr` is the Flatpak runtime, so queued commands would also run against the runtime's toolchain instead of the host's. Escaping with `flatpak-spawn --host` defeats the sandbox, and the processes it starts are outside the sandbox's PID namespace again.
- **Snap** strict confinement uses a mount namespace, AppArmor, seccomp and device cgroups, not a PID namespace ([Ubuntu snap confinement](https://documentation.ubuntu.com/security/security-features/privilege-restriction/snap-confinement/)). It still cannot run arbitrary host executables, which is exactly what a queue of build commands does. That is the use case for classic confinement, which applies no confinement and needs a manual Snap Store review ([classic confinement](https://snapcraft.io/docs/explanation/security/classic-confinement/)). A classic snap adds nothing over a native package except a second update channel.

So the summary that sandbox PID namespaces break the fail-closed checks is exact for Flatpak. For Snap the blocker is that strict confinement cannot execute host toolchains and classic confinement is a native package in all but name.

## Linux binding language

Evidence checked on 2026-12-17:

| Option | Maturity | Packaging on deb, rpm and AUR | Sharing with the Go backend | Agent implementability |
|---|---|---|---|---|
| **Rust**: [gtk4-rs](https://gtk-rs.org/) 0.11.5, libadwaita-rs 0.9.2 | Most active GTK 4 binding outside C; MIT licensed; used by many GNOME Circle apps. Pure-Rust StatusNotifierItem in [ksni](https://docs.rs/ksni) (0.3.9, December 2026). | One native binary linking the system GTK and libadwaita; vendored crates build offline in CI. We ship our own packages, so distro Rust packaging policy does not apply. | No shared types. The contract is the JSON wire types and their contract fixtures, exactly as Swift and the dashboard consume them today. | Strong compiler checks catch wrong signal and property use; GObject closures need the `clone!` pattern. Well represented in public code. |
| **Go**: [gotk4](https://github.com/diamondburned/gotk4) v0.4.1 (August 2026), gotk4-adwaita branches up to libadwaita 1.7 | Active but one maintainer; the libadwaita bindings trail (their README still states they are generated against 1.2.0 on the default branch). Generated code is MPL-2.0, the generator AGPL-3.0. | cgo; cold builds of the bindings are slow (the puregotk author reports about 15 minutes for a simple example). | Could import `internal/wire` directly. It also invites linking backend code into the app, against the CLI-only client rule in ADR 0014. | One language for the whole repository, but GObject lifetimes under Go's garbage collector are a known source of crashes and leaks. |
| **Python**: [PyGObject](https://pygobject.gnome.org/) | The reference GNOME binding; very mature. | Depends on each distro's `python3-gi`, GTK and libadwaita typelibs at run time; version skew shows up only when a user opens a page. | None. | Fast to write, but errors are found at run time. CONTRIBUTING.md keeps Python out of builds and tests. |
| **C#**: [Gir.Core](https://gircore.github.io/) 0.8.1 (July 2026) | Pre-1.0 and a small community. | Self-contained .NET adds tens of megabytes per architecture; trimming and AOT with GObject introspection are young. | Could share view-model code with the Windows app. ADR 0014 leaves little shell logic to share. | Same language as the Windows app. |

Rust is the most mature non-C GTK 4 stack, produces one native binary that fits deb, rpm and AUR packaging, and has a maintained pure-Rust tray implementation. Sharing Go types is not needed, because the fixture-tested JSON contract already binds Swift and the dashboard, and ADR 0014 removes most of the logic a shared language would have carried. Relm4 would add a second architecture layer on top of GObject; plain gtk-rs with composite templates is enough for pages that only render Go's decisions.

## libadwaita and its minimum version

libadwaita supplies the GNOME HIG building blocks the idiom map needs: `AdwNavigationSplitView` for the sidebar and `AdwOverlaySplitView` for the inspector (both 1.4), `AdwPreferencesPage` with `AdwSwitchRow` and `AdwSpinRow` (1.4) for Settings, `AdwAlertDialog` and `AdwAboutDialog` (1.5), toasts, and adaptive breakpoints. Plain GTK 4 would need each of these built by hand.

The minimum is 1.5 because Ubuntu 24.04 LTS ships libadwaita 1.5.0 and GTK 4.14 (and GLib 2.80, the floor for the app's own GLib calls, which the packages declare; AlmaLinux 10 ships 2.80.4 per its BaseOS repository), and is supported until 2029. Debian 13 ships libadwaita 1.7.6 and GTK 4.18.6 ([sources.debian.org](https://sources.debian.org/src/libadwaita-1/)), Ubuntu 26.04 ships libadwaita 1.9 ([ubuntuupdates](https://www.ubuntuupdates.org/package/core/resolute/main/updates/libadwaita-1)), and Fedora and Arch are newer. The system accent color API arrived in 1.6, so the app checks the run-time version and follows the accent only there; on 1.5 it uses libadwaita's default accent.

On KDE, libadwaita does not load GTK themes, so a KDE user sees Adwaita styling rather than Breeze-GTK. It follows the desktop's dark mode, and from 1.6 its accent color, through the Settings portal's `org.freedesktop.appearance` keys, which xdg-desktop-portal-kde provides ([Settings portal](https://flatpak.github.io/xdg-desktop-portal/docs/doc-org.freedesktop.portal.Settings.html); [libadwaita styles and appearance](https://gnome.pages.gitlab.gnome.org/libadwaita/doc/1-latest/styles-and-appearance.html)); libadwaita maps the accent to the nearest of its nine named accents. The [KDE HIG](https://develop.kde.org/hig/) is therefore met for color scheme, accent and behavior, not for widget styling.

## Consequences

- Three UI codebases: Swift, C# and Rust. Each renders Go's decisions (ADR 0014), so each holds only presentation, OS integration and the client that spawns the CLI.
- Every shell keeps the macOS architecture: the app owns its helpers, which stop when it exits for any reason, and the CLI is the only path to the backend. The backend needs Linux and Windows runtimes for identity, locks, private files, IPC and resource monitoring before either app can run (work packages in the spec).
- Contract fixtures gain C# and Rust consumers; `TestStatusContractGolden` and `TestLearningContractGolden` stay the single source.
- Ubuntu 24.04 LTS stays supported for the Linux app until its standard support ends.
- KDE users get Adwaita styling with their own dark mode, and their accent from libadwaita 1.6.
- Windows 10 22H2 reached end of support on 14 October 2025 ([lifecycle](https://learn.microsoft.com/en-us/lifecycle/products/windows-10-home-and-pro)) and gets security updates only through Extended Security Updates, which Microsoft extended for consumers to 12 October 2027. The floor should be revisited when that ends. No hosted GitHub runner runs Windows 10, so its acceptance needs a separate machine or VM.
- arm64 is a stretch target on Windows and Linux. The Go binaries cross-compile cheaply. The Windows and Linux apps need arm64 runners (`windows-11-arm`, `ubuntu-24.04-arm` exist in [runner images](https://github.com/actions/runner-images)), so arm64 packages are added once the x64 jobs are stable.
- No Flatpak, Snap or Microsoft Store listing.

## WP8 spike: the notification-area icon is raw `Shell_NotifyIcon`

[ADR 0015](0015-windows-install-and-updates.md) named H.NotifyIcon first and `Shell_NotifyIcon` as the fallback, to be decided by a spike in the Windows scaffold. The WP8 scaffold decides: **raw `Shell_NotifyIcon`** (`windows/AgentQueue/Tray/`), with the flyout panel built later as a borderless WinUI window of the app's own.

Evidence, checked 2026-12-19:

- **Version fit.** H.NotifyIcon.WinUI 2.4.1, the latest stable, depends on Microsoft.WindowsAppSDK 1.6.250108002 and targets `net10.0-windows10.0.17763`. Its 2.5.0 beta depends on the 1.8 WinUI package. The scaffold pins Windows App SDK 2.7.2 (the current stable line on NuGet, matching ADR 0015's pin), so neither release was built against it, and the library's own issue list carries an open report that it is unusable on the WinUI platform. Adopting it would tie the icon, which every launch needs, to a pre-release bridge across two Windows App SDK major lines.
- **Panel behavior.** The panel must open next to the icon, must not take activation from the previous app, and must dismiss on an outside click. Those need the icon's screen rectangle (`Shell_NotifyIconGetRect`), `NIN_SELECT` and `NIN_KEYSELECT` events with the version 4 callback layout, and control of the window's extended styles. Raw `Shell_NotifyIcon` gives all of them directly; a library popup would need to expose each, and H.NotifyIcon's issue list still carries a fix for a popup taking the foreground.
- **Size.** The raw icon is about 150 lines (`TrayIcon.cs`) plus 15 declarations, and it has no dependency to update with the Windows App SDK.
- **Check on a hosted image.** The CI launch check (`scripts/test-windows-app.ps1`) starts the published app on `windows-2025` and fails unless `Shell_NotifyIcon` accepted the icon and `Shell_NotifyIconGetRect` returned its rectangle, which is what the panel's placement uses.
- **What it costs.** The context menu in the scaffold is the Win32 popup menu, which does not draw in Fluent or follow dark mode. The quick-panel work package replaces it with a WinUI `MenuFlyout` hosted in the same borderless window.

The icon's glyph is drawn from the generated `design/mark/*.svg` in the taskbar theme's color (`SystemUsesLightTheme`), so no binary icon files are committed.

## Considered options

- **Wails or another web shell around the existing dashboard.** One UI for all three platforms, reusing `remote/static`. It cannot be native per platform: WebView2 and WebKitGTK render web controls, tray and panel support is thin, and the owner asked for each platform to feel native. The macOS app would also be replaced by a weaker one.
- **Qt (Qt Widgets or QML), possibly with Kirigami.** One codebase that looks at home on KDE. It looks like neither Fluent nor libadwaita, would replace a working Swift app, brings LGPL or commercial licensing obligations and a C++ or Python toolchain, and does not meet the "feels native on Windows" requirement.
- **.NET cross-platform UI (Avalonia, Uno).** Shares C# between Windows and Linux, but is neither native GTK on Linux nor WinUI's own controls on Windows.
- **Go, Python or C# for the Linux app.** See the table: slower and less maintained bindings, run-time-only errors, or a pre-1.0 binding.
- **Relm4 from the start.** A second architecture layer the render-only pages do not need; it can be added later without changing the contract.
- **Plain GTK 4 without libadwaita.** Follows Breeze-GTK on KDE, but every HIG building block would be built by hand.
- **A libadwaita 1.6 minimum.** Simpler accent handling, but it drops Ubuntu 24.04 LTS.
