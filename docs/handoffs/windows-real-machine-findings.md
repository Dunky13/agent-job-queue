# Windows: findings from the first run on a real PC

Windows 11, 150% scale, dark theme. Spec: [cross-platform-desktop.md](../specs/cross-platform-desktop.md). Shells render, Go decides; the Mac's words and order stay.

## Fixed

- **Swap.** `swapUsedBytes` was commit charge above physical memory (6.38 GiB where the page file held 0.18 GiB). It is now the page-file use from `EnumPageFilesW` (`winproc.PageFileInUse`; documented, no WMI, no process, no rights). The brake does read this figure: it engages on 256 MiB of growth over 60 s (`swap_brake.go`), besides the in and out rates, so on Windows the brake now judges real page-file growth. A failed read fails the host sample, because the contract (Go, Swift, Rust, the dashboard) has no unknown swap figure.
- **`agent-heavy version`** failed on the Unix service-metadata stub. On Windows it now reports the build linked into the binary (`linkedBuildReport`), the same source as `version --build`; the app owns the install there, as for `agent-remote`. Nothing on disk is read, so no ownership check is weakened. `update-check` already fails with its reason on every platform but Linux. No other `--help` command reaches the stub.
- **Close buttons.** The Queue notice's is "Dismiss message", the first-run hint's "Dismiss the notification area hint". The window's own stays "Close". Closing the notice by hand now also gives its space back.
- **Spin buttons** are "Increase Memory headroom", "Decrease CPU headroom" and so on.
- **"Job #0 resumed."** cleared after five seconds on the Mac (`QueueFooter`) and stayed on Windows. A success notice now clears after five seconds; an error stays, as the Mac's error does.
- **Clipped "est. 1 G...".** The row's detail line was one line that shortened its last part. It now wraps between parts. Only a part wider than the whole row still shortens.

## Same on the Mac and Linux (shared behaviour, nothing changed)

- **A cancelled running job reads "Failed (exit 130)" in the critical tone.** Go's `StatusWord` words any non-zero exit that is not 137 or 143; a cancel ends the command with SIGINT (130). Reproduced with the real daemon on macOS: `state=done exit=130 word="Failed (exit 130)" tone=critical`. Whether 130 deserves the "Stopped" treatment 143 has is the owner's decision.
- **"paused by an unclean restart" after a normal Quit with a running job.** `agent-heavy status` prints it for `pausedByRestart`, which the daemon sets whenever it starts with active jobs (`queue_daemon.go`, "dirty"). The Mac's quit text says the same ("the queue reopens paused if any were active"), and both shells show Go's "Paused after a restart; resume to run queued jobs."

## Open

- **Tray menu is light in a dark Windows.** `TrackPopupMenu` draws the classic menu. Windows has no documented dark mode for it; the only switch is the undocumented uxtheme ordinals (`SetPreferredAppMode`, `FlushMenuThemes`), which this change does not use. Supported options: (a) an owner-drawn menu (documented; about 150 lines of drawing and measuring, and owner-drawn items lose the system's accessible names unless set again); (b) the WinUI `MenuFlyout` in the planned quick-panel window (themed by the app, the natural home); (c) leave it light.
- **Tab reaches the notice's Close after Refresh.** Not reproduced from the code: on Queue the notice is after the header in the tree and on screen, and the first-run hint is before the page in both. Needs the screenshot or the Tab sequence from the PC.
