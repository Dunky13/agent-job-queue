# Issue #154: Learning crash, failed update and crash reporting

## Report

A user tried to update from about build 286 to the latest build. The in-app update failed, so they installed the build 461 DMG by hand. Opening Learning then crashed the app. The attached Apple report shows build 461 on macOS 27.2.1 (26B131): `EXC_CRASH (SIGABRT)` from an Objective-C exception thrown by `-[NSWindow(NSDisplayCycle) _postWindowNeedsUpdateConstraints]`. Above that, SwiftUI's `NSHostingView.SizeConstraints.update` sets a constraint constant, which makes `AppKitPlatformViewHost` invalidate layout again inside the window's update-constraints pass. The report carries no exception reason; this AppKit path throws when a window keeps asking for another update-constraints pass (inferred from AppKit's behaviour, not read from the report). The report has no app frames except `main`.

## Root cause of the crash

`LearningDetailView` (`native/Learning/LearningSection.swift`) sized its content with `.containerRelativeFrame(.horizontal)`. Its container is the ScrollView viewport inside the inspector column, so the content width followed the viewport. With legacy scroll bars ("Show scroll bars: Always", or automatic with a mouse attached), a content height near the viewport makes the vertical scroller appear. That narrows the viewport, which narrows the content and changes the column's SwiftUI size constraints. Text then rewraps, the scroller can disappear, and the cycle repeats until AppKit aborts. The backtrace shows the channel: `NSHostingView.SizeConstraints.update(from:)` sets a constraint constant during `updateConstraintsIfNeeded`, and the window's hosting controller uses `sizingOptions = [.minSize]` (`native/Shell/WindowCoordinator.swift`), so the content's size reaches the window's constraints. Which nested hosting view carried it (the window root or a split column) is not visible in the report. Learning selects its first group on open, so the inspector appears immediately. With overlay scroll bars (the trackpad default), the viewport width never changes, which is why it did not reproduce on a typical laptop.

### Reproduction (isolated)

The test-flavour app with the fixture backend (`--fixture`) never reaches an installed queue. The manual runs below also set `HOME` to a temporary directory; the CI step, like the existing BehaviorTests step, does not need to:

```sh
bash native/build-library.sh "$lib" "$(uname -m)" test
AGENT_QUEUE_TEST_LIBRARY="$lib" bash native/tests/build-test.sh "$out/AgentQueue" native/app/AgentQueueMain.swift
"$out/AgentQueue" --fixture native/tests/fixtures/queue.json --snapshot "$out/learning.png" \
  --snapshot-learning --snapshot-learning-open 0 --snapshot-size 1040x720 -AppleShowScrollBars Always
```

Results on macOS 27.2.1 (26B131), Apple Silicon:

| Build | Window height | Scroll bars | Result |
| --- | --- | --- | --- |
| main at f85043c | 560 to 960 in steps of 40 | Always | exit 133 every time (the test build's AppKit reports the exception through `+[NSApplication _crashOnException:]`, a SIGTRAP; the release app's rethrow ends in SIGABRT); the crash report shows the same `_postWindowNeedsUpdateConstraints` exception and nested `_NSConstraintBasedLayoutHostingView` chain as the user's report |
| main at f85043c | 1000 to 1400 | Always | exit 0 (inspector fits, no scroller) |
| main at f85043c | 720 | overlay (default) | exit 0 |
| fixed | 560 to 1000 | Always | exit 0 |

## Fix

The content now uses `.frame(minWidth: 0, maxWidth: .infinity, alignment: .leading)`. It takes the width the ScrollView offers, so trailing buttons stay inside the column for long unbreakable names, as before, but it no longer reads the viewport geometry, so a scroller change cannot feed back into the column's size. `containerRelativeFrame` had no other use in the app.

Siblings: `containerRelativeFrame` had no other use. Other width-dependent views (`ClickableRow`'s compact actions from `onGeometryChange` in every Learning list row, `FlowLayout` tags, `ViewThatFits` in the Queue meters) were exercised at runtime but not proven safe for every content: the fixed build passed the 560 to 1000 sweep with the list's rows visible, and these checks with legacy scroll bars at 560 and 720 points tall: every settings page, System, Learning with and without groups, Learning with the runs disclosure open on another group, and the Queue job inspector for three fixture jobs. All exit 0. A window-server capture of the fixed inspector with a 200-character unbreakable group name shows the name wrapping and the close button inside the column.

### Regression

`scripts/test-native.sh` now builds the fixture app and runs the reproduction above at 1040x720 with `-AppleShowScrollBars Always`. Run locally with `native/tests/fixtures/queue.json`, the pre-fix build exits 133 and the fixed build exits 0. Hosted CI has not run the step against the pre-fix code; the crash band (560 to 960 points) was measured on Apple Silicon only.

## The failed update

This is a known, documented limit, not a new regression. The nearest release to "about 286" is build 284. It predates Sparkle (the first Sparkle release is build 340). Its own updater lists releases through the GitHub API and picks the newest, then rejects any ZIP entry that is not a regular file or directory: "Update archive contains unsafe paths or entries". The 284 ZIP passes that rule; the 461 ZIP fails it on the five symbolic links inside the signed `Sparkle.framework`. Builds 150 to 316 carry the same rule. Installs at 340 or later update normally: builds 340, 443 and 461 share the bundle ID, feed URL, `SUPublicEDKey`, Sparkle 2.10.1, Team ID and designated requirement, and the live feed and ZIP signatures verify against the app's key.

Already installed old builds are not worth repairing in place. Build 284 downloads whatever ZIP the newest release's `agent-job-queue.json` names, and it requires a strict signature check, so the only route is a second, Sparkle-free bridge app (a signed framework cannot keep its signature without its symbolic links) named by every future release's manifest. The release tooling pins that asset to `Agent-Queue-<version>-universal.zip` (`internal/backend/metadata.go`) and the Pages site reads the same manifest, so this would mean building, notarizing and maintaining a second artifact for installs at build 316 or older. `docs/updates.md` already explains the one-time DMG install; `docs/install.md` now says it too.

Not verified: the user's exact build and error text, and a live Sparkle update between two builds. No installed app was launched, updated or changed.

## Error reporting as GitHub issues: proposal

Goal: a crash like this one reaches an issue with the app version, macOS build and a symbolicatable backtrace, without the user hunting for a `.ips` file and without a GitHub credential in the app.

| Option | How it works | Privacy | Credentials | Deduplication | User effort | Build effort |
| --- | --- | --- | --- | --- | --- | --- |
| A. Prefilled issue link | "Report a Problem…" opens `github.com/Dunky13/agent-job-queue/issues/new?template=crash.yml&title=…&body=…` with version, build, macOS, hardware model | The user sees and edits everything before it is posted | None | Manual | Sign in, read, submit | Small: a menu item and an issue form |
| B. Crash found on next launch, then A | MetricKit (`MXDiagnosticPayload`, `MXCrashDiagnostic`) or a scan of `~/Library/Logs/DiagnosticReports/AgentQueue-*.ips` newer than the last one seen; the app offers "Agent Queue quit unexpectedly. Report it?" and prefills A with a redacted summary and a crash signature | Redact home paths, user names, hostnames and the `Crash Reporter Key`; show the text before opening the browser | None | Put a stable signature (exception type plus top frames) in the title; the prefilled page can link an issue search for it first | One click, then submit | Medium: a detector, redaction, a small prompt, tests with sample reports |
| C. Automatic relay | The app posts a redacted report to a small service that files or comments on an issue with a GitHub App installation token | Needs explicit opt-in and a privacy notice; reports leave the Mac without review | Token lives only in the relay | Automatic by signature | None | Large: hosting, abuse limits, retention and an endpoint the app must trust |
| D. Hosted crash service (Sentry or self-hosted GlitchTip) bridged to GitHub | SDK in the app, service groups crashes and links issues | Third-party processing, needs opt-in | SDK DSN in the app | Strong | None | Medium, plus an ongoing service |

Recommendation: B, built on A. It gives one-click reports with the evidence this issue lacked, needs no token in the binary and no service to run, and the user stays in control of what is posted. Prefer the `.ips` scan, which holds the full Apple report including `lastExceptionBacktrace`, and use MetricKit (a call stack tree and, on macOS 14 and later, the Objective-C exception reason) where the file is unavailable. URLs must stay under about 8 KB, so the body carries the summary and signature, and the full redacted report is copied to the clipboard or saved for the user to attach. Add `.github/ISSUE_TEMPLATE/crash.yml` so reports arrive in a fixed shape. C or D only makes sense later if reports become frequent enough that manual submission loses data.

Nothing of this proposal is implemented. It needs an owner decision before work starts.

## Next steps

1. Merge the fix PR once `ci-required` passes, then publish the next build so the reporter can confirm Learning opens.
2. Reply on #154 (needs approval): the crash cause and fix, and the one-time DMG install for builds older than 340.
3. Decide on the error-reporting option; if B, open a tracking issue with the redaction list and the signature format above.
