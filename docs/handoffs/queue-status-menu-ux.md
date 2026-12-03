# Queue status rows and menu focus

## Result

1. Finished jobs no longer show as Running or Queued under Recent.
2. The first click on the settings cog opens its menu. The menu stayed open in every run of the permanent test.
3. Paused commands and held leases show under Running, in the app and on the phone dashboard. Before, both listed them as recent. The app also gave them a check mark.
4. The app shows a check mark only for success. Expired, dropped, cancelled and corrupted leases get a cross. A cancelled command still shows `Failed (130)`, because the daemon reports only its exit code.
5. Escape leaves job details or declines a confirmation first. A second Escape closes the popover. In the full window, Escape also leaves both pages.
6. The menu bar counts update while the popover is open, when the new text has the same length. If the queue becomes idle and both counts had one digit, they show `0 · 0` until the popover closes. Other changes of length wait until it closes.
7. Clicking anywhere on a job's text opens its details. The header menus use the small control size to match their labels.
8. Cancelling a lease now says that no process is stopped. Closing the popover drops an open confirmation. The footer says "Last change" instead of "Updated". Recent no longer shows a count, because it was only a cap of 12. "0 running" is grey.

## Causes

- **Wrong status:** a job kept the same ID in all three sections of one `LazyVStack`. When it changed section, SwiftUI reused the old row with its old content. Row IDs now include the section.
- **Cog menu:** `NSApp.activate()` is only a request. If macOS declines it, or another app takes focus while the popover is open, the next click in the popover activates the app. That activation closes the menu the click just opened. The popover now holds such a click, waits until the app is active and the button is released, and then sends it again. It follows the "became active" and "resigned active" notifications, because `NSApp.isActive` can read true after macOS declined.

Forcing activation with `activate(ignoringOtherApps:)` was tried and dropped. It did not cover focus loss, and macOS did not always honour it.

PR 47 changed how the cog accepts its first click. That did not fix this, and the old test missed it because the test closed the menu after 0.08 seconds.

## Evidence

- Drawing test, part of the native suite: fails on the old row IDs and passes now.
- Cog test with real clicks, on a newly opened popover and after another app takes focus: 20 of 20 runs passed on the final code, with the button held for 0.15 seconds. An earlier version of this test, with instant clicks, failed 5 of 5 on the old focus code.
- The cog test is in `native/tests/run-menu-bar-ui-tests.sh`. CI does not run it, so run it by hand.

## Open points

- A menu still closes if another app takes focus while it is open. macOS does that for every menu.
- One earlier test run closed the menu after 0.3 seconds with no focus change. It did not happen again in the 45 runs after the test was corrected.
- If the app is inactive, a press and drag in the popover acts as a click.
- Not tested: the reporter's Mac, a real click on the status item (the test Mac hides it behind the notch), Intel, macOS 15 and VoiceOver.
- Left as is: "Queue" and "Keep job" do the same thing on the confirmation page, menu text is not in title case, and job output loads once.
