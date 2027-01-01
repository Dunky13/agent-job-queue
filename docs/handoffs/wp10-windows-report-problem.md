# WP10, Windows: Report a Problem and the crash prompt

The Mac's change is [crash-report-prompt.md](crash-report-prompt.md). Nothing is sent by the app.

## What changed

- **Report a Problem…** in the icon menu (themed and native) and on About and updates. It opens the prefilled issue form with the version, build, Windows, processor architecture and the computer's maker and model (`ProblemReport`).
- **Form:** the field id `macos` stays, so the Mac's link works; its label is now "Operating system version" (`.github/ISSUE_TEMPLATE/problem.yml`).
- **Crash prompt:** the first time the window is shown, never in a background start, the newest entry of `crash.log` that was not offered yet is offered once, in the Mac's words ("on your computer" for "on your Mac"). Report… copies the full report and opens the form.
- **Redaction** is an allowlist, applied when the app crashes: `CrashLog.Line` writes the version, build, exception types with result codes and method names from the exception object to `crash-report.jsonl`. The prompt reads only that file. Messages, paths, arguments and line numbers are never in it.
- **Link:** under 2,000 characters in every case. What is cut is on the clipboard, and the words say so only after a copy that succeeded.
- **Seen:** `%LOCALAPPDATA%\AgentQueue\app\crash-seen` names the last record. Newness is the order in the file. With no marker, only the last 7 days count. Only the last 1 MB is read.
- The prompt waits for the first setup answer, the setup page and other questions.
- The app now has its version linked in (`AgentQueueVersion`, from `VERSION` or the payload script's `-Version`).

## Proof

- WinUI can raise `ContentDialog.Opened` before the dialog is loaded: it did for the second dialog (copy failed), so the launch check's press found no button there. The app's dialog was right. Anything that looks for a template part waits for `Loaded` (`CrashReportDialog.WhenShown`).
- Cases whose end state is another case's page name it (`-CapturedBy`): they are still required to be drawn and unchanging.
- Core tests: `ProblemReportTests.cs`: a thrown, nested, async exception through the writer to the report, with planted user, computer, path, serial, token and job text.
- Launch check: `crash-report`, `crash-report-not-copied`, `crash-report-seen`, `crash-behind-setup`, `crash-behind-question`, `crash-background`, `report-problem`, `crash-prompt-*`, `updates-*`, and the menu's Report a Problem in the panel proof.

## Limits

- A crash that ends the process without a .NET exception (an access violation in native code) writes no record and is not offered. Nor is a crash from a build without this feature.
- When the seen marker cannot be written, the app does not ask.
- The browser, the clipboard, the model name and Narrator in the prompt need a try on a PC. About and updates is still a placeholder until #276, which will need the button moved to its page.
- The form's new label shows once it is on `main`.

## Not ported

Everything of the Mac's feature was ported.
