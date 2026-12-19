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

## Remaining work

1. **Supervisor (blocked on #172, WP6b).** `IHelperSupervisor` in `AgentQueue.Core/Supervision` is the seam; `NotWiredSupervisor` stands in and `App.OnLaunched` does not yet start anything. When #172 merges, merge `origin/main`, then:
   - start `agent-heavy supervise` with the lifeline and a kill-on-close Job Object, following #172's ADR 0014 text and `internal/lifeline`;
   - add build pinning (refuse to launch `supervise` when `version --build` on disk differs from the app's build);
   - show its status channel in the icon's tooltip and menu ("Starting…", failures, Retry, Stop waiting);
   - prove "quitting or killing the app stops the helpers" and "setup accepts the real app, `supervise`, helper chain as the lock holder" with a test that kills the app.
2. Row click and the inspector (WP10 job detail); the quick panel and a Fluent context menu (WP10); Settings pages; start at sign-in; notifications.
3. Windows 11 and Windows 10 22H2 manual launches.
4. Owner approval of the Windows deferrals (Pause of a running job, the hog list, reopening a worker group): none is recorded, so the shell offers no Pause.

## Next steps

```sh
git fetch origin && git merge origin/main   # after #172 merges; signed, signed-off merge commit
dotnet test windows/AgentQueue.Core.Tests    # portable, runs on macOS and Linux too
GOTOOLCHAIN=go1.27.5 bash scripts/validate.sh
```
