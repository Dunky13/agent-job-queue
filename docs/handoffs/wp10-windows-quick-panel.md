# WP10, Windows: the quick panel and the icon menu in the system's theme

Two parity cells of the [cross-platform desktop spec](../specs/cross-platform-desktop.md) (section 2, "Status icon menu" and "Quick panel"; section 4, their parity rows), in one change because they are one surface, the notification-area icon: a left click opens the quick panel, a right click opens the menu. The Mac's panel is `native/MenuBar/MenuBarPanel.swift` and its status item is `MenuBarController.swift`; Go decides every word and count ([ADR 0014](../adr/0014-shell-policy-in-go.md)) and the shell draws them.

## Result

- **The quick panel** (`windows/AgentQueue/Flyouts/`): a flyout window at the icon, opened by a left click or Enter or Space on the focused icon, closed by a second click, Escape, losing the activation and opening the window from it.
  - **Not in the taskbar or Alt+Tab**: a tool window from the moment it exists (`WS_EX_TOOLWINDOW`, `AppWindow.IsShownInSwitchers = false`), with the context-menu presenter (no frame, no caption).
  - **Backdrop**: Acrylic on Windows 11, the page's solid color on Windows 10 and in a contrast theme.
  - **Placement** is arithmetic in Core (`PanelPlacement`, tested on any OS): the edge is the one the work area has lost to the taskbar (the nearest monitor edge when the taskbar hides), the panel is centered on the icon along it, 4 device-independent pixels from it, kept 8 from the work area's edges, at the scale of the monitor the icon is on (the window is moved onto that monitor first, so Windows rescales it before it is sized). An icon in the overflow flyout stands inside the work area above the taskbar and gets the same rule. A content taller than the work area gets all of it and scrolls. An icon the shell has not placed yet stands at the taskbar's end.
  - **Content, as the Mac's** (`PanelModel`, `PanelView`): the mark, the name and the gear to Settings; the status pill (Go's word, none for a running queue, Go's count line, "Unavailable" in the critical tone after a failed read) and the scheduler's notes as the button that opens System; the host meters; the failed-read banner, the paused banner with Resume and the drain banner with Stop draining or Remove drain; the empty state with the command to copy; **Running** with at most five jobs (state glyph, name, elapsed time and memory against the estimate, labels) and "N more running"; "N job(s) waiting" and "N failed recently"; the last change's sentence; Open Agent Queue. A click on a job opens it in the window, on the waiting count opens the window, on the failed count opens the Queue page, on the gear opens Settings. There are no row actions: the Mac's panel has none. Resume and Stop draining go through the Queue page's `QueueCommand` and `ConfirmDialog` (shared now), so a confirmation Go asks for is the same.
  - **Startup, failure and paused states** show what the icon's menu shows: the helpers' startup line, with Retry after a failure; a setup requirement is in that same line (`SetupWords.Tray*`), so the panel shows it with no code of its own; the panel's announcement while they start is that line.
  - **It reads the monitor the app has**: it listens to `QueueMonitor.Changed` only while open, ticks the elapsed times with one timer only while open, asks the monitor (not a second poll) for a read when it opens, and makes the monitor read at the window's pace while open. Hidden, it has no listener and no timer. Nothing waits on a process on the UI thread: every read and change is awaited.
  - **Keyboard**: it takes the keyboard when opened (a ring only for the keyboard), on the first running job, through `FocusWish` (given once the window is active and the panel laid out, whichever comes last, and never over a place the person moved it to); arrows move through each list (they are `ListView`s), Tab goes gear, notes, jobs, counts, Open; Escape closes it and the keyboard goes back to the window that had it. UI Automation: the window is "Agent Queue quick panel", the lists are named, each job is a list item named as on the Queue page with its place in the set. The status is announced once on opening.
- **The icon menu in the system's theme** (`TrayMenuHost`): a WinUI `MenuFlyout` in a one-pixel flyout window at the pointer or the icon (right click, and the menu key or Shift+F10 on the focused icon, which Windows sends as the same event with the icon as anchor). The rows come from one list in Core (`TrayMenuItems`), which the native menu is drawn from too: the helpers' startup line (disabled) and Retry above the items while they start or failed, Open Agent Queue, Settings… with Ctrl+, shown, a separator, the quit explanation as a disabled note, Quit Agent Queue. The update lines wait for the updater. It closes on Escape, on a click elsewhere and when another window takes the activation, and runs the chosen command after it has closed. **When the flyout cannot open the native menu is used** (`TrayIcon.ShowNativeMenu`), as is the click's old behaviour (open the window) when the panel cannot open.
- **Ask agent**: after Stop, Send lost its accent fill (found on a real PC). The dialog's default-button state is dropped once Stop, which shares the row, has come and gone, so `PrimaryButtonStyle` now carries the accent until an answer shows. The walkthrough checks Send's fill against Close's before Send and after Stop.

## Decisions to check

- **Where the panel opens.** Centered on the icon along the taskbar's edge, as the Mac's hangs under its item; the Windows 11 flyouts (network, volume) sit flush to the corner instead. Say if the corner is wanted.
- **A click on the waiting count opens the window** (the Mac's does), and the failed count opens the Queue page, where Finished is; the Mac scrolls to it, which the Queue page has no way to be asked.
- **Losing the activation closes the panel** (the task's rule). The Mac's does not close when another app takes focus, so an operator can watch it while a job opens a browser; on Windows that is a pinned window, which this is not.
- **No row actions, no Run next or Cancel**, as the Mac's panel.
- **A click on the icon that closes the panel does not reopen it.** Windows takes the activation from the panel as the press begins; `PanelState` notes a press that closed it on the icon and ignores the selection that ends it. A press that never becomes a selection (dragged off the icon) leaves that note until the next close, so the next click on the icon is ignored once. Owner: accept, or have the icon's press and release read (`WM_LBUTTONDOWN`/`UP` come with callback version 4).

## Evidence

- `AgentQueue.Core.Tests/PanelTests.cs` (fails without the change, which adds the types it tests): the placement table over edges, monitors with negative coordinates, 100 to 200 % and 125 %, the overflow flyout, a taskbar that hides, content taller than the screen, a screen too small for the margins and an icon the shell has not placed; the panel's open, close and swallow rules; the panel's model against the shared queue fixture (counts, top five, status words, announcements, a failed read, the startup line); the words against the Mac's Swift source; the menu's rows, order, key text and enabled states.
- `scripts/test-windows-app.ps1`: `panel-proof` (the in-process proof, 35 or more checks), `panel-keys` (real arrows, Tab, Shift+Tab and Escape on the open panel, the keyboard's return), `menu-escape` and `menu-click` (a real Escape, and a real click on Settings… as the first click, read through UI Automation), captures `panel-*`, `panel-menu-*` and `panel-startup-failed-*` in light and dark, `panel-high-contrast` and `panel-menu-high-contrast` (the script turns High Contrast on for them and off again), and the `tray-menu-failed-*` capture over the new menu. No wait is a fixed time: files, the process, and bounded reads of what UI Automation says.
- The hidden-panel check reads `listening`, the elapsed timer and the monitor's flag, and that a status that changes while hidden is not drawn into it (`Renders` does not move).

## Not done and not verified (needs a real PC)

- Everything under the launch check ran on the hosted runner only; no real taskbar on the left, right or top, no second monitor, no 125 or 175 % or mixed-DPI pair, no taskbar that hides, no icon in the overflow flyout. The maths is tested; where Windows puts a window moved across monitors with different scales is not.
- A real click on the icon closing the open panel without reopening it (the swallow rule), and the panel closing when another app takes focus.
- Narrator and NVDA on the panel and on the menu (the names and roles are read by UI Automation on the runner; what the readers say is not), and the menu key and Shift+F10 on the focused icon.
- The hosted menu against a native one in what people rely on: the first click, Escape and dismissal by another window are proved on the runner. **Screen reader behavior of the hosted menu is not compared with the native menu's**; if Narrator treats it worse, `TrayFlyouts` can answer a context-menu gesture with `false` and the native menu comes back (it stays in the build for that, and for a flyout that cannot open).
- The menu's long quit explanation on one line makes a wide flyout, as the native menu's does; a one-line disabled item cannot wrap in a `MenuFlyout`.
- Windows 10: the solid panel and the flyout menu are untested there.

## Owner questions

1. Corner or centered on the icon (above)?
2. Should the panel stay open while another app has focus, as the Mac's does, with only Escape, a second click and Open closing it? The task says it closes on losing activation.
3. May `WM_LBUTTONDOWN`/`UP` be read from the icon to replace the swallow note?
4. After the updater exists, the update lines join the menu and the panel's foot (the Mac has them in both).

## Next

Run it on a real PC on the matrix above; owner decisions 1 to 3; the updater's lines (WP13).
