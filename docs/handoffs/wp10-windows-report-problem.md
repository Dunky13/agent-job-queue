# WP10, Windows: Report a Problem and the crash prompt

The Mac's change is [crash-report-prompt.md](crash-report-prompt.md). Nothing is sent by the app.

## What changed

- **Report a Problem…** in the icon menu (themed and native) and on About and updates. It opens the prefilled issue form with the version, build, Windows, processor architecture and the computer's maker and model (`ProblemReport`).
- **Form:** the field id `macos` stays, so the Mac's link works; its label is now "Operating system version" (`.github/ISSUE_TEMPLATE/problem.yml`).
- **Crash prompt:** the first time the window is shown, never in a background start, the newest entry of `crash.log` that was not offered yet is offered once, in the Mac's words ("on your computer" for "on your Mac"). Report… copies the full report and opens the form.
- **Redaction** is an allowlist (`CrashLog`): the time, the crashed version and build, exception type names and method names in the app's and the platform's namespaces. Messages, paths, arguments and line numbers are never read into a report.
- **Seen:** `%LOCALAPPDATA%\AgentQueue\app\crash-seen` names the last entry of the log. Newness is the order in the file. With no marker, only the last 7 days count.
- The app now has its version linked in (`AgentQueueVersion`, from `VERSION` or the payload script's `-Version`), and `crash.log` names it in each crash.

## Proof

- Core tests: `ProblemReportTests.cs`, with planted user, computer, path, serial, token and job text.
- Launch check: `crash-report` (Report pressed; what is copied and opened holds none of the planted values), `crash-report-seen`, `crash-prompt-light` and `-dark`, `updates-light` and `-dark`, and the menu rows.

## Limits

- A crash that ends the process without a .NET exception (an access violation in native code) writes no log entry and is not offered.
- A message that itself holds a line shaped like a `System.` or `Microsoft.` stack frame would have that method name copied.
- The browser, the clipboard and the model name need a try on a PC. About and updates is still a placeholder until #276, which will need the button moved to its page.
- The form's new label shows once it is on `main`.

## Not ported

- Nothing of this feature.
