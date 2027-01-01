# WP10, Windows: small parity gaps with the Mac app

A code inventory of the Mac app against the Windows app found these. The report-a-problem and crash-prompt gaps have their own change.

## What changed

- **Icon:** attention while the queue cannot be read (also after a good read) and while the scheduler has a pressure note. The tip is the Mac's label: state, counts, notes, "queue unavailable" (`PanelModel.Icon`, `PanelModel.Announcement`).
- **Badge:** running plus waiting on Queue. The item's name says both counts, so the selected item reads "Queue, 2 running, 1 waiting".
- **Window:** size and place while neither maximized nor minimized, and whether it was maximized, are kept in `%LOCALAPPDATA%\AgentQueue\app\window` when the window closes and on Quit. It comes back on the monitor it was most on, wholly inside its work area, or centred when no monitor has any of it (`WindowPlacement`). The title is "Page - Agent Queue"; the caption's "Agent Queue" is the `TitleBar`'s left header, because the control writes its own `Title` to the window.
- **Open question:** it is redrawn from the current job or queue in Go's words (title, body, buttons, status line). New words or a button that turns off put the keyboard on the keeping button and are said; a click counts only when the press before it began on the question as it is shown (`QuestionPress`), because WinUI raises `IsEnabledChanged` later and turning the button off and on drops nothing. A job that left or was replaced under the same number turns the button off. Queue page and quick panel share this (`ConfirmDialog.AskAsync`, `OpenQuestion`); the job detail asks nothing of its own.
- **Learning:** Ctrl+click picks a group or workload and says what is picked; a workload has the context menu. The two merge hints name Ctrl+click. A workload's name is no longer selectable, so the click and the menu reach the row.
- **Queue page:** status, controls and meters stay above the scrolling lists; with less than about two rows left for the lists they scroll with them. The panel's "N failed recently" closes an open question and a detail that covers the lists, puts the keyboard on the first finished row and scrolls to Finished.
- **Rows:** Queue and Learning share the chevron and the pointer-over look (fill and outline; the outline alone in a contrast theme).
- **Small:** a ring in Refresh while it reads, at a fixed width, the tip on an overrun, help on Resume and Stop draining, "Resuming…".

## Proof

- Core tests: `ParityTests.cs`, plus the overrun tip in `RowWordsTests.cs`.
- Panel proof: 77 checks. Learning proof: at least 129. Queue detail proof: the open question as a waiting job starts (and a press begun before it refused), ends, is replaced and leaves, and through a failed read; Resuming; hover by drawn colours; the short page.
- Launch check: title and badge in every case, `window-place-restored`, `-off-screen` and `-maximized`, `queue-small` (360 by 480), and the kept place after the panel proof.

## Not ported

- Dragging to merge or split in Learning.
- Animated row changes.
- Share certificate.
- Install Update in the panel is in #276.

## Limits

- No proof sends a real pointer or key press to the question: the queue detail proof notes the press through the same call the handlers make. A held mouse button, Space and Enter across a rewording need a try on a PC.
- Known, and the same on the Mac: a job that starts after the last good read and before the next one (about 2 s while the window or panel shows) can still be cancelled under the waiting wording.
- When a job ends while its row or button holds the keyboard of the main window behind another window, the page moves the keyboard and that brings the window forward (this also closes the quick panel). It predates this change; `ShowFinished` no longer leaves the keyboard where it can happen.
- Signing out of Windows with the window open does not save its place.
- Hover, High Contrast, Ctrl+click and right click with a real mouse, the ring, mixed-scale monitors and Narrator need a look on a PC.
