# Windows: findings from the third real PC run

Windows 11, 150% scale, dark theme, Dutch region. Spec: [cross-platform-desktop.md](../specs/cross-platform-desktop.md). Shells render, Go decides.

## 1. A half quit: the process outlived its lock

**Seen once, not reproduced in four tries.** Quit from the icon's menu by keyboard (Win+B, menu key, Down, Down, Enter), shortly after a `--setup` launch: the helpers stopped and the icon went, but `AgentQueue.exe` stayed alive with its window, and a later launch ran a second `AgentQueue.exe` beside it.

**Cause: not established.** The evidence fixes where it happened, not why. `QuitAsync` reached `Dispose()` (the icon went, so did the lock: `SingleInstance.Release()` was inside it) and then `Exit()`, and the process did not end. What the code allowed, each a way to end half way:

- `Exit()` was the only thing that ended the process. The main window's `AppWindow.Closing` handler vetoes every close (Close hides to the tray), and nothing closed the hidden panel and menu host windows. A veto of a close that `Application.Exit` relies on is the strongest candidate, and a race with the menu's own window closing would explain why it is rare. This is a hypothesis: no Windows machine was available to reproduce it.
- The lock was given up before the process ended (`Dispose` released it), so anything that kept the process alive after it also allowed a second app.
- With no helper session (a `--setup` launch asked first), `StopAsync` finishes synchronously, so `Dispose` and `Exit()` ran inside the menu's own `Closed` event, while the host window and the popup were closing.
- Every step could throw or wait for ever: `QuitAssistAsync`, `StopAsync` (`SendAsync`, and `await finished` have no bound), the flyouts.

**What changed (the end is certain whatever the cause was):**

- `QuitSteps` (Core): each step is bounded, its failure or timeout is written to `crash.log` as `(handled) Quit: ...`, and the next step runs. Steps: the flyouts, Ask agent (20 s), the helpers (their own grace plus 10 s), the icon, the flyout windows, the main window.
- The quit leaves the handler that asked (`await Task.Yield()`) before it closes anything, so a menu command no longer runs inside its host window's close.
- Every window the app owns is closed for good (the main window's veto stands aside once the app is quitting), then `Exit()`.
- **The lock is given up last**: `Dispose` only removes the icon. `Program.Main` releases the lock after `Application.Start` returns and then calls `Environment.Exit(0)`.
- Two last-resort watchdogs on a background thread (`QuitSteps.EndsProcess`): two minutes from the start of the quit (above every bound together, so the helpers were stopped, or their Job Object closes with the process) and ten seconds after `Exit()`. Either releases the lock and calls `Environment.Exit(0)`.
- A second Quit during the first is still one quit (`quitting` flag); the installer's `--quit` is answered as before.

**Test:** `QuitStepsTests` (a step that throws, that fails later and that never returns does not stop the steps after it; the last resort runs). The launch check has `menu-quit-plain|setup|dialog|twice` (`scripts/test-windows-app.ps1`): the hosted menu opened, Down until Quit holds the keyboard, Enter; the process must end with exit code 0, no `AgentQueue.exe` of that folder may remain, and the next launch must be the only one. `setup` has the setup page up, `dialog` the Ask agent dialog open, `twice` runs the installer's `--quit` while the first quit is under way.

**How sure:** the end is certain by construction (the watchdog does not depend on the UI thread or on a window). That the cause is removed is not known: not reproduced here, and the new checks have only been compiled on a Mac, not run.

## 2. The setup page for a missing program

- `agent-remote.exe` missing: Go said "has a file that cannot be verified" with the system's error. `installReportNoting` now says "Agent Queue is missing a file", "agent-remote.exe is missing from the install folder. Run the installer again to put it back.", with the same two recoveries (Download current release, Show affected file). Other failures keep the old words.
- `agent-heavy.exe` missing: Go cannot run, so the app words it itself (`SetupState.MissingFile`, the same title and sentence, the same recoveries, the file's path). It shows as a requirement with Quit and Check again; the supervisor still tries again at its own pace and starts the helpers once the file is back. The wording is only used when the file is really missing (`HelperSupervisor` gets `exists`, `File.Exists` in the app); an unreadable or unrunnable file keeps the old sentence. "Show affected file" opens the install folder when the program is not there (`RevealProgram`).
- Tests: `TestWindowsInstallPreflightReportsWhatIsWrong/a_missing_program` (Go, Windows only), `AMissingAgentHeavyNamesTheFileAndOffersTheRecoveriesGoOffersForOne` and the updated ending table (Core). The supervise script's `unsound` and `missing` scenarios assert the page's words and buttons.

## 3. `%TEMP%\is-*-uninstall.tmp` after an uninstall

**By design, and not ours.** Inno Setup's uninstaller copies itself to `%TEMP%\is-XXXXXXXXXX-uninstall.tmp\_unins.tmp` and runs that copy (the second phase), which cannot delete itself. It creates `_unins-done.tmp` (held open until the process ends) to tell `DeleteResidualTempUninstallDirs` that the folder may go. That procedure (Setup.MainFunc.pas in jrsoftware/issrc) runs at the start of the **next Setup or Uninstall** run of any Inno program and removes such folders older than five minutes. So the folder stays until then, and nothing in our `[Code]` holds it: `RunQuitRequest` closes its child's handles and the child has ended; `RemoveOurs` works inside `{app}`. Nothing to fix. `Uninstall` in `scripts/test-windows-installer.ps1` now fails if an uninstall leaves anything in such a folder besides Inno's two files, so a leak of ours would show.

## 4. Learning: "Unknown confidence" after a change

**Go, on every platform.** A correction or merge rotates the scheduling generation (`invalidateLearningAdmissions`). Until the controller's next pass, `resource-status.json` carries the old generation, so `SchedulingView` answers "unavailable" with no `host`. `learningController` took the machine from that host, found none, and the catalog graded every group on "this Mac's runs" with an empty machine: unknown. The shell re-reads the list straight after the change, in that window; a Refresh some seconds later reads "low". The Mac and Linux shells read the list the same way after a change (`learning.rs` re-reads after a correction), so they showed it too.

Fix: `learningController` falls back to the machine of the controller's last heartbeat (`lastControllerMachine`), fresh or not. The machine does not change with the pass. Test: `TestLearningListKeepsItsConfidenceUntilTheControllerHasCaughtUpWithACorrection` (fails without the fix: "unknown", then "low").

## 5. "Resource controller is unavailable; adaptive scheduling runs as fixed"

**Go's shared behaviour; not changed, as asked.** The sentence is `schedulingViewBoot`'s answer when `resource-status.json` is missing, older than ten seconds, or carries another generation or boot. The window in 4 is a true case: after any correction the generation is new until the controller's next pass, so the Learning page's controller line says it (it is the page's `ControllerText`, Go's words) even though `agent-heavy system --json` a moment later says the scheduler is available. The same happens on the Mac and Linux. The sentence is right about the heartbeat and poor about the cause: it could say "waiting for the controller's next pass" for a generation change. That wording is Go's and the owner's to decide.

## 6. The menu under the overflow flyout

**Not changed.** Windows draws the notification overflow flyout above our menu when the icon sits in it. A native menu is a system popup that stays above other topmost windows. Our `MenuFlyout` popup is owned by a one-pixel host window, and where the XAML popup HWND stands in the topmost order relative to the shell's overflow window cannot be read from the code. Every fix found needs either the overflow window's class name and rectangle (shell internals that differ between Windows 10 and 11) or re-raising the popup's HWND (`SetWindowPos`), which is a hack on a window this app does not own. A run on the PC with a window spy (the popup's and the overflow window's styles and z-order while the menu is open) would say which of the two applies.

## Left alone (the owner's list)

Search on Enter, "Failed (exit 130)" for a cancelled job, a click on "waiting" opening the Queue page, 256 MB of working set.

## Checked

On a Mac: the Core tests (`AgentQueue.Core.Tests`), the app's C# compiled with the repo's analyzers as errors with and without `TEST_HOOKS` (a throwaway project with stubs for the XAML-generated members), `GOOS=windows go vet ./internal/backend`, the Go learning tests. Not run here: the launch check, the supervise scenarios and the installer test; they run on the Windows jobs of the PR.
