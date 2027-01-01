# WP10, Windows: moving several waiting jobs, and Stop waiting

Two parity gaps of the WinUI 3 app, one commit each.

## Moving several waiting jobs

The Mac's change is [queue-bulk-move.md](queue-bulk-move.md). Go decides what may move, moves all of the selection or none, and words the result and every refusal.

- **Rows:** a waiting row has a checkbox while more than one job waits and Go lets it run next. Space on the row toggles it, Shift+Space and Shift+click extend from the last pick, Ctrl+click toggles, and Ctrl with Shift keeps the other picks. Each pick is announced, and a held Space picks once. Enter and a plain click still open the job's detail. Space on any other row still opens the detail.
- **Bar:** below the scrolling lists, so the first pick shifts no row: "N selected", **Clear**, **Move to top**, **Move to end**. A move is one `agent-heavy next|last ID... --json`. The selection stays when it fails, and a job that stops waiting leaves it. When the bar goes while holding the keyboard, it goes to a moved or picked job, or to the fold's toggle when those are folded away; not to the page header. A refused move is brought into view.
- **Model:** `QueueSelection` in Core. Proof: `QueuePage.Bulk.Proof.cs`, run by `queue-light` and `queue-dark`; real keys and clicks in `queue-input`. Captures: `queue-selection-*`, `queue-selection-narrow-*`.

## Stop waiting

- Go accepts `stop-waiting` only while `supervise` shuts down, which on Windows is the app's Quit. So it shows only while the app quits and a helper reports `stopping`, in the window's startup bar, the quick panel and the icon menu. The line is "Waiting for the helpers to finish…".
- The icon therefore answers during Quit, for that time only, and nothing else acts: the panel's Open and gear are disabled, and its links, Retry, Resume and a double click do nothing. The window is not brought forward.
- This builds on the quit path of #280. A panel opened during the wait is closed for good like any other; Alt+F4 on it still only hides it.
- Quit cases `menu-quit-stopwait` and `menu-quit-waited`: a slow `supervise` (`--slow-helpers`, test builds only), the panel opened from the icon during the wait, Stop waiting pressed or not.
- While only the phone service stops (phone access turned off), it is not offered: Go would refuse it. The Linux app does offer it then.
- Captures: `startup-stopping-*`, `panel-stopping-*`, `tray-menu-stopping-*`.

## Open, for the owner

- The line "Waiting for the helpers to finish…" is this app's own wording; Linux shows the button without a line. Should Go or the shared copy own it?
- Every Quit with a running helper shows the line for a moment. Judge that on a PC.
- Quit from the setup page keeps the window's startup bar hidden; only the icon offers Stop waiting then.
- Picked jobs hidden by **Show fewer** still move, as on the Mac.

## Not included

- No bulk items in a row's menu, as on the Mac, although the bar is far from a row by keyboard.
- The Windows app has no drag reordering, and this adds none. **Start now** is unchanged.
- Quit with a helper that really takes long was not tried on a PC. The tests use a fake `supervise` and the captures a recorded state.
