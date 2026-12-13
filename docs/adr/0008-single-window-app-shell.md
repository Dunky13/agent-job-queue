---
status: accepted
---

# One main window and a non-activating menu bar panel

The app has a 500 by 650 popover that reuses the full queue panel, and five separate titled windows: queue, learned workloads, about and updates, agent integration, and remote access. Each has its own layout. The owner finds it stiff and disjointed and wants clear click flows (R8, R20, R22, R23). The cog menu inside the activating popover needed an event-replay workaround (#112).

The decision (D3):

- **Main window.** One Rex-style window with a sidebar (Queue, Learning, System, Settings), an inspector column, a unified title bar, materials, and one shared spring animation that honours Reduce Motion. The menus share one action list. A command palette is not built: nothing the owner asked for needs it.
- **Menu bar.** The status item opens a compact, non-activating `NSPanel` built from the same components. Its gear is a button that opens Settings, never a menu.
- **Click rule.** Every list follows one rule: a row click opens detail, and actions are trailing buttons, context menu items and keys.
- **Dashboard.** The web dashboard mirrors the same four sections, copy and click rule.
- **Toolchain.** It stays plain `swiftc` with macOS 15 as the target, and visuals use what the pinned Xcode SDK offers (Xcode 26.6 since the toolchain bump; the SDK adopts Liquid Glass chrome automatically, and the owner reviews it).

The details are in the [spec](../specs/learning-adaptive-redesign.md#9-ui-r7-r8-r15-to-r17-r20-to-r23-d3).

## Consequences

- The popover event machinery goes: click replay, local and global monitors and the menu tracking depth, leaving one outside-click monitor. The first-click regression test moves to the panel.
- The app shows a Dock icon only while the main window is open. Switching to `.regular` is followed by an explicit activation and `makeKeyAndOrderFront`, because the policy switch alone does not bring the window forward. A reopen from Finder shows the window, and a login launch stays menu-bar-only.
- Acceptance includes an owner walkthrough of the first shell build.
- Shared tokens and components (`native/Components/`) and matching CSS custom properties keep the native app and dashboard consistent. The app-level code lives in `native/Shell/`, because `native/App/` would collide with the entry point directory `native/app/` on a case-insensitive volume.
- Liquid Glass waited for a toolchain bump past Xcode 16.4. Update (2026-12-13): CI and distribution now build with Xcode 26.6, so the SDK adopts Liquid Glass chrome automatically; explicit Liquid Glass styling is a separate decision after an owner review.
- The web dashboard uses buttons rather than drag and drop for merge and split.
- The setup diagnostic window stays separate because it runs before the queue exists.
- Assist configuration and Ask agent are absent from the dashboard by design ([ADR 0007](0007-agent-assist-through-harness-command.md)).

## Considered options

- **Keep separate windows and restyle them.** This is less work, but navigation stays disjointed.
- **SwiftUI `MenuBarExtra` with an app scene.** It is non-activating by default, as Kanarie shows, but it means moving the AppKit app lifecycle, supervisor ownership and status menus to a SwiftUI `App`, which is a larger change than a panel.
- **Keep the popover with #112's replay.** It works on current builds, but it keeps a fragile layer of event handling the owner has already hit once.
