# Windows: findings from the third real PC run

Windows 11, 150% scale, dark theme, Dutch region. Spec: [cross-platform-desktop.md](../specs/cross-platform-desktop.md). Shells render, Go decides.

## 1. A half quit: the process outlived its lock

**Seen once on the PC.** Quit from the icon's menu by keyboard (Win+B, menu key, Down, Down, Enter): the helpers stopped and the icon went, but `AgentQueue.exe` stayed alive with its window, closing the window did nothing, and a later launch became a full second app.

**What the PC showed.** There was no `crash.log` (its folder was writable, and `Fault.Report` appends the log before it does anything else), so that run did not go through `Fault.Report`. The process answered (`Responding`), used no CPU, had no helpers and no icon. Before the quit: a `--setup` launch and its page, much use of Learning, then Win+B, Enter (which opens the quick panel), the menu key, Down, Down, Enter.

**Cause: reproduced on main's code in CI, and the mechanism narrowed down, not observed.** A scratch run of the new launch check against main's quit path (a branch of main with only the check and the hook that opens the panel and then the menu; not merged) gave:

| Variant | Main's quit |
|---|---|
| menu only (window behind, setup page up, Ask agent dialog open) | process ends |
| the quick panel opened, then the menu (the PC's order), Quit by keyboard | **still running 90 seconds after Quit, its window answering** |

The only window that differs between the two is the quick panel's. It is created when the panel first opens, stays hidden for good, and vetoes every close (`AppWindow.Closing`, `closing.Cancel = true`); main's `QuitAsync` never closed it and relied on `Exit()`. The main window has the same veto and the menu-only runs end, so the panel's hidden window is what keeps the app alive; that its veto is the mechanism (and not, say, that a live hidden window with a view does) is not shown by this run, and neither is what `Exit()` does with a window that refuses. Because `Dispose()` (the icon, and on main the lock) ran before `Exit()`, the PC's picture follows: icon and lock gone, process alive, a second launch becomes a second app.

**A possible cause that this run excludes, not in general:** `Fault.Report` on main also called `Dispose()` (lock released) before its message box. A launch during that box became a second app. That is the same picture, and is fixed below, but the PC has no `crash.log`, so it was not what happened there.

**What changed:**

- **The panel's window is closed for good on quit** (`QuickPanel.CloseWindow`, and its close veto stands aside once the app is quitting), as is the menu's host window and the main window (`CloseForQuit`).
- **The lock goes with the process**: nothing releases it early, and `Fault.Report` now tells later launches the app is quitting (they say so, or start properly once the process has ended) and shows its box; if a quit is already under way it only logs, so no box holds the quit.
- **The helpers are asked to stop first**, off the UI thread, at the start of the quit; the watchdog waits for their own grace before it ends anything, so by force only after that.
- **`QuitSteps`** (Core): an asynchronous step that fails or does not finish within its bound is noted in `crash.log` (`Quit: ...`) and the quit goes on; a synchronous step (closing a window) is noted if it fails. Nothing bounds a synchronous step that blocks: the watchdog does.
- **Two watchdogs** on a background thread, armed when the quit starts (two minutes, after the helpers' grace) and again after the steps (ten seconds after `Exit()`): they end the process with `TerminateProcess` (`Environment.Exit` can wait for a stuck thread) and write `Quit: ...` to `crash.log`. `Program.Main` ends with `Environment.Exit(0)` as before; if that hangs, the watchdog ends it.
- The quit leaves the handler that asked (`await Task.Yield()`) before it closes anything; a second Quit during the first is still one quit.

**Tests.** `QuitStepsTests` (Core). The launch check (`menu-quit-plain|setup|dialog|panelmenu|panel`): Quit by keyboard from the hosted menu with nothing else open, the setup page up, the Ask agent dialog open, and after the quick panel (the PC's order); and the installer's `--quit` with the panel open. Each needs the process to end by itself with exit code 0, no `Quit:` line in `crash.log` (a run that only the watchdog ended fails), no `AgentQueue.exe` of that folder left, and the next launch to be the only one. The supervisor acceptance has `menu-quit` over the real helpers: `--setup`, the panel, the menu, Quit by keyboard with supervise suspended (the stop lasts its whole grace) while the installer's `--quit` arrives as a second quit; the helpers must be gone and the next launch the only app.

**How sure.** The reproduction is of the launch check's panel-then-menu order on main's code (it fails there) and the check passes with this change (see the PR's checks). That the PC's run had the same cause follows from the order it was made in, and was not observed.

## 2. The setup page for a missing program

- `agent-remote.exe` missing: Go said "has a file that cannot be verified" with the system's error. `installReportNoting` now says "Agent Queue is missing a file", "agent-remote.exe is missing from the install folder. Run the installer again to put it back.", with the same two recoveries (Download current release, Show affected file). Other failures keep the old words.
- `agent-heavy.exe` missing: Go cannot run, so the app words it itself (`SetupState.MissingFile`, the same title and sentence, the same recoveries, the file's path). It shows as a requirement with Quit and Check again; the supervisor still tries again at its own pace and starts the helpers once the file is back. The wording is only used when the file is really missing (`HelperSupervisor` gets `exists`, `File.Exists` in the app); an unreadable or unrunnable file keeps the old sentence. "Show affected file" opens the install folder when the program is not there (`RevealProgram`).
- Tests: `TestWindowsInstallPreflightReportsWhatIsWrong/a_missing_program` (Go, Windows only), `AMissingAgentHeavyNamesTheFileAndOffersTheRecoveriesGoOffersForOne` and the updated ending table (Core). The supervise script's `unsound` and `missing` scenarios assert the page's words and buttons.

## 3. `%TEMP%\is-*-uninstall.tmp` after an uninstall

**By design, and not ours.** Inno Setup's uninstaller copies itself to `%TEMP%\is-XXXXXXXXXX-uninstall.tmp\_unins.tmp` and runs that copy (the second phase), which cannot delete itself. It creates `_unins-done.tmp` (held open until the process ends) to tell `DeleteResidualTempUninstallDirs` that the folder may go. In the current Inno Setup source (jrsoftware/issrc, `Setup.Uninstall.pas` and `Setup.MainFunc.pas`) only the **uninstaller** calls that procedure, at its start: the next uninstall of any program made with a recent Inno Setup removes such folders older than five minutes. Setup's own start does not (the call there is commented out, "not really necessary"). The version on the CI runner was not checked. Nothing in our `[Code]` adds to the folder: `RunQuitRequest` closes its child's handles and the child has ended, and `RemoveOurs` works inside `{app}`. Nothing to fix. `Uninstall` in `scripts/test-windows-installer.ps1` fails if an uninstall leaves anything in such a folder besides Inno's two files; it cannot see a handle held open.

## 4. Learning: "Unknown confidence" after a change

**Go, on every platform.** A correction or merge rotates the scheduling generation (`invalidateLearningAdmissions`). Until the controller's next pass, `resource-status.json` carries the old generation, so `SchedulingView` answers "unavailable" with no `host`. `learningController` took the machine from that host, found none, and the catalog graded every group on "this Mac's runs" with an empty machine: unknown. The shell re-reads the list straight after the change, in that window; a Refresh some seconds later reads "low". The Mac and Linux shells read the list the same way after a change (`learning.rs` re-reads after a correction), so they showed it too.

Fix: `learningController` falls back to the machine of the controller's last heartbeat (`lastControllerMachine`), fresh or not. The machine does not change with the pass. Test: `TestLearningListKeepsItsConfidenceUntilTheControllerHasCaughtUpWithACorrection` (fails without the fix: "unknown", then "low").

## 5. "Resource controller is unavailable; adaptive scheduling runs as fixed"

**Go's shared behaviour; not changed, and nothing filed, as asked.**

- **Where Go decides it.** `schedulingViewBoot` (`internal/backend/scheduler.go`) answers it, with `host` empty, whenever `resource-status.json` is missing, its heartbeat is older than ten seconds, or its generation or boot differs from the settings'. `learningController` (`internal/backend/learning.go`) puts that reason into `controllerStatus`, `internal/policy` words it as `controllerText`, and every shell shows `controllerText` on the Learning page.
- **When it is true.** Every correction or merge rotates the scheduling generation (`invalidateLearningAdmissions`), so until the controller's next pass, a few seconds, the heartbeat carries the old generation and the sentence is true. It is poor about the cause: the controller is there and only behind.
- **Why it stays until Refresh.** No shell re-reads on its own: the Windows page (`LearningSession`) reads at events (open, refresh, after a change), and neither the Mac (`AgentLearning.swift`) nor Linux (`learning_page.rs`) has a timer in its Learning code. The sentence read right after a change therefore stays long after the controller has caught up.
- **Proposal, for the owner to decide.** In Go: when the heartbeat is fresh in time and boot but has another generation, say "Waiting for the controller's next pass" (keep "unavailable" for a missing or stale heartbeat), and add a boolean to the catalog and detail (for example `controllerPending`) that is true for the wait. In the three apps: while it is true, read the list or the open group again every few seconds (the page's existing refresh, not a new query) until it turns false, and stop when the page is left. The words and the flag are Go's; each app only repeats the read.

## 6. The menu under the overflow flyout

**Not changed.** Windows draws the notification overflow flyout above our menu when the icon sits in it. A native menu is a system popup that stays above other topmost windows. Our `MenuFlyout` popup is owned by a one-pixel host window, and where the XAML popup HWND stands in the topmost order relative to the shell's overflow window cannot be read from the code. Every fix found needs either the overflow window's class name and rectangle (shell internals that differ between Windows 10 and 11) or re-raising the popup's HWND (`SetWindowPos`), which is a hack on a window this app does not own. A run on the PC with a window spy (the popup's and the overflow window's styles and z-order while the menu is open) would say which of the two applies.

## Left alone (the owner's list)

Search on Enter, "Failed (exit 130)" for a cancelled job, a click on "waiting" opening the Queue page, 256 MB of working set.

## Checked

On a Mac: the Core tests (`AgentQueue.Core.Tests`; only the two `PhoneTests` that fail on macOS on main fail), the app's C# compiled with the repo's analyzers as errors with and without `TEST_HOOKS` (a throwaway project with stubs for the XAML-generated members), `GOOS=windows go vet ./internal/backend`, and the new Go learning test (it fails without the fix). The launch check, the supervise scenarios and the installer test run on the Windows jobs of the PR; the launch check's panel-then-menu quit failed on main's code in a scratch run, as described above.
