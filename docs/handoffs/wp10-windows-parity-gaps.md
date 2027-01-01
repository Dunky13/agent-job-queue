# WP10, Windows: small parity gaps with the Mac app

A code inventory of the Mac app against the Windows app found these. The report-a-problem and crash-prompt gaps have their own change.

## What changed

- **Icon:** attention while the queue cannot be read (also after a good read) and while the scheduler has a pressure note. The tip is the Mac's label: state, counts, notes, "queue unavailable" (`PanelModel.Icon`, `PanelModel.Announcement`).
- **Badge:** running plus waiting on Queue. The item's name says both counts, so the selected item reads "Queue, 2 running, 1 waiting".
- **Window:** size and place are kept in `%LOCALAPPDATA%\AgentQueue\app\window` when the window closes and on Quit, and put back only where a monitor's work area holds its top strip (`WindowPlacement`). The title is "Page - Agent Queue".
- **Open question:** Cancel and Start turn their button off, with Go's reason, when the job changes under them (`OpenQuestion`, `ConfirmDialog.Follow`).
- **Learning:** Ctrl+click picks a group or workload and says what is picked; a workload has the context menu. The two merge hints name Ctrl+click.
- **Queue page:** status, controls and meters stay above the scrolling lists (they scroll themselves only when they would take over 60% of the height). The panel's "N failed recently" scrolls to Finished.
- **Rows:** chevron and pointer-over fill.
- **Small:** a ring in Refresh while it reads, the tip on an overrun, help on Resume and Stop draining, "Resuming…".

## Proof

- Core tests: `ParityTests.cs`, plus the overrun tip in `RowWordsTests.cs`.
- Panel proof: 76 checks (icon, Finished). Learning proof: at least 127. Queue detail proof: open question, Resuming, chevron and hover, controls in sight.
- Launch check: title and badge in every case, `window-place-restored`, `window-place-off-screen`, and the kept place after the panel proof.

## Not ported

- Dragging to merge or split in Learning.
- Animated row changes.
- Share certificate.
- Install Update in the panel is in #276.

## Limits

- A maximized or minimized window keeps the place it had before; maximized is not restored.
- Signing out of Windows with the window open does not save its place.
- Hover, the chevron, the badge and the ring need a look on a PC; the proofs set the pointer state directly.
