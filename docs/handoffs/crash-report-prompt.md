# Report a Problem and the post-crash prompt

Branch: `dunky13/crash-report-prompt` (uncommitted when handed over). Origin: [issue #154](https://github.com/Dunky13/agent-job-queue/issues/154), a crash the reporter could only describe through a gist of the `.ips`. Option B built on option A of the error-reporting proposal.

## Result

- Help menu with **Report a Problem…**, opening `issues/new?template=problem.yml` with title, app version and build, macOS, hardware model (`sysctl hw.model`).
- `.github/ISSUE_TEMPLATE/problem.yml`: the "Problem report" issue form. Field ids are `what_happened` (required), `app_version`, `macos`, `hardware`, `signature`, `summary` (`render: text`). GitHub documents the `id` as the canonical identifier for URL prefills. No `config.yml`: blank issues stay enabled.
- When the main window first opens (`WindowCoordinator.onFirstShow`, so a login-item launch stays quiet), `CrashReportPrompt` scans `~/Library/Logs/DiagnosticReports/AgentQueue-*.ips` newer than the `LastSeenCrashReportDate` default (a `Date`, never later than now; 7 days when absent) and offers the newest parseable one. The marker advances whatever the answer. The alert runs from a run loop block, not a main-actor task, so it cannot hold up helper startup or termination.
- Pure logic in `native/Reporting/`: `CrashReport` (parse, signature, summary, full report), `CrashRedaction`, `ProblemReport` (environment, URL capped at 8000 bytes), `CrashReportScanner` (injectable directory, defaults and clock). Only `CrashReportPrompt` uses AppKit.
- The clipboard text and the summary are built from an allowlist of decoded fields, never from the raw file: app and OS, model, exception and codes, termination, Objective-C reason, the exception backtrace, every thread's frames and names, and image name, version and uuid. It is capped at 60 KB, under GitHub's 65,536-character body limit. Redaction applies only to the free text (reason, thread and queue names). The signature is unredacted and identical for every user.
- A crash issue carries the crashed build and macOS from the report.
- The prompt is compiled out of test-hook builds, so fixture and snapshot runs never see a modal.
- MetricKit skipped: it delivers payloads a day later through a subscriber, needs its own persistence and dedupe, and the `.ips` already carries the same crash. Add it only if reports stop being found on disk.

## Evidence

- `native/tests/CrashReportTests.swift` reads `native/tests/fixtures/crash-report.ips`, hand-made from a real report of a test build in Apple's pretty-printed, slash-escaped format. Its identities are fake (user `jdoe`, host `jdoe-mbp.local`, serial `FAKESERIAL01`, zeroed UUIDs, `/Volumes/jdoe-home`) and are planted in dropped fields and in free text. The test asserts none reach the clipboard text or the link, and covers parsing, signature, redaction, the size cap, malformed, header-only and other-kind files, URL limits and the marker rules including fractional and future modification times.
- The release flavour of the library compiles.

## Remaining work and next steps

1. Merge, then open `https://github.com/Dunky13/agent-job-queue/issues/new?template=problem.yml&title=Test&what_happened=x` to confirm the form prefills; this can only be checked once the template is on `main`.
2. Run the alert once by hand on a Mac with a real `AgentQueue-*.ips`; automated tests do not cover the AppKit prompt.
3. Free-text redaction is pattern-based; review the first real reports for leaks. A report dated in the future is offered once; its name is kept until a newer crash moves the marker past it.
