# WP10, Linux: Learning

WP10's Learning row for Linux ([spec](../specs/cross-platform-desktop.md) section 4), in two stacked pull requests: **browse and detail** (this one) and **changes and settings** (the second). It replaces the placeholder with the Mac's Learning page (`native/Learning`): the learned workload groups, searched and filtered, and a group's estimate, runs, parameters, workloads, variants and recent runs. Go decides (ADR 0014): `agent-heavy profiles list|show --json` publishes the groups, the confidence word and its tone, the estimate, the limits and the refusals; the shell reads them strictly, spells the numbers and lays the page out.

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

## Decisions and words for the owner

- **Linux-only words**: none of the page's visible words are new. The words below are accessible names and tooltips the Mac does not have: the list's name "Learned workload groups", the Close button's "Close" (the Mac's `RowAction` title), and the spinner's "Loading learned workloads…". A row's accessible name is its name, confidence word, tags, significant parameters and line joined with ", ". (Pending your review.)
- **The first group opens beside the list on a wide window**, as the Mac selects the first group on load. On a narrow window nothing opens until a group is chosen, because it would cover the list. A group a job's link opened stays open when the list read that began with the page ends.
- **Escape closes the group** and gives focus back to its row (the window's Escape goes to the Learning page first on that page); Close and a click on the dimmed list (libadwaita hides the pane itself) do the same. While a group covers the list on libadwaita 1.5 and 1.6 the list takes no focus, through code shared with the Queue's job detail (`linux/src/overlay.rs`).
- **A group the page opened by itself gives the list back when the window turns narrow**; one the person chose stays.
- **Requests are built from what was last asked.** The controls stay usable while a read is on its way (so keyboard focus is never taken away); a search, a filter, a page step and a refresh asked in between all keep what the person chose before them, one read of the list and one of a group run at a time, and an answer that is not for the newest request is dropped. The list's error and a group's error are kept apart, and "Nothing learned yet" is said only when Go said so. A search or page step among a group's workloads asked while another read runs is not sent, as on the Mac.
- **Refresh reads the list only**, as the Mac's does; Reload Group (at the foot of the pane, also while the group is unavailable) reads the group, which stays on screen while it is read again.
- **Chips are not tab stops**; each group row is one stop, activated by Return or a click. Chips and the project menu are shortened (the whole text is the tooltip) so an 80-character project does not widen a narrow window.
- **Go's words are text.** A status page, a banner and the Queue's and System's group descriptions and row subtitles no longer parse Go's text as markup (a `<` or `&` in a path used to blank them).
- **Parameter and estimate sentences are the Mac's wording**, computed in the shell from Go's numbers because Go does not word them (the Mac does the same). They are pinned by shared cases, including that a ratio is written to one decimal with ties to even, as the Mac's number style does.

## Known limits and differences from the Mac

- **No drag and drop and no Command-click**: they are the Mac's way into a merge, which arrives with the second pull request as buttons, a menu and keys. The owner decided not to port dragging for now.
- **A step of the list asked while the page before it is being read is not taken** (the Mac disables the pager then); the buttons stay on so focus is not lost.
- **A date is "<abbreviated date> at <short time>"** in the platform's order (spec section 1); the Mac's locale-formatted counts use the English thousands separator here.
- **An estimate for a group Go knows nothing of yet** reads "from 0 successful runs on this computer in the last 30 days", as the Mac says it for the same answer.
- **The Mac's "unknown" estimate case without a sample count** is covered by the shared case; Go always sends a count for a group, so the page always says it.

## Tests

- `linux/tests/learning.rs` (no display): every recorded catalog and group parses; a field added or dropped, a missing nullable field, a wrong type, a negative or empty page, an unknown kind and a duplicate are each refused; the argv and the 25 second limit of each read; the Mac's labels, the `learningPage` words, the `estimates` and `learningFindings` cases; counts, floors and lines as the Mac spells them.
- `linux/tests/gtk.rs` step 24 (`linux/tests/gtk/learning.rs`): the recorded page (rows, names, words, no "Mac"), the page through a controller stand-in that logs each request (first read, no read when the page is shown again, paging, a page past the end, search and each filter, no match, Go's refusal and the menu snapping back, focus kept through a refresh, a group and its workloads, a group that changed, a page not asked for, a search Go would refuse, an unreadable group), the narrow overlay (Escape, Close, focus, fit) and the links from a job. Every wait is a condition with a bound that fails loudly.
- Go: `TestQueueCopyIsTheMacsWords` covers `learningPage`. Mac: `LearningTests` covers `learningFindings` (not run on this machine; see below).

## NOT PERFORMED

- A real GNOME or KDE desktop: Orca reading the page, a screen magnifier, a high-contrast theme, the page in a real window manager, and libadwaita 1.5 itself (the GTK suite ran on libadwaita 1.5.0 (Ubuntu 24.04) and 1.7.6 (Debian 13)).
- The Mac's `LearningTests` with the new `learningFindings` cases: they were written against the Swift functions and not run here.
- A pixel comparison with the Mac: the Mac has no committed Learning capture, so the captures are unpaired.

## Next

1. Review the Linux-only names above.
2. The second pull request: merge, split, reset, corrections, pins, and Ask agent's strict reading of a learning change.
