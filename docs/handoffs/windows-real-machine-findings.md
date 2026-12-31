# Windows: findings from the first run on a real PC

Windows 11, 150% scale, dark theme. Spec: [cross-platform-desktop.md](../specs/cross-platform-desktop.md). Shells render, Go decides; the Mac's words and order stay.

## Fixed

- **Swap.** `swapUsedBytes` was commit charge above physical memory (6.38 GiB where the page file held 0.18 GiB). It is now the page-file use from `EnumPageFilesW` (`winproc.PageFileInUse`; documented, no WMI, no process, no rights; its sizes are in pages). The brake does read this figure: it engages on 256 MiB of growth over 60 s (`swap_brake.go`), besides the in and out rates, so on Windows the brake now judges real page-file growth. A real API error fails the host sample, because the contract (Go, Swift, Rust, the dashboard) has no unknown swap figure. **No page file:** Microsoft's page says the callback runs "for each installed pagefile" and is silent about a machine with none, so a FALSE answer that carries no error reads as 0 used, and any other error is returned (`pageFileBytes`, tested). Not yet run on a PC with the page file off; that run would confirm the reading.
- **`agent-heavy version`** failed on the Unix service-metadata stub. On Windows it now reports the build and release version linked into the binary (`linkedBuildReport`; `scripts/build-windows-payload.ps1` links `buildinfo.version` from `VERSION` or `-Version`, and checks `version --json` after the build), the same source as `version --build`; the app owns the install there, as for `agent-remote`. Nothing on disk is read, so no ownership check is weakened. `update-check` already fails with its reason on every platform but Linux. No other `--help` command reaches the stub.
- **Close buttons.** The Queue bar's (now only a failed change) is "Dismiss message", the first-run hint's "Dismiss the notification area hint". The window's own stays "Close". WinUI makes the bar's template only when it is first measured, so it is named when the bar is shown, not at Loaded. A bar closed by hand gives its space back and leaves the keyboard on Refresh.
- **Spin buttons** are "Increase Memory headroom", "Decrease CPU headroom" and so on.
- **"Job #0 resumed."** cleared after five seconds on the Mac (`QueueFooter`) and stayed on Windows. A change's sentence is now the footer's line for five seconds, as on the Mac, so the list never changes height and no focused control goes away. It is told once to a screen reader, and its five seconds run only while the page and window are on screen. A failure stays in the bar, said at once, until it is closed or a change succeeds. That is a deliberate difference: the Mac clears its error at the next good read (every two seconds), too soon to read, and Windows has no event for a read that changed nothing.
- **Clipped "est. 1 G...".** The row's detail line was one line that shortened its last part. It now wraps between parts, a deliberate difference from the Mac's `lineLimit(1)`. Only a part wider than the whole row still shortens.

## Same on the Mac and Linux (shared behaviour, nothing changed)

- **A cancelled running job reads "Failed (exit 130)" in the critical tone.** Go's `StatusWord` words any non-zero exit that is not 137 or 143; a cancel ends the command with SIGINT (130). Reproduced with the real daemon on macOS: `state=done exit=130 word="Failed (exit 130)" tone=critical`. Whether 130 deserves the "Stopped" treatment 143 has is the owner's decision.
- **"paused by an unclean restart" after a normal Quit with a running job.** `agent-heavy status` prints it for `pausedByRestart`, which the daemon sets whenever it starts with active jobs (`queue_daemon.go`, "dirty"). The Mac's quit text says the same ("the queue reopens paused if any were active"), and both shells show Go's "Paused after a restart; resume to run queued jobs."

## Open

- **Tray menu is light in a dark Windows.** `TrackPopupMenu` draws the classic menu. Windows has no documented dark mode for it; the only switch is the undocumented uxtheme ordinals (`SetPreferredAppMode`, `FlushMenuThemes`), which this change does not use. Supported options: (a) an owner-drawn menu (documented; about 150 lines of drawing and measuring, and owner-drawn items lose the system's accessible names unless set again); (b) the WinUI `MenuFlyout` in the planned quick-panel window (themed by the app, the natural home); (c) leave it light.
- **Tab reaches an InfoBar's Close after Refresh.** Probably the first-run hint, not a defect: it sits above the page and before it in the tree, opens after the window is shown, and Tab reaches it when the order wraps to the top. Nothing is changed; the Tab sequence from the PC settles it.

## Windows 10

- **Icon font.** `Segoe Fluent Icons` is a Windows 11 font, so Windows 10 22H2 drew empty boxes for three hard-coded glyphs (the job row's state icon, the fold's chevron, the footer's checkmark). They take `Ui.Symbols` (WinUI's `SymbolThemeFontFamily`, which falls back to Segoe MDL2 Assets). `TestWindowsIconsNeedNoWindows11Font` refuses a hard-coded icon font and any glyph not on the list of code points checked against Microsoft's Segoe MDL2 Assets table.
