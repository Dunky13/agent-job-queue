# Queue status rows and menu focus

## Result

1. Finished jobs no longer show as Running or Queued under Recent.
2. The first click on the settings cog opens its menu, and the menu stays open.
3. Paused commands and held leases show under Running, in the app and on the phone dashboard. Before, both listed them as recent. The app also gave them a check mark.
4. The app shows a check mark only for success. Cancelled, expired and dropped jobs get a cross.
5. Escape leaves job details or declines a confirmation first. A second Escape closes the popover.
6. The menu bar counts update while the popover is open, when the new text has the same length.
7. Clicking anywhere on a job's text opens its details. The header menus use the small control size to match their labels.

## Causes

- **Wrong status:** a job kept the same ID in all three sections of one `LazyVStack`. When it changed section, SwiftUI reused the old row with its old content. Row IDs now include the section.
- **Cog menu:** `NSApp.activate()` is only a request. When macOS declines it, `NSApp.isActive` still reads true while another app is in front. The first click then activates the app late, and that closes the new menu. The popover and the app windows now use `activate(ignoringOtherApps:)`. Apple plans to deprecate that call; if it stops working, `firstSettingsMenuStaysOpenUntilClosed` fails.

PR 47 changed how the cog accepts its first click. That did not fix this, and the old test missed it because the test closed the menu after 0.08 seconds.

## Evidence

- Drawing test, part of the native suite: fails on the old row IDs and passes now.
- Menu bar test with real clicks: fails on the old activation call. With the fix it passed three full runs of 95 checks with none skipped. The separate chevron run also passed.
- Full native suite, resume UI test, web tests and web lint pass.

## Open points

- In throwaway click tests, the menu opened on the first click every time. In a few runs it closed about a second later. Another app took focus in one of them. The rest had no visible cause. A later comparison had none: the app and a bare AppKit menu both stayed open in 30 of 30 runs. Other automation on the test Mac is the likely cause, but this is not proven.
- Not tested: the reporter's Mac, a real click on the status item (the test Mac hides it behind the notch), Intel, and macOS 15.
- "Updated" in the footer shows when the content last changed, not the last check. The Recent count stops at 12. Both are unchanged.
