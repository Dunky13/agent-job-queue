# WP10, Windows: moving several waiting jobs, and Stop waiting

Two parity gaps of the WinUI 3 app, one commit each.

## Moving several waiting jobs

The Mac's change is [queue-bulk-move.md](queue-bulk-move.md). Go decides what may move, moves all of the selection or none, and words the result and every refusal.

- **Rows:** a waiting row has a checkbox while more than one job waits and Go lets it run next. Space on the row toggles it, Shift+Space and Shift+click extend from the last pick, Ctrl+click toggles, and Ctrl with Shift keeps the other picks. Enter and a plain click still open the job's detail. Space on any other row still opens the detail.
- **Bar:** below the scrolling lists, so the first pick shifts no row: "N selected", **Clear**, **Move to top**, **Move to end**. A move is one `agent-heavy next|last ID... --json`. The selection stays when it fails, and a job that stops waiting leaves it. The keyboard goes to a job of the selection when the bar goes while holding it.
- **Model:** `QueueSelection` in Core. Proof: `QueuePage.Bulk.Proof.cs`, run by `queue-light` and `queue-dark`. Captures: `queue-selection-*`, `queue-selection-narrow-*`.

## Stop waiting

- Go accepts `stop-waiting` only while `supervise` shuts down, which on Windows is the app's Quit. So it shows only while the app quits and a helper reports `stopping`, in the window's startup bar, the quick panel and the icon menu. The line is "Waiting for the helpers to finish…".
- The icon therefore answers during Quit, for that time only. The window is not brought forward.
- While only the phone service stops (phone access turned off), it is not offered: Go would refuse it. The Linux app does offer it then.
- Captures: `startup-stopping-*`, `panel-stopping-*`, `tray-menu-stopping-*`.

## Not included

- The Windows app has no drag reordering, and this adds none. **Start now** is unchanged.
- Quit with a helper that really takes long was not tried on a PC. The tests use a fake `supervise` and the captures a recorded state.
