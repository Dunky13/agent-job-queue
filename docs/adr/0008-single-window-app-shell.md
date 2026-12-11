---
status: proposed
---

# One main window and a non-activating menu bar panel

The app has a 500 by 650 popover that reuses the full queue panel, and five separate titled windows: queue, learned workloads, about and updates, agent integration, and remote access. Each has its own layout. The owner finds it stiff and disjointed and wants clear click flows (R8, R20, R22, R23). The cog menu inside the activating popover needed an event-replay workaround (#112).

The decision (D3):

- **Main window.** One Rex-style window with a sidebar (Queue, Learning, System, Settings), an inspector column, a unified toolbar, materials, one shared spring animation that honours Reduce Motion, and a Command-K palette built from the same action registry as the menus.
- **Menu bar.** The status item opens a compact, non-activating `NSPanel` built from the same components. Its gear is a button that opens Settings, never a menu.
- **Click rule.** Every list follows one rule: a row click opens detail, and actions are trailing buttons, context menu items and keys.
- **Dashboard.** The web dashboard mirrors the same four sections, copy and click rule.
- **Toolchain.** It stays plain `swiftc` with macOS 15 as the target, and visuals use what the pinned Xcode 16.4 SDK offers.

The details are in the [spec](../specs/learning-adaptive-redesign.md#9-ui-r7-r8-r15-to-r17-r20-to-r23-d3).

## Consequences

- The popover event machinery goes: click replay, local and global monitors and the menu tracking depth, leaving one outside-click monitor. The first-click regression test moves to the panel.
- The app shows a Dock icon only while the main window is open. Switching to `.regular` is followed by an explicit activation and `makeKeyAndOrderFront`, because the policy switch alone does not bring the window forward. A reopen from Finder shows the window, and a login launch stays menu-bar-only.
- Acceptance includes an owner walkthrough of the first shell build.
- Shared tokens and components (`native/Components/`) and matching CSS custom properties keep the native app and dashboard consistent.
- Liquid Glass waits for a toolchain bump past Xcode 16.4.
- The web dashboard uses buttons rather than drag and drop for merge and split.
- The setup diagnostic window stays separate because it runs before the queue exists.
- Assist configuration and Ask agent are absent from the dashboard by design ([ADR 0007](0007-agent-assist-through-harness-command.md)).

## Considered options

- **Keep separate windows and restyle them.** This is less work, but navigation stays disjointed.
- **SwiftUI `MenuBarExtra` with an app scene.** It is non-activating by default, as Kanarie shows, but it means moving the AppKit app lifecycle, supervisor ownership and status menus to a SwiftUI `App`, which is a larger change than a panel.
- **Keep the popover with #112's replay.** It works on current builds, but it keeps a fragile layer of event handling the owner has already hit once.
