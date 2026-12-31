# WP10, Windows: Learning

WP10's Learning row for Windows ([spec](../specs/cross-platform-desktop.md) section 4), in two pull requests that both target `main`: **browse and detail** (this one) and **changes and settings** (the second, which contains this one until it merges). It replaces the placeholder with the Mac's Learning page (`native/Learning`): the learned workload groups, searched and filtered, and a group's estimate, runs, parameters, workloads, variants and recent runs. Go decides (ADR 0014): `agent-heavy profiles list|show --json` publishes the groups, the confidence word and its tone, the estimate, the limits and the refusals; the shell reads them strictly, words the numbers as the Mac does and lays the page out. Windows has no peak memory yet ([#184](https://github.com/Dunky13/agent-job-queue/issues/184)), so a prediction can stay unconfident: the page shows what Go says and invents nothing.

## What changed

- **Go's answers** (`AgentQueue.Core/Contract/Learning.cs`), read strictly against `native/tests/fixtures/learning-*.json`: every member is required (a nullable one must be present as null), an unknown member is refused at every depth, and so is a word outside Go's vocabulary (a tool, an operation, a confidence, a tone, a pin, a metric, an estimate source), a duplicate group, workload, variant, run or parameter, a page that is not a page and more than 500 project names. One model reads a group (a change's answer is that group after it, which the second pull request uses). Ask agent is unchanged: it still reads only the `revision` of a learning change's answer, as it does on main and on Linux, so an accepted change is never reported against a field it does not use.
- **The commands** (`QueueCommand.ProfilesList`, `ProfilesShow`, and `LearningBackend`): the argv the Mac builds, a page is never negative, a merge that shrinks the list below the page being read shows the last page that exists, and a group that answers for another group is not shown as the one asked for.
- **The session** (`AgentQueue.Core/Shell/LearningSession.cs`): what the page may do between Go's answers, tested without a window. A request is built from what was asked last, not what was answered last; one read of the list and one of a group run at a time and an answer that is not for the newest request is dropped; the list's error and a group's error are kept apart; "Nothing learned yet" is only an empty answer of Go's to nothing asked; a failed first read is read again when the page is shown again; after an answer, Previous and Next count from the page on screen (also after a failure) and by the page size Go answered.
- **The page** (`Pages/LearningPage.cs`, `LearningRowView.cs`, `LearningDetailView.cs`): the Mac's order and words. The list has a search (applies on Return), the **Significant** toggle and the **Project**, **Tool** and **Confidence** menus, 50 groups to a page with Previous and Next, each group a row with its name, Go's confidence word in Go's tone, its tags (a significant parameter is accented, and read as one) and "4 runs · 2 incomplete · peak 1 GiB · 1 CPU core · last run Sep 21, 2026". The group sits in a column beside the list (the job detail's idiom: `AqInspectorStyle`) and replaces the list in a window narrower than 860 px; it has its estimate and what it rests on, the minimums, the runs, each parameter's state and sentence, the workloads with their own search and paging once there are more than a page, and the variants and recent runs. Empty, no-match, loading and failed states are in the Mac's words; a failed read says why with Go's own sentence after the Mac's, once to a screen reader, and the list on screen stays.
- **Links**: a job's **Learning** field and the row's **Open learned workload** open the group on the Learning page (`MainWindow.ShowLearning`), with the keyboard on the group's Close.
- **Recorded answers** (`Status/RecordedLearning.cs`, `--learning-catalog`, `--learning-detail`, `--select-group`, `--prove-learning`): the launch check and the captures run the page over Go's own recorded catalog and group; nothing is asked of Go and nothing changes.

## Decisions and words for the owner

- **Windows-only words** (pinned by the words test, kept out of `ui-copy.json`): the list's name "Learned workload groups", "Loading learned workloads…", "Use Refresh to read the learned workloads again." (what a failed first read says besides the error), the group's name "Learned workload group". None of the Mac's words is changed; "Estimate on this Mac" and "this Mac" read "this computer". (Pending your review.)
- **The navigation pane is icons only while a group is open**, as it is for a job's detail, so the list and the group have the room the Mac's window gives them; it is put back when the group is closed. A wide window opens the first group beside the list, as the Mac selects the first group on load; a narrow one opens nothing until a group is chosen, and a group the page opened by itself is given back when the window turns narrow (one the person chose stays).
- **Focus**: choosing a row moves the keyboard to the group's Close; Escape and Close give it back to the row that opened the group. The page never takes the keyboard from something the person moved to inside the page or from another page.
- **Refresh reads the list only**, as the Mac's does; Reload Group (at the foot of the group, also while the group is unavailable) reads the group, which stays on screen while it is read again; it stays on while it reads, and a read that fails says why beside the group that stays, once, and that the group was not refreshed.
- **Focus**: a button that turns itself off (Previous or Next on the first or last page, in the list and among the workloads) hands the keyboard to the other one first, as the Queue's rows do (`FocusHandoff`); a row that goes (a search, a filter, a page) hands it to its nearest neighbour that is still there, decided before the list changes, else the first row; UI Automation's Select shows a group and never takes the keyboard (one peer, `RowPeer`, serves the Queue's and Learning's rows); when the window turns narrow while the list holds the keyboard, it goes to the group. F5 and Ctrl+R refresh the list while the group covers it.
- **A search a person asked for is said once**: the page label (or "No matching groups") after a search, a filter, a page or Refresh.
- **Shortened text has a tip with the whole text**: a group's name, a tag, a project name (the menus are capped in width).
- **Go's text is text**: names, sentences and paths are drawn as plain text everywhere (a name with `<b>` or `&` is shown as it is).
- **No icon font of our own**: the only glyphs are `Ui.Symbols`' (the chevrons, Close, Refresh); `E76B` (ChevronLeft) joins the checked list in `windows_symbols_test.go`.
- **Dates and numbers** follow the platform's culture (spec section 1): "Dec 20, 2026 at 3:04 PM" in the platform's order; counts and sizes use the culture's separators. A CPU minimum is spelled as Swift spells a double ("2.0 CPU cores"), never grouped.

## Known limits and differences from the Mac

- **Refresh with no group open** keeps none open; the Mac and Linux open the first group again. A person who closed the group has said they do not want one beside the list.
- **Drag and drop and Command-click** are the Mac's way into a merge, which arrives with the second pull request as buttons, a menu and keys (the owner decided not to port dragging).
- **A step of the list asked while the page before it is being read is not taken**; the buttons stay on so the keyboard is not lost.
- **The workload search pages by the search the list answers**, not by text typed and not yet submitted (the Mac pages with whatever the box holds).

## Tests

- `AgentQueue.Core.Tests/LearningContractTests.cs`: every recorded answer reads; a member added, dropped or null where Go never writes null, a word outside Go's vocabulary, a duplicate and a bad page are each refused; the argv of `profiles list` and `profiles show`; the backend's last-page and other-group rules.
- `LearningSessionTests.cs`: over a stand-in for Go that holds each read open until the test answers it, in the order the test chooses: request order, a dropped older answer, a page step during a read, steps counted from the page on screen after a failure, "Nothing learned yet", a failed first read read again, a refresh that reads the list only, a group opened while the list was read, narrowing, an earlier selection dropped, the group's error and the list's apart, workload search and paging and what refuses them. No test sleeps or waits on time.
- `LearningWordsTests.cs`: the shared `learning`, `learningPage`, `learningFindings` and `estimates` records, the numbers, culture and the Windows-only words.
- The page's proof (`LearningPage.Proof.cs`, 80 named checks over the real controls, UI Automation providers and the keyboard) and `scripts/test-windows-app.ps1`: `learning-*` cases with captures in light and dark: the first group beside the list, a group with parameters, narrow (the list alone, and the group as the page), nothing learned yet and the proof. Screenshots are CI artifacts (`Windows-app-N`), never committed.

## NOT PERFORMED

- A real Windows 11 or Windows 10 desktop: Narrator reading the page, a screen magnifier, a high-contrast theme, text scaling, the page on a real display and with a real `agent-heavy` over a real learning store. The launch check and proof run on a hosted runner over Go's recorded answers.
- A pixel comparison with the Mac: the Mac has no committed Learning capture, so the captures are unpaired.
- The page over a live controller whose learning has more than one page of groups.

## Next

1. Review the Windows-only words above.
2. The second pull request: merge, split, reset, corrections and pins.
