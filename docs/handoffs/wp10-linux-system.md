# WP10, Linux: the System row group

Second of the WP10 pull requests for Linux (one per parity row group, [spec](../specs/cross-platform-desktop.md) section 4; the first is [the Queue group](wp10-linux-queue.md)). It ports the Mac's System page and the parts of the Queue page's controls that the Queue handoff left to this group. Go decides every word, tone and number (ADR 0014); the shell spells numbers and lays things out in libadwaita.

## What changed

- **System page** (`linux/src/system.rs`), in the Mac's order and words (`native/System/SystemSection.swift`):
  - **Resources**: the memory and CPU meters (queue jobs' share, other apps' share, a mark where the headroom starts, Go's pressure word in its tone on memory, Go's headroom labels, the Mac's legend lines), the swap line (`Swap X used · disk Y free`, with `collecting rates`), **Swap brake** with Go's word, tone and detail, and **Scheduler now** only while the controller is unavailable. The bars are stacked `GtkProgressBar`s coloured by CSS from the accent and the window foreground (no hex value); each meter is one accessible element with its name, state, legend and headroom.
  - The **over-headroom notice** from Go's template with its numbers spelled as the job rows spell them, and the link **Lower the limit or the headroom in Scheduling**, which opens that page.
  - **Using the most**: the hog rows (name, category chip, `4 GiB · 1.3 CPU cores · 5 processes`, Go's suggestion), the two empty states (nothing published, and short with no app large enough to name), in the computer's words.
  - **Queue advice**: read with `agent-heavy advice --json` when the page opens and when Refresh is pressed, shown with Go's word, tone and reason, the Mac's counts line, the other-apps sentence and **Change the limit in Scheduling**; a failed read is told at the foot of the page.
  - Without a scheduler (an older controller, or no reading yet) the page says **Resource monitoring unavailable**, with the Mac's two reasons.
- **Queue page controls** (`linux/src/ui.rs`): above the lists, as on the Mac, stacked: the status word and counts, then **Drain** (a menu button; Go's choices, one window action each so one Go refuses is off) with the scheduler's **notes** beside it as one button that opens System (the Mac puts the notes beside the status; a wrapping flow box did that here but mis-measured its height on GTK 4.14 and drew the notes over Drain in the Ubuntu 24.04 capture), and the **host meters** (memory with its pressure word, CPU, **Using the most**), and below the lists the **footer line** (`Last change 4:33 PM` in the platform's clock, `Updating queue…` while a change is applied, `Connecting…`, with a green or orange dot). The paused banner has **Resume** (`Resuming…`), a **drain banner** (Go's text, the Mac's end-time rule, **Stop draining** or **Remove drain** for a drain file that cannot be trusted) and the **legacy slot** notice. Each asks Go's action state first and sends nothing when Go refuses it or the last read failed. The error banner uses the Mac's headings (**Queue unavailable**, **Connection interrupted**).
- **Go** (macOS and Windows unchanged):
  - **Platform words** (`internal/backend/platform_words.go`): the swap brake's reason and the advice's unknown-memory sentence say "the computer" off macOS, by the rule in the spec's shared invariants. The pairs are in `ui-copy.json` (`platformWords`), where the shells read them for the Mac's static copy.
  - **Linux hog table** (`internal/backend/hogs.go`): the Mac's table matches `.app` bundles, so on Linux every app but the agents fell into "other". The Linux table has the same categories (containers and VMs, simulators and emulators, agents, browsers, IDEs) with executable-path patterns and Linux suggestions (no Docker Desktop, no `xcrun`); a root service such as `dockerd` shows only `argv[0]`, so those are matched bare too. An app a table names is listed under its systemd app unit's name, as an unknown one already was; an agent session stays one group.
  - **`status-linux.json`**: Go's status for a Linux host (`TestStatusContractGolden`), with the platform's words and the Linux hogs. The Linux tests and the System captures read it.
- **Shared copy** (`native/tests/fixtures/ui-copy.json`, keys `systemPage`, `queueControls`, `platformWords`): the System and controls words from the Mac. `internal/tooling/ui_copy_test.go` checks that each is a literal in the Mac's Swift source (its interpolation strip now handles nested parentheses); the Linux tests compare the Rust constants and what the widgets show with the file.
- **CI evidence**: the `linux-app` job also captures the System page (wide 1400x800, narrow 500x700) and the Queue page with its controls and meters (the same sizes), light and dark, from the Linux status, as `linux-system-*` and `linux-queue-controls-*` in the `linux-screenshots-N` artifacts. No screenshot is committed.

## Decisions to check

- **Drain is here, the pickers are not.** The Queue handoff names Drain with the parallel limit and the scheduling mode. The Parallel and Scheduling pickers (and the advice hint beside them) are the Scheduling settings group's and are not in this PR. Drain stays: it appears only on the Queue page, and the drain banner's **Stop draining** is of little use without a way to start one.
- **Results stay toasts.** The Mac shows an action's result sentence in the footer for five seconds; a toast is the libadwaita idiom for a transient result, and the toasts from the Queue PR stay. The footer shows the last change time and the busy line.
- **The Assist button on the Mac's System page is not here**: Assist is its own parity row.
- **Advice is read on request** (page opens, Refresh), not with each two-second poll, as the Mac's settings store does.
- **Names**: hog and app names are what Linux has (the systemd unit's name: `firefox`, `code`), not a bundle's display name (`Visual Studio Code`). That gap is in `monitor_linux.go` already and remains.

## Tests

- `linux/tests/gtk.rs` step 13 (`linux/tests/gtk/system.rs`, `system_page`): the page before any reading; the fixture's words, numbers, bar fractions, accessible names and group order; no host; an unavailable controller; no over-headroom; no hogs and an empty list; no scheduler; the Linux status (no Mac word anywhere on the page or the meters); the advice read once on opening, again on Refresh, with other-apps pressure and one kill, and a failed read. Step 14 (`queue_controls`): the notes and their button, the host meters and their name, a queue with no scheduler, the Drain menu and its action, refused Resume and Stop draining, the footer (time, busy line, before the first reading), paused (both variants) with Resume, draining with Stop draining (today, tomorrow, later, an unreadable end) and Remove drain, the legacy notice, a failed read (actions off, Mac headings) and its recovery. The narrow-width checks of `queue_review` now run with the controls on the page.
- `linux/tests/words.rs`: the System copy and the platform pairs equal the shared file; the number words; the over-headroom notice with the numbers the Swift test uses. `linux/tests/contract.rs`: `status-linux.json`.
- Go: `hogs_linux_table_test.go` (the table by whole path, bare daemons, app-unit names, no Mac word in the Linux suggestions, the platform rule, the Mac keeping its words), `TestStatusContractGolden`, `TestQueueCopyIsTheMacsWords`.

## Not done and not verified

- **Scheduling settings controls** (Parallel limit, scheduling mode, the advice hint beside them): the Scheduling group.
- **Real-desktop checks** (a real session with real apps over the memory floor, Orca reading the meters and rows, the hog list on a loaded machine) are NOT PERFORMED; they need a session (spec section 4.1). The screen-reader names are set and tested as properties, not read through AT-SPI.
- **No Mac pair for the System captures**: the Mac's System page has no committed capture; the Linux captures are CI artifacts only.
- **Text scale below 1**: as in the Queue PR, no deterministic way to set it in the test was found.
- Hog names on Linux are unit names, not display names (above).
