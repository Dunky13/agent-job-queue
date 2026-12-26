# WP10, Linux: single instance and reopen, keyboard shortcuts and app commands

Fourth of the WP10 pull requests for Linux (one per parity row group, [spec](../specs/cross-platform-desktop.md) section 4; after [Queue](wp10-linux-queue.md), [System](wp10-linux-system.md) and [Scheduling](wp10-linux-scheduling.md)). It closes two rows: **Single instance and reopen** and **Keyboard shortcuts and app commands**. The Mac's behaviour and names (`AppDelegate`, `QueueAppAction`, the main menu) are the reference; GNOME's idioms carry them.

## What changed

- **One app per user** (`linux/src/instance.rs`, `main.rs`). The app is a `GApplication` with `HANDLES_COMMAND_LINE`. The first launch is the running app; every later launch is a remote that forwards its arguments to it and ends with the status the running app answers. The same `command-line` handler serves the first launch's own arguments and a second launch's, so the two cannot differ. `activate` (the launcher without arguments, a notification's default action) shows the window too.
  - **Requests**: no arguments (show the window), `--open-window` (the Mac's flag: always show the window, even with `--background`), `--page TITLE` (show that page, an unknown title is refused where it was typed), `--setup` (the Mac's setup window). `--setup` and `--page` together are refused.
  - **Refusals reach the launcher**: the running app answers a refused line with `printerr_literal` (a direct `gio` dependency with `v2_80`; GLib 2.80 is the floor: Ubuntu 24.04 and AlmaLinux 10 ship 2.80, Debian 13 2.84, Fedora and Arch newer), so the launching terminal reads why. A launch while the app is quitting is refused with status 1 ("Agent Queue is quitting. Start it again once it has stopped.") and does not show the window again.
  - **Hidden options never reach a running app**: `--fixture`, `--advice`, `--settings`, `--login`, `--typed-headroom`, `--appearance`, `--screenshot`, `--select`, `--size`, `--icon-theme`, `--debug-hide-page`, `--debug-probe`, `--debug-requests` and `--debug-shortcuts` configure the process that starts the app and are not in `USAGE`. A launch that carries one and finds the app already running is refused where it is made (status 2, `dbus-run-session` is named), and the running app refuses a forwarded line that carries one. A forwarded command line can therefore never make the running app read a fixture or write a file. They exist in release builds, as the Mac's `--fixture` does.
  - **`--background`** (the login entry, ADR 0016): the first launch starts with no window; a login launch while the app runs asks for nothing and is not forwarded at all. A login launch that names `--page` or `--setup` is served. The old `Activations` counter in `autostart.rs` is gone: the request, not a count of activations, says whether a window shows.
  - **Hidden in the tray, background mode with no tray host, or windowed**: all three are the same state for a request (a hidden window shown, an open window raised), because closing a window only hides it and the app holds itself.
  - **The options moved** from `main.rs` into `Options::parse`, so a second launch checks them where it was made and the running app parses what it is sent with the same code. The status (`--fixture` or `agent-heavy` beside the app) is read only in the running app: a second launch never looks for it.
- **Commands and shortcuts** (`linux/src/commands.rs`). One table, `COMMANDS`, registers every accelerator, builds the window's primary menu and fills the shortcuts window.

  | Command (the Mac's name) | Mac | Linux | Action |
  |---|---|---|---|
  | Open Agent Queue | File menu, status item | none (the tray's Open window, the launcher) | `app.open-window` |
  | Settings… | Command-Comma | Ctrl+Comma | `app.settings` (the Settings page the window is on, else General) |
  | About Agent Queue | application menu | none (the primary menu) | `app.about` (About and updates) |
  | Close Window | Command-W | Ctrl+W | `window.close` (hides; the app keeps running) |
  | Quit Agent Queue | Command-Q | Ctrl+Q | `app.quit` (helpers stop, jobs keep running) |
  | Refresh | Command-R | Ctrl+R | `win.refresh` |
  | Done (job detail) | Escape | Escape | the detail's own key |
  | Keyboard Shortcuts | none | Ctrl+? and Ctrl+F1 | `app.shortcuts` |

  The names are the Mac's, shared in `ui-copy.json` (`commands`) and checked against the Mac's Swift source by `TestQueueCopyIsTheMacsWords`. "Keyboard Shortcuts" and the group titles are GNOME's: the Mac has no such window.
- **The shortcuts window** is `GtkShortcutsWindow` (deprecated upstream from GTK 4.18 but present in every GTK the 1.5 floor can run on; libadwaita's `AdwShortcutsDialog` is 1.8 and later and is not used, not even behind a version gate: the window is built from the table, so a second implementation would only have to be kept in step). It lists every command that has keys, grouped (General, Job detail); each row is named for a screen reader as "Title, keys". One window at a time: asking again raises it.
- **The window's menu button** now reads Settings…, Keyboard Shortcuts, About Agent Queue, then Quit Agent Queue (the GNOME order, in the Mac's names). The tray's wording is unchanged (the spec fixes it: **Open window**, **Quit**).
- **Not commands of this app**, and why: Hide, Hide Others, Show All, Minimize, Zoom, Bring All to Front and Services belong to the window manager on Linux (GNOME has no Hide or Zoom, and Super+H or the title bar's menu is the window manager's); Undo, Redo, Cut, Copy, Paste and Select All are GTK text widgets' own (Ctrl+Z, X, C, V, A). **Report a Problem…** has no Linux counterpart yet: the Mac builds its issue URL from the macOS version and a crash report, and there is no Linux `ProblemReport`.
- **Captures** (`scripts/linux-app-checks.sh`): `linux-shortcuts-light` and `-dark`, the shortcuts window itself (`--debug-shortcuts`), uploaded by the `linux-app` job with the others as `linux-screenshots-N`.

## Decisions to check

- **No session bus: the app refuses to start** (prints why, exit 1) rather than run unguarded. `GApplication` quietly runs as a non-unique app when there is no bus, which would break "never two apps for one user" and start a second set of helpers. A desktop session always has a bus; a bare shell does not, and the message names `dbus-run-session`.
- **The desktop file is not `DBusActivatable`** (also in ADR 0016 and spec 4.1, pinned by a test in `lib.rs`). D-Bus activation has `ActivateAction` and `Open`, but this app's launch options would need a parallel mapping (desktop-file `Actions=`, one per option) and a service file for the deb, rpm and AUR packages to install and keep in step; `--background` must not activate anything; and a second launch from the launcher already reaches the running app through `GApplication`'s own uniqueness. The one thing it would add (a notification click starting an app that is not running) cannot happen: the app is running when it sends one.
- **The launcher's startup id** (`StartupNotify=true` stays). GDK has a library constructor that copies `XDG_ACTIVATION_TOKEN` and `DESKTOP_STARTUP_ID` and unsets both before `main` runs (gdk/gdk.c, `stash_and_unset_environment`, in 4.14.5 and every later version), so the environment cannot carry the id and neither can an argument built from it. `GtkApplication` forwards the copy as `activation-token` and `desktop-startup-id` in the platform data: from 4.18 straight from `gdk_get_startup_notification_id()`, but in 4.14 and 4.16 (the Ubuntu 24.04 floor is 4.14.5) only through `gdk_display_get_default()`, whose display takes the copy when it opens. A second launch never opened a display, so those versions forwarded nothing. The launching side now calls `gtk::init()` once it knows it is a remote (a no-op with no display), and the running app reads both keys from `command_line.platform_data()` and sets the id on the window before presenting. The test sets each variable on a second launch and requires the running app to apply it; it ran on all four distributions' GTK (4.14 to 4.24). That a compositor then raises the window or a launcher ends its busy cursor is NOT PERFORMED.
- **Settings… keeps the Settings page** the window is on and otherwise opens General (the Mac's `show(.settings)`); the tray's Settings is the same request.
- **The shortcuts window's header** is GTK's own "Shortcuts" whatever its title property says, so the window carries that word and the menu item is the HIG's "Keyboard Shortcuts"; the test reads the header.
- **`--setup` shows the main window for now.** The setup window itself is its own parity row (planned). The request is routed, served by the running app and logged, so that row only has to give `Request::Setup` a window.
- **Ctrl+W hides, never quits**, with or without a tray, because closing the window never stops the app (spec section 2, App presence) and Quit is Ctrl+Q. In background mode with no tray, Ctrl+W leaves a running app that a launch (or a notification click) brings back.
- **Accelerators are tested through GTK's own table** (`actions_for_accel`, `accels_for_action`), not through synthesized key events: GTK 4's test helpers cannot send a key, and the CI display has no keyboard or window manager.
- **`--debug-requests`** prints one line per request the running app serves (`request: page Scheduling`, with `(activation ID)` when a startup id came with it). It is one of the hidden test options above, inert on a forwarded line, and exists so the two-process test can see what reached the first app.

## Tests

- `linux/tests/instance.rs` (the real binary, twice, on a private `dbus-daemon` per test; every wait, the launches included, is on a process or the running app's output, with a watchdog that kills the launch and fails saying what it awaited): the launcher's startup id and `--open-window` reach the running app; a launch with a fixture or capture option is refused at the launch and, sent straight to the running app over D-Bus, by the running app (status 2, no file written); a second launch with no arguments, `--page` and `--setup` reaches the first and ends 0; the first app keeps running; a `--background` launch ends 0 and reaches no one (proved by order: the next launch is the next thing the app serves); a login launch with `--page` is served; a launch with an unknown page is refused with status 2 and reaches no one; with no bus the app exits 1 and says so.
- `linux/tests/gtk.rs` step 17 (`linux/tests/gtk/commands.rs`): each command's keys through GTK's accelerator table in both directions (the Mac's mapping spelled out, and no key bound twice), every action exists, the primary menu, Settings keeps the current Settings page (and opens General from any other, for the action and for the tray's request), About opens About and updates, Close Window hides and quits nothing and Open Agent Queue brings it back, the shortcuts window (one at a time, a row per command with keys, the keys as registered, accessible names, groups), Quit once. every GTK, libadwaita and GLib-GObject warning or critical is counted by the harness (the Gtk handler no longer drops what is not an allocation warning) and step 17 asserts none.
- `linux/tests/words.rs`: `commands` copy equals `ui-copy.json`. Go: `internal/tooling/ui_copy_test.go` checks the same words against the Mac's source.
- Unit: `instance.rs` (the options and the requests they make, refused combinations), `commands.rs` (no shared keys, no platform words), `lib.rs` (the desktop file is not D-Bus activatable).

## Not done and not verified

- **A launch during Quit** is refused by code only: the window for it is the few milliseconds the helpers take to stop, and no test holds it open.
- **A real key press**, **Orca**, and **a second launch from a real GNOME or KDE launcher** (window focus through the activation token on Wayland, which needs a compositor): NOT PERFORMED. The spec's manual checklist has the row.
- **Hidden in a real tray** (Plasma, Ubuntu's AppIndicator): the two-process test has no tray host, so it covers a windowed app and background mode; a hidden window is covered in process (step 17).
- **The Setup window** itself, and **Report a Problem…**, are other rows.
- **The shortcuts window's captures are CI artifacts only**: the Mac has no such window to pair with.
- Fedora and Arch run only in CI.

## Next

1. The Setup window row gives `Request::Setup` its window (`instance::serve`).
2. Windows: the same command names (`commands` in `ui-copy.json`), Ctrl for Command, a second launch that activates the running app.
3. The remaining Linux rows: Agents (in progress elsewhere), Phone access, About and updates, Permissions, Assist, notifications.
