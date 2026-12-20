# WP10: Windows feature port, Queue row group

PR: the Queue row group of WP10 ([cross-platform desktop](../specs/cross-platform-desktop.md), section 5). Decisions: [ADR 0013](../adr/0013-native-desktop-app-per-platform.md), [ADR 0014](../adr/0014-shell-policy-in-go.md). Starts from the WP8 scaffold ([handoff](wp8-windows-app-scaffold.md)).

## Result

- **Job detail** (`windows/AgentQueue/Pages/JobDetailView.cs`): the Mac's inspector as a column beside the whole Queue page. A click, Enter or Space on a row, UI Automation's Invoke, or "Show details" in its menu, opens it. It is the Mac's 380 px column beside the page, with the navigation pane shrunk to its icons while it is open; in a page narrower than 860 px it replaces the page and Done goes back. It shows the title, `Job #id · status word` in Go's tone, the facts and resources in the Mac's order (`JobDetailText.Rows`), the learning reference as a link to the learned workload, and the latest 64 KB of the job's output with Refresh and Open log. Done and Escape close it and return the keyboard to the job's row (found by id, so a row that moved lists or folded away still gets it, else Refresh). Refresh stays enabled while it reads, a read replaced by another job's never lands, and reopening a job reads its output again. Facts update in place while the job runs, and the output of another job is never replaced by a slower read of the first.
- **Row**: the selected job's row is outlined in the accent color (the border keeps its thickness, so nothing shifts) and says "Showing details"; the row is a tab stop and a list item that UI Automation can Invoke and that reports whether it is selected; a finished job with a log has Open log; below the Mac's 560 px the buttons keep their symbols and accessible names and move their labels to tooltips, the title keeps one line, and tags and the detail line wrap; buttons are named as the Mac's ("Run job 7 next", "Start job 7 now", "Cancel job 7", "Open the log of job 7") and the row is named from its position, name, status word where the line omits it, the line and the tags (the ticking elapsed time is left out so the name is stable); the context menu is the Mac's, in its order (Show details, Open learned workload, Open log, then Run next, Move to end, Start now…, Cancel job…).
- **Queue controls** (the empty-state text decides "paused" from Go's resume action, as the Mac's `isPaused` does): the parallel limit and scheduling mode menus, Drain with the durations Go offers ("Close intake for", or "Restart the drain for" while one runs), the note when the controller reports no scheduler, and the footer ("Last change 4:33 PM", "Updating queue…", the connection dot). Choices, labels, refusals and reasons are Go's; the help texts are the Mac's.
- **Drain notice**: shown whenever Go offers Stop draining, with the Mac's sentence ("Draining until 4:33 PM. …", "tomorrow", a date) from `Words.DrainBanner`, and Remove drain with the drain file's problem. Before this, only a drain file problem was shown. The shared-slot notice (`legacyOccupied`) is shown too.
- **Empty state**: the agent command with Copy.
- **Desktop requests** (`Desktop.cs`): `IDesktop.Open` (a log file that exists, in its default app) and `Copy` (the WinRT clipboard, flushed so it outlives the window), as the Mac's `QueueDesktopRequest`. The fixture backends record them and start nothing. Showing a file in Explorer joins them with the Phone access page, the only place the Mac reveals one.
- **Core (portable)**: `LogTail` (latest 64 KB, shared-read so a log the worker still holds can be read), `JobDetailText`, `JobLine` (the detail line and the row's accessible name), `Words.Cores`, `Words.Timestamp`, `Words.DrainBanner` and `Words.FinishedAt` ("Dec 20, 2026 at 3:04:05 PM": the culture's abbreviated date, "at", the time), with tests on `queue.json`, the recorded fixture and a UTF-8 cut. The sentences about a job's prediction and measurements are formatted from Go's numbers here as `QueueModels.swift` formats them on the Mac; moving them into the wire is a follow-up (ADR 0014).

## Differs from the Mac

- The Mac reveals files only from Phone access, so the job detail has no Show in File Explorer and `IDesktop` has no Reveal until that PR.
- Enter is not a window-wide default on Windows: it stays with the focused control, so Done is closed by its button or Escape.
- Not in this PR, by row group: the 7-day advice hint beside Parallel (Settings > Scheduling), the host meters (System), Open learned workload selecting the workload (Learning: the menu item and the link navigate to the Learning page).
- Pause of a running job stays unoffered (deferral proposed, pending owner approval).

## Evidence

- Core tests: `dotnet test windows/AgentQueue.Core.Tests` (`JobDetailTests`).
- Launch check on `windows-2025` (`windows-app`): the `detail` proof drives the real controls and asserts the rows, the learning link, the output, the Open log and Copy requests, Refresh, Done and focus return; the UI Automation read still checks the lists and rows.
- Captures, light and dark: `queue-*` (now with the controls and footer, paired with `mac-queue.png`), `job-detail-*` (paired with `mac-job-detail-light.png` and `mac-job-detail-dark.png`). Both sides use the same fixture and job 101, shift the recorded times to the capture day (`queue-tool shift-fixture` on the Mac, the same shift in the launch script on Windows) and pin the culture to en-US; the Windows clock is pinned 95 s after the job started and the Mac's capture shifts right before it runs. The Mac has no clock to pin, so a pair shows the same state on the day it was captured, not the same instant. The proof edits the status to add resources and a finished job and presses the controls the way an operator or UI Automation does.
- NOT PERFORMED: a Windows 11 or Windows 10 22H2 VM, Narrator by ear, a real Explorer selection and clipboard paste on a desktop.

## Remaining in the row group

Context menu pixels are not captured (a native menu closes on capture); the launch proof asserts its items.
