# WP8: Windows app scaffold

PR: Dunky13/agent-job-queue#174. Spec: [cross-platform desktop](../specs/cross-platform-desktop.md), work package WP8. Decisions: [ADR 0013](../adr/0013-native-desktop-app-per-platform.md), [ADR 0014](../adr/0014-shell-policy-in-go.md), [ADR 0015](../adr/0015-windows-install-and-updates.md).

## Result

- `windows/AgentQueue.Core` (net10.0, portable): the strict contract types for `agent-heavy status --json` (`System.Text.Json`, `UnmappedMemberHandling.Disallow`, `required` members, `RespectNullableAnnotations`, exact member names), the CLI client with the Swift client's argument lists, deadlines and output bounds, the nine-page list in the Mac's order, and the mark geometry reader.
- `windows/AgentQueue` (WinUI 3, unpackaged, self-contained Windows App SDK 2.7.2): `NavigationView` with all nine pages (Settings header before the six Settings pages, built-in Settings hidden), Mica backdrop, the Queue page rendering Go's status words, tones, counts, banners and action states, `ContentDialog` confirmations from Go's `confirm` text, a notification-area icon on raw `Shell_NotifyIcon` that draws the generated mark in the taskbar theme's color, a native context menu with the Mac's items, and the first-run overflow hint as an `InfoBar`. Closing the window hides it; Quit is in the icon's menu. A second launch asks the first to show its window.
- Tokens: `design/tokens.json` gained `contrast.fluent` (light and dark Mica, Mica Alt, Acrylic fallback, Layer, Card, Control); every text color is checked against them. `Tokens.xaml` now also carries the tone text styles and the destructive button style, so the app never names a color.
- ADR 0013 records the H.NotifyIcon versus `Shell_NotifyIcon` spike and decides raw `Shell_NotifyIcon`.
- CI: `windows-app-tests` and `windows-app` on `windows-2025`, both in `ci-required`. `windows-app` publishes the app, launches it against `docs/screenshots/native-fixture.json`, fails unless its window, nine pages and notification-area icon rectangle exist, and uploads light and dark captures of the Queue page and the Start now confirmation.

## Evidence and what it does not prove

- Builds on `windows-2025`: the `windows-app` job.
- Launches on `windows-2025`: the same job (a hosted Windows Server image with a desktop).
- Windows 11 and Windows 10 22H2 VM launches: NOT PERFORMED.
- The Fluent surfaces are the WinUI 3 theme resource values, with translucent fills composited over their parent, not pixels sampled from a device. The Mica entries are its fallback colors; real Mica is tinted by the wallpaper.
- Fixture screenshots come from the macOS capture fixture. They pair with `docs/screenshots/mac-queue.png` and `mac-start-now.png`.

## Review rounds 1 to 3 (independent reviews of 361c33fb, 011057ab and 61087c9a)

Every finding is closed by a change, not a note, except the three listed under "Differs".

| Finding | Closed by |
|---|---|
| R1 M1 page stops updating after navigation | The page subscribes on `Loaded` and unsubscribes on `Unloaded`; the launch check leaves and returns and asserts it is listening again. |
| R1 M2 rebuild loses focus; R2-M4 reorder risk | The page is built once. Each section is a stack of `JobRowView`s keyed by (list, job id), updated in place; a row that moves is removed and inserted, never re-parented while attached. The monitor announces only a changed fingerprint. The launch check asserts one focused row survives an update to another, and that swapping two waiting jobs, promoting one to Running and removing one keep the same row views and raise no fault. |
| R1 M3 enum-like strings | Strict enums with an exact-name converter; unknown values are `ContractException`s; tests. |
| R1 M4 no global handler | `Fault` (log, message, remove the icon, exit) behind `UnhandledException`, the AppDomain, unobserved tasks, every async handler and the tray window procedure. |
| R1 M5, R2 minor 5 reasons for disabled actions | Help text and tooltip, and the reason printed on the row, under Resume and in the drain banner. |
| R2-M1 elapsed time freezes | A 1 s timer, running only while the page is shown, updates just the elapsed text (and its tone past the estimate). The launch check advances the clock and asserts one tick changes the text, then restores it. |
| R2-M2 finished-time format | `Words.FinishedAt` formats the month-day and the culture's short time apart; tests for en-US and nl-NL. |
| R2-M3 launch check did not assert | The script asserts every report field, including the revisit, in-place, reorder, row-name, elapsed-tick and error-bar fields; the head's artifact shows all true. |
| R1 minors 1, 2, 4, 5, 7 to 10, 12 to 16, 18 | Wait detail, bold status word, DPI size, tray after Quit, process runner bounds, duplicate members and lease all-or-none, richer launch report, quit text hidden, tray Settings, no double submit, Stop draining, lock files, polling cadence. |
| R1 minor 3 | A generated plated `.ico` (`queue-tool tokens`) is the `ApplicationIcon`; the window icon follows the taskbar theme. The icon bytes are identical across architectures and Go releases (hand-written PNG framing, quantized geometry, pinned digest). |
| R1 minor 6, R2 minors 1 and 2 | A custom `Main` takes an exclusive lock file in the user's `%LOCALAPPDATA%` before XAML starts (no `Global\` name another user could squat; the system releases it if the app dies); a later launch grants the foreground to the running PID only and writes a request file the first watches. |
| R1 minor 9, R2 minor 4 destructive button | Generated rest, hover and pressed fills (contrast-checked); the disabled look is the theme's. |
| R1 minor 11, R2 minor 8 screenshots | Real recapture of the Mac main window; the Windows run pins the clock 95 s after the recorded start, so both show "1m 35s". |
| R3 N-M1 release build never compiled | CI builds the app in Release without `TestHooks` in its own required step; the proof code and report live in `App.SmokeReport.cs` and `#if TEST_HOOKS` blocks, so the release build has none of it. |
| R3 N-M2 focus after a row action | `ChangeAsync` remembers which job's row held the keyboard and its neighbours and refocuses that job's row wherever it lands, else a neighbour. The reorder proof asserts it for the swap and the promotion. |
| R3 N-M3 lists to UI Automation | `JobListPanel` is a List peer named for its section and `JobRowView` a ListItem peer with its position and size of set (the total, so a folded Waiting list reads "n of 8"). `scripts/test-windows-app-uia.ps1` reads the page through UI Automation and the script asserts control types, names and position. |
| R3 N-m1, N-m2 elapsed check and hidden timer | The proof moves the clock and waits for the page's real timer (at least two ticks); the timer runs only while the page is shown and the window is visible. |
| R3 N-m3 lock and PID | One locked file holds "pid session"; only a sharing violation means held; a launch from another session says so. |
| R3 N-m4 macOS light captures | Recaptured with the harness's `--snapshot-appearance`, pixel-checked. |
| R3 N-m5 duplicate ids | `SnapshotParser` refuses duplicate job ids; test. |
| R3 nits | Set size is the total; dark hover lightens; `openPopups` and the hint are asserted in every case; promotion compares parsed id lists. |
| R1 minor 17 | ADR 0015 now says the P/Invoke declarations are hand-written. |
| R2 minor 3 tray flap | `Ensure` tries a modify first and adds only when the icon is missing, and stops the retry timer on success. |
| R2 minor 6 row names | Each row is named "title, status word" with its set position and size. |
| R2 minor 9 confirmation | The dialog names the job: title, project and branch, "Job #id · status". |
| Nits | Closed bars collapse; the focused button stays enabled during a change (a second change is refused and "Updating queue…" shows); the glyph colors are explained; caption sizes come from generated styles; `NIM_ADD` retries; Go-generated action-result and error fixtures; test hooks only in test-hook builds. |

Differs: Narrator's "item x of y" comes from each row's set position and size on a stack, not from a `ListView`, because a `ListView` over `UIElement` items could re-parent a moving row. The page's fingerprint omits the scheduler block (this page draws none); the System page will fingerprint its own. Open log, Show details and the Queue controls (Parallel, Drain, scheduling) are WP10.

## Remaining work

0. The WP8 row stays open after merge for the supervisor, the VM launches, the setup lock holder and the `.old-*` cleanup at launch (WP12 assigns that to WP8).

1. **Supervisor (unblocked: #172, WP6b, has merged).** `IHelperSupervisor` in `AgentQueue.Core/Supervision` is the seam; `NotWiredSupervisor` stands in and `App.OnLaunched` does not yet start anything. This PR keeps the wiring out on purpose; the follow-up, on top of the merged `supervise`, is:
   - start `agent-heavy supervise` with the lifeline and a kill-on-close Job Object, following #172's ADR 0014 text and `internal/lifeline`;
   - add build pinning (refuse to launch `supervise` when `version --build` on disk differs from the app's build);
   - show its status channel in the icon's tooltip and menu ("Starting…", failures, Retry, Stop waiting);
   - prove "quitting or killing the app stops the helpers" and "setup accepts the real app, `supervise`, helper chain as the lock holder" with a test that kills the app.
2. Row click and the inspector (WP10 job detail); the quick panel and a Fluent context menu (WP10); Settings pages; start at sign-in; notifications.
3. Windows 11 and Windows 10 22H2 manual launches.
4. Owner approval of the Windows deferrals (Pause of a running job, the hog list, reopening a worker group): none was recorded, so this PR's shell offers no Pause. The owner decided on 2026-12-25 to build Pause and the hog list instead ([WP4c](wp4c-windows-pause-hogs.md)); reopening a worker group is still a proposed deferral.

## Next steps

```sh
git fetch origin && git merge origin/main   # signed, signed-off merge commit; #172 is already in
dotnet test windows/AgentQueue.Core.Tests    # portable, runs on macOS and Linux too
GOTOOLCHAIN=go1.27.5 bash scripts/validate.sh
```
