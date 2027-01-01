# Linux: small parity gaps with the Mac app

Gaps found by comparing the Mac app's behavior with the GTK app (`linux/`). It builds on
[moving several jobs](wp10-linux-bulk-move.md).

## Result

- **Questions.** Cancel and Start now name the job: its name, project and branch, and "Job #12 · Waiting", then Go's
  sentence. Start now already followed its job as Cancel does; it now has a test.
- **Tray.** The icon shows attention while the queue cannot be read, after a failed start, and under the scheduler's
  pressure notes (over the headroom, the swap brake), as the Mac's status item does. The tooltip is the Mac's label.
  The menu has the pressure notes (each opens System), **Resume queue** and **Stop draining** or **Remove drain file**
  when Go offers them, up to five running jobs (each opens its detail), "N more running", "N jobs waiting" and
  "N failed recently" (Queue at Finished). Waiting jobs are now the count, not lines, as in the Mac's panel.
- **Update notification.** A click opens About and updates.
- **Sidebar.** Queue carries running plus waiting; the row's accessible name says the counts.
- **Window.** Its size and whether it was maximized are kept in `$XDG_STATE_HOME/agent-queue/window.json` (0600). Its
  place is not: GTK 4 has no call that places a window, on Wayland or X11. The title names the page.
- **Refresh** shows a spinner and is off until the page has read.
- **Learning.** Ctrl+click picks a group or workload for a merge.
- **Overrun.** "Running longer than its ~X estimate" as the help on an overrun's time.

## Tests

- `linux/tests/tray.rs`: the real app's menu, icon and tooltip over D-Bus: pressure, paused with failures, and a queue
  that cannot be read; the clicks by the request log and the command `agent-heavy` is given.
- `linux/tests/gtk/parity.rs` (badge, title, overrun help, Refresh, Finished, window size), `question.rs`,
  `learning.rs`; unit tests for the tray's rule, the notification's target and the window state.

## Not ported

- Dragging to merge or split in Learning.
- Animated rows.

## Not covered

- A real tray host, KDE or GNOME session, screen reader or window manager. Whether maximized is restored depends on the
  window manager; the tests run without one.
- The pointer's Ctrl+click: the test calls what the gesture calls, with the modifier given.
- A Resume or Stop draining from the tray that Go refuses is told in the window only, as a toast.
