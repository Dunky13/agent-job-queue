# WP10, Linux: the Queue row group

First of the WP10 pull requests for Linux (one per parity row group, [spec](../specs/cross-platform-desktop.md) section 4). It ports the Mac's Queue page, job detail and log, file reveal and clipboard copy. Go decides every word, tone and action (ADR 0014); the shell only spells numbers and lays things out.

## What changed

- **Row** (`linux/src/rows.rs`): the Mac's `QueueJobRow`. A glyph from Go's `icon` (a waiting job shows its position number instead), the name, the detail line, the tags as chips, trailing **Run next**, **Start now**, **Cancel** (and **Open log** on a finished job with a log, as on the Mac), and a chevron. Move to end is in the context menu only, as on the Mac. A row opens the detail on a click, Enter or Space.
- **Detail line** (`linux/src/words.rs`): running (the word only when the state is not plain `running`, the elapsed time `of ~expected` or `over ~expected` in the caution tone, memory `of est.`), waiting (the word, Go's wait detail, `est.`), finished (the word, `ran`, `finished`). The elapsed time moves each second (`Shell::tick`). The number words (`duration`, `gibibytes`, `cores`, `cpu_load`, the fold line) are checked against `native/tests/fixtures/ui-copy.json`, the file the Mac and Windows tests read. They use a plain decimal point: the Mac formats with the locale, which GTK's `printf` does not follow.
- **Context menu**: secondary click, long press, Menu key or Shift+F10, in the Mac's order: Show details, Open learned workload (when Go names one), Open log, then Run next, Move to end, Start now…, Cancel job…, each only when Go shows the action. Open learned workload opens the Learning page for now; selecting the group comes with the Learning PR.
- **Lists**: counts in the headers, the Mac's empty states (Nothing running with the command to copy, Queue paused, Nothing waiting, Nothing finished yet), and the fold after five waiting jobs (**Show N more waiting**, **Show fewer**).
- **Job detail** (`linux/src/detail.rs`): the window's inspector (`AdwOverlaySplitView`, end side). The grid follows the Mac's order and wording (Project, Branch, Directory, Executable, Phase, Submitted, Started, Finished, Prediction, Expected duration, Measured usage, CPU cost, Admission, Learning; "Not provided" for an empty value). **Output** shows the latest 64 KB of the log, read off the main thread, with **Refresh** and **Open log**; a missing log and a job with no log say so. **Done** and Escape close it and focus returns to the row.
- **Desktop** (`linux/src/desktop.rs`): `Request::Open` goes through `GtkFileLauncher` (which uses the OpenURI portal when sandboxed), `Request::Reveal` through its open-containing-folder call (`FileManager1.ShowItems` over D-Bus, or the OpenURI portal when sandboxed), `Request::Copy` through GTK's clipboard. A failure is told in a toast. The Queue page itself only opens and copies, as on the Mac, where reveal serves Settings.
- **Evidence**: `--screenshot FILE` with `--fixture` (and `--select JOB_ID` for the detail) saves the window as a PNG (`linux/src/capture.rs`). The `linux-app` job shifts the Mac's capture fixture (`queue-tool shift-fixture`, as `scripts/capture-native-screenshots.sh` does) and uploads light and dark captures of the Queue and of job 101's detail as `linux-screenshots-N`, with the Mac's main-window capture `mac-job-detail.png` (dark, Queue with job 101's inspector) beside them.

## Review round

- **Go publishes the row rules** (ADR 0014; `internal/wire`, `internal/policy`): `elapsedTone` (caution once a running job passes its estimate), `statusInLine` (false only for a plain running job) and `actions.openLog` (a finished job that kept a log). The Rust shell no longer compares elapsed with expected or reads `state`. The status fixtures are regenerated; the Windows contract (`Snapshot.cs`) and the dashboard schema know the new fields. Windows (#199) and the Mac can consume them.
- **Shared copy** (`native/tests/fixtures/ui-copy.json`, keys `queueRows` and `detailLines`): the button, menu, empty-state, section, detail-label and accessible-name templates, taken from the Mac. `internal/tooling/ui_copy_test.go` checks that each is a literal in the Mac's Swift source; the Linux tests compare what the widgets show with the file. Windows can read the same keys.
- **Layout**: below 1100 sp the inspector overlays the page; its header and output bar fit the narrowest width; below 560 px the row buttons show icons with the words as tooltips. The test asserts Done, Refresh and Open log are on screen and fully allocated and that GTK logs no negative-width allocation.
- **Enabled actions**: menu items and buttons follow Go's `enabled`, and a refused action sends nothing.
- **Accessibility**: a row's name is position, name, the status when the line omits it, the line and the tags, without the ticking elapsed time; the inspector opens with focus on Done (the window's default), values are labelled by their keys, Escape and Done return focus to the row.
- **Row names and dates**: one shared template for a row's accessible name (`rowName`: ', '-joined, no '·', no empty parts, no elapsed time) and the platform-locale date rule with the Mac's structure (`dates`, pinned to en-US and UTC for fixtures and screenshots through `AGENT_QUEUE_LOCALE=en-US`); both are in the spec's shared invariants.
- **Reloads**: a changed `logPath` for the open job is read again; each read has a generation, and closing forgets the output.

## Tests

- `linux/tests/words.rs`: the shared copy, and detail lines for every kind of job in the shared `queue.json`.
- `linux/tests/gtk.rs` step 11 is the scripted walkthrough of the Mac's flow: rows say what the Mac's row says; the elapsed time moves on a tick; every empty state and the copy request; the fold opens and closes; Show details opens the detail with Go's words and fields; the log loads, is missing, or is absent; Open log from the row and the detail; Done closes. Step 12 uses the window's real clipboard and file routes. Steps 2 and 10 were updated to the Mac's button order.
- `linux/src/desktop.rs`: the 64 KB log tail, cut and uncut.

## Not in this PR

- The queue controls above the lists (parallel limit, scheduling, Drain), the paused, drain and legacy banners with their Resume and Stop draining buttons, the host meters and the footer line: they belong to the Scheduling settings and System groups.
- A light Mac capture of the main window: the committed `mac-job-detail.png` is dark, so the light pairing is the Linux half only.
- Real-desktop checks (a file manager really opening, the Orca walkthrough) are NOT PERFORMED; they need a session (spec section 4.1).
