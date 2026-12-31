# WP10, Linux: Learning

WP10's Learning row for Linux ([spec](../specs/cross-platform-desktop.md) section 4), in two stacked pull requests: **browse and detail** (the first) and **changes and settings** (the second). It replaces the placeholder with the Mac's Learning page (`native/Learning`): the learned workload groups, searched and filtered, a group's estimate, runs, parameters, workloads, variants and recent runs, and the changes the Mac offers: merge, split, reset, corrections and pins. Go decides (ADR 0014): `agent-heavy profiles list|show --json` publishes the groups, the confidence word and its tone, the estimate, the limits and the refusals; the shell reads them strictly, spells the numbers and lays the page out.

## What changed

- **Go's answers** (`linux/src/learning.rs`), read strictly against `native/tests/fixtures/learning-*.json`: every field is required (a nullable one must be present as null), an unknown field is refused, and so is a word outside Go's vocabulary (a tool, an operation, a confidence, a tone, a pin, a metric, an estimate source), a duplicate group, workload, variant, run or parameter, and more than 500 project names.
- **The page** (`linux/src/learning_page.rs`): the Mac's order and words.
  - The list: a search field (applies on Return, as the Mac's does), the **Significant** toggle and the **Project**, **Tool** and **Confidence** menus (`GtkDropDown`), 50 groups to a page with Previous and Next, each group a row with its name, Go's confidence word in Go's tone, its tags (a significant parameter is bold as well as accented), and "4 runs · 2 incomplete · peak 1 GiB · 1 CPU core · last run Sep 21, 2026".
  - The group, in an `AdwOverlaySplitView` at the end of the page, as the job detail is on Queue (beside the list from 1100 sp, over it below): its name, confidence, counts and tags, Go's controller sentence, **Estimate on this computer** and what it rests on, **Runs**, **Parameters** (each state and sentence), **Workloads** (with their own search and paging once there are more than a page) and the **Variants** and **Recent runs** disclosures.
  - Empty, filtered-empty, loading and failed states in the Mac's words; a failed read shows Go's own sentence after the Mac's, and the last good list stays on screen.
- **Links**: a job's **Learning** field and the row's **Open learned workload** open the group on the Learning page (`Shell::open_learning`); the stub that only showed the page is gone.
- **Client** (`linux/src/client.rs`): `Command::profiles_read`; the argv of `profiles list` and `profiles show` are built beside the answers they read.
- **Shared copy** (`native/tests/fixtures/ui-copy.json`): `learningPage` (the Mac's literals the shared `learning` list lacks, checked against the Swift source by `TestQueueCopyIsTheMacsWords`) and `learningFindings` (a parameter as Go publishes it, with the word and sentence the Mac shows, checked by the Mac's `LearningTests` and by the Linux tests).
- **Captures** (`scripts/linux-app-checks.sh`): `linux-learning-wide`, `-narrow`, `-detail-narrow`, `-parameters-wide` and `-empty-wide`, light and dark, and the placeholder as the "before". They use recorded answers (`--learning-catalog`, `--learning-detail`, `--select-group`): nothing is asked of Go and nothing changes.

## What the second pull request changed

- **Changes** (`linux/src/learning_change.rs`, `linux/src/learning_page/changes.rs`): each goes through the operation Go already has (`profiles combine|split|reset|edit|significance`), with the revision of the answer it was made on, and Go's answer, the group after the change, is read as strictly as a read.
  - **Merge**: an add button on each group and workload (`GtkToggleButton`, named "Add to merge selection" or "Remove from merge selection"), the row's menu (secondary click, long press, Menu or Shift+F10: Show Group, Add to or Remove from Merge Selection, Merge Selection into This Group…), and a bar above the list ("To merge: 2 groups and 1 workload", Clear, Merge…). Merge asks first (`AdwAlertDialog`): which group to keep, what moves and what stays, with the selection as it was reviewed; a selection that changed under the question, or corrections not saved yet, are refused in Go's sentences.
  - **Split** (a workload's button and menu) and **Reset Measurements…** ask first with the Mac's words; reset is in the destructive style and never the default response.
  - **Corrections**: Name, Minimum RAM (GiB or MiB) and Minimum CPU as `AdwEntryRow`s and **Save Corrections**. An untouched minimum goes back exactly as stored, a blank one is an explicit null (automatic), and what Go would refuse (name, number, range) is refused with Go's own sentence before anything is sent.
  - **Parameters**: Pin, Ignore, Unpin and Stop Ignoring, each named for its parameter.
  - **After a change**: the selection is spent, the group Go answered with shows (a split opens the new group with "Back to <group>"), what Go said shows as a notice, and the list is read again.
  - **A change made elsewhere**: Go refuses it (the revision is old). The page shows "Could not confirm the correction. <Go's sentence> Reload to check whether it was applied before retrying. Your edits are preserved.", sends nothing again, and keeps the person's fields. Nothing is overwritten.
- **Focus** stays with the control it was on through a redraw (an add button, a split button, a parameter's first button, Save). A refusal or a result shows beside the list, or in the group when a narrow window covers the list, and is announced once.
- **Ask agent** (`linux/src/assist.rs`): the `shortcut:` that read only the revision of a learning change's answer is gone; the answer is read as Learning reads it (the group after the change), and an answer that is not that says the change may have been applied and to check before retrying (a Linux-only sentence).
- **Shared copy**: `learningPage` gains the confirmations, the corrections' words and the failure sentences (checked against the Mac's source).

## Decisions and words for the owner

- **Linux-only words (pending your review)**: "Add groups to the selection to merge them." under the list (the Mac says "Command-click or drag groups to merge them."); "Add the group to keep to the selection first: use its add button." (the Mac's names Command-click); "Applying the change…" (the spinner's accessible name); "Could not confirm the change. Reload Learning to check whether it was applied before retrying." (Ask agent, for an answer that is not understood); "A recorded status cannot change what is learned." (a capture or a test that has recorded answers); the list's accessible name "Learned workload groups", "Loading learned workloads…" for its spinner, and a row's accessible name (its name, confidence word, tags, significant parameters and line joined with ", ").
- **The default response of the merge question is Cancel**, where the Mac's Merge is its default button: a sharing change that a stray Return could confirm is the one the spec says to ask about, and Return on the question's Merge button still confirms.
- **Dragging is not ported.** The Mac drags a group or workload onto a group to merge or out of a group to split; Linux has the add buttons, the menu and the keyboard, which reach everything dragging does. A pointer drag could be added with `GtkDragSource` if the owner wants it.
- **The first group opens beside the list on a wide window**, as the Mac selects the first group on load. On a narrow window nothing opens until a group is chosen, because it would cover the list. A group a job's link opened stays open when the list read that began with the page ends.
- **Escape closes the group** and gives focus back to its row (the window's Escape goes to the Learning page first on that page); Close does the same.
- **Chips are not tab stops**; each group row is one stop, activated by Return or a click.
- **Parameter and estimate sentences are the Mac's wording**, computed in the shell from Go's numbers because Go does not word them (the Mac does the same). They are pinned by shared cases, including that a ratio is written to one decimal with ties to even, as the Mac's number style does.

## Known limits and differences from the Mac

- **A decimal comma is a point in the corrections' number fields** (the Mac follows the locale's separator); a field with one comma and no point is read as a decimal.
- **A date is "<abbreviated date> at <short time>"** in the platform's order (spec section 1); the Mac's locale-formatted counts use the English thousands separator here.
- **An estimate for a group Go knows nothing of yet** reads "from 0 successful runs on this computer in the last 30 days", as the Mac says it for the same answer.
- **The Mac's "unknown" estimate case without a sample count** is covered by the shared case; Go always sends a count for a group, so the page always says it.

## Tests

- `linux/tests/learning.rs` (no display): every recorded catalog and group parses; a field added or dropped, a missing nullable field, a wrong type, a negative or empty page, an unknown kind and a duplicate are each refused; the argv and the 25 second limit of each read; the Mac's labels, the `learningPage` words, the `estimates` and `learningFindings` cases; counts, floors and lines as the Mac spells them.
- `linux/tests/learning.rs` also covers the changes: the selection (bounded, one reading, workloads that move with their group), the merge payload and each refusal, split, pin and reset payloads with their revision, and the corrections (exact JSON, explicit nulls, untouched minimums kept, each refusal in Go's sentence, what counts as unsaved).
- `linux/tests/gtk.rs` step 24 (`linux/tests/gtk/learning.rs`): the recorded page (rows, names, words, no "Mac"), the page through a controller stand-in that logs each request (first read, no read when the page is shown again, paging, a page past the end, search and each filter, no match, Go's refusal and the menu snapping back, focus kept through a refresh, a group and its workloads, a group that changed, a page not asked for, a search Go would refuse, an unreadable group), the narrow overlay (Escape, Close, focus, fit) and the links from a job. The changes run through a stand-in controller that applies a change only at the revision it holds, as Go does: a merge (declined, then accepted with the kept group's answer), the menu, a question whose selection changed, unsaved edits holding a merge back, corrections (refused, then saved with a null), a change made elsewhere (refused, shown, not retried, edits kept, Go's data untouched), reset (destructive, never the default), split with "Back to", and pins with focus kept. Every wait is a condition with a bound that fails loudly.
- `linux/tests/assist.rs` and step 23: Ask agent's stand-ins answer a learning change with a group, and a revision-only answer is refused.
- Go: `TestQueueCopyIsTheMacsWords` covers `learningPage`. Mac: `LearningTests` covers `learningFindings` (not run on this machine; see below).

## NOT PERFORMED

- A visual capture of the merge bar and of the three questions: the captures show the list and the group with its corrections and pin buttons, and the questions and the bar are exercised by the GTK step only.
- A real GNOME or KDE desktop: Orca reading the page, a screen magnifier, a high-contrast theme, the page in a real window manager, and libadwaita 1.5 itself (the checks ran on 1.7, built against the 1.5 API).
- The Mac's `LearningTests` with the new `learningFindings` cases: they were written against the Swift functions and not run here.
- A pixel comparison with the Mac: the Mac has no committed Learning capture, so the captures are unpaired.

## Next

1. Review the Linux-only words above, and the default response of the merge question.
2. Run the app on GNOME and KDE with real learning (`agent-queue --page Learning`): a screen reader on the list and the group, the keyboard-only way through a merge (the add buttons, Merge…, the question), and a change made in `agent-heavy profiles ...` while the page is open.
