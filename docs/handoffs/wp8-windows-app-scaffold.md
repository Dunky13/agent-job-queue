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

## Review round 1 (independent review of 361c33fb)

| Item | Status |
|---|---|
| M1 page stops updating after navigation | Fixed: subscribe on `Loaded`, unsubscribe on `Unloaded`; the launch check revisits the page and requires it to be listening with its rows drawn. |
| M2 rebuild loses focus | Mostly fixed: the monitor announces only a changed fingerprint (as the Mac's `hasSameContent`), no change at read start, focus restored by tag after a redraw, 2 s visible and 10 s hidden cadence. Not done: an in-place keyed list or list semantics for Narrator; a running job's elapsed time refreshes only when the queue changes. |
| M3 enum-like strings | Fixed: strict enums (tone, mark, list, icon, scheduling mode, over-headroom) with an exact-name converter; unknown values become `ContractException`; tests. |
| M4 no global handler | Fixed: `Fault` handles `UnhandledException`, the AppDomain and unobserved tasks, wraps handlers and the tray window procedure, logs, shows, removes the icon and exits. |
| M5 disabled reason invisible | Fixed: help text, tooltip and a printed line on the row. |
| Minor 1, 2, 4, 5, 7, 8, 9, 10, 12, 13, 14, 15, 16, 18 | Fixed (wait detail, bold status word, DPI size, tray after Quit, process runner bounds and encoding, duplicate members and lease all-or-none, destructive hover, richer launch report, false quit text hidden, tray Settings, no double submit, Stop draining, lock files with `RestoreLockedMode`, polling cadence). |
| Minor 3 | Partly: the window icon follows the taskbar theme and updates; no generated `.ico` for the exe's `ApplicationIcon`. |
| Minor 6 | Different fix: a per-user (SID) named mutex and event in the `Global\` namespace with `AllowSetForegroundWindow`, not `AppInstance` with a custom `Main`. A second launch still starts XAML before it exits. |
| Minor 11 | Fixed: the macOS images are a real recapture of the main window. |
| Minor 17 | Different fix: ADR 0015 now says the P/Invoke declarations are hand-written (about fifteen); CsWin32 was not adopted. |
| Parity decisions | Row actions and context menu match the Mac's labels; the row shows the position or glyph, title, the Mac's detail line, tags and the fold after five waiting jobs. Open log, Show details and the Queue controls (Parallel, Drain, scheduling) are WP10. |
| Nits | Done: test hooks only in `-p:TestHooks=true` builds, `--page` validated in `StartupOptions`, notice below the title, `PaneDisplayMode` auto, `TitleBar`. Not done: caption size and `MinHeight` still raw, `NIM_ADD` retry after a DPI-driven `TaskbarCreated`, Go-generated fixtures for action results and the `{"error": ...}` shape. |

## Remaining work

0. The WP8 row stays open after merge for the supervisor, the VM launches, the setup lock holder and the `.old-*` cleanup at launch (WP12 assigns that to WP8).

1. **Supervisor (unblocked: #172, WP6b, has merged).** `IHelperSupervisor` in `AgentQueue.Core/Supervision` is the seam; `NotWiredSupervisor` stands in and `App.OnLaunched` does not yet start anything. This PR keeps the wiring out on purpose; the follow-up, on top of the merged `supervise`, is:
   - start `agent-heavy supervise` with the lifeline and a kill-on-close Job Object, following #172's ADR 0014 text and `internal/lifeline`;
   - add build pinning (refuse to launch `supervise` when `version --build` on disk differs from the app's build);
   - show its status channel in the icon's tooltip and menu ("Starting…", failures, Retry, Stop waiting);
   - prove "quitting or killing the app stops the helpers" and "setup accepts the real app, `supervise`, helper chain as the lock holder" with a test that kills the app.
2. Row click and the inspector (WP10 job detail); the quick panel and a Fluent context menu (WP10); Settings pages; start at sign-in; notifications.
3. Windows 11 and Windows 10 22H2 manual launches.
4. Owner approval of the Windows deferrals (Pause of a running job, the hog list, reopening a worker group): none is recorded, so the shell offers no Pause.

## Next steps

```sh
git fetch origin && git merge origin/main   # signed, signed-off merge commit; #172 is already in
dotnet test windows/AgentQueue.Core.Tests    # portable, runs on macOS and Linux too
GOTOOLCHAIN=go1.27.5 bash scripts/validate.sh
```
