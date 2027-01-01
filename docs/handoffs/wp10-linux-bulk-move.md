# Linux: moving several waiting jobs, and the tray menu

Two parity gaps of the GTK app (`linux/`).

## Result

- **Moving several waiting jobs** follows the Mac ([queue-bulk-move](queue-bulk-move.md)): a check button on each movable waiting row while more than one job waits, and a `GtkActionBar` below the lists with the count, **Clear**, **Move to top** and **Move to end**. One `agent-heavy next|last ID...` call; Go decides and words every refusal, and the selection stays when it refuses.
- The selection survives a refresh and drops a job that stopped waiting. Focus that is in the bar or on a check button that goes moves to a job. On a narrow page the two moves show icons, as the rows' buttons do.
- After a move the keyboard goes with the moved jobs: the fold opens and the list scrolls if they moved out of sight. A refusal also shows whole on the bar, as a toast cuts a long one off. Each pick is announced with the count.
- The result is a toast, and on libadwaita 1.5 also one announcement to a screen reader. Single-row actions behave as before.
- **Tray:** the menu now has the update line the [spec](../specs/cross-platform-desktop.md) lists for it (the About page's "Agent Queue … is available", after **Open window**, a line with no action). It shows after a check of this run found a newer build. The update-waiting line is still WP13.
- **Stop waiting** was offered while helpers finished after phone access was turned off, where Go refuses `stop-waiting`, and never during Quit, where Go accepts it, because the app stopped reading status lines then. Quit now reads them until `supervise` ends, and the item shows only then.
- An open Cancel or Start now question follows the job: when Go's words change (a waiting job started), a new dialog replaces it on the safe button and is announced, and the old one's answer is ignored. When Go no longer allows the action it closes. `linux/tests/gtk/question.rs`.
- `--pick ID,ID` picks jobs of a recording, for the captures.

## Tests

- `linux/tests/gtk/bulk.rs`: the real `Shell` against a stand-in controller.
- `linux/tests/tray.rs`: the real app beside a fake tray host, its menu read and clicked over `com.canonical.dbusmenu` through setup requirement, starting, failed, ready, a helper stopping on its own (no item) and finishing during Quit, each with an update available. Retry, Stop waiting and Quit are checked by the command `supervise` is given; Open window and Settings by the app's request log.
- Before this, the only check of Stop waiting was Go refusing it when nothing was stopping.

## Not covered

- A real tray host, screen reader or GNOME and KDE session.
- The tray test reads the menu with an update available; the menu without one is not read.
- What Go does with `stop-waiting` while a real helper is stopping.
