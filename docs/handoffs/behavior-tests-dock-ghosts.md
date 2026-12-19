# BehaviorTests left stale Dock tiles

## Report

After many local runs of `scripts/test-native.sh`, the macOS Dock held 140 `BehaviorTests` tiles with a running indicator. No `BehaviorTests` process existed. Restarting the Dock (`killall Dock`) removed them.

## Cause

`checkMainWindowActivation` opened and closed the main window through `WindowCoordinator`, which switched the real activation policy `.regular`, `.accessory`, `.regular`, `.accessory` in one process. The Dock adds a tile for each switch to `.regular`; when a process switches more than once, the Dock often keeps one or more of those tiles after the process exits. Measured on macOS 27.2 (Apple Silicon), Dock restarted before each comparison:

| Variant | Runs | Tiles left per run |
| --- | --- | --- |
| BehaviorTests, plain executable (before) | 3 + 3 + 1 | 1, 1, 1 / 2, 2, 2 / 0 |
| BehaviorTests in an `LSUIElement` `.app`, fixed bundle identifier | 2 | 1, 1 |
| BehaviorTests in an `LSUIElement` `.app`, unique bundle identifier per run | 3 | 1, 2, 2 |
| Minimal probe, 1 / 2 / 3 switches to `.regular` | 1 each | 0 / 1 / 2 |
| Minimal probe, 3 switches with 0.3 to 1 s waits or run-loop spins between | 1 each | 2 |

The result is not deterministic, does not depend on bundling, and waiting does not help. No public API reports when the Dock has caught up, so a test cannot wait for it.

## Fix

`WindowCoordinator.setActivationPolicy` is now a replaceable closure whose default is the live `NSApp.setActivationPolicy`. BehaviorTests replaces it with a recorder before any window opens, and `checkMainWindowActivation` asserts the recorded request: opening adds the Dock icon, closing removes it, and reopening at a job adds it again. The app's behaviour is unchanged.

After the fix, 5 runs of BehaviorTests passed all 190 checks and left no tile; 3 runs of the previous build in the same session left 2 each.

## Remaining

- The live policy switch is still exercised by `MenuBarUITests` (`native/tests/run-menu-bar-ui-tests.sh`). That suite, `ResumeUITests` and `BootstrapUITests` switch the real policy more than once per process, so running them may still leave Dock tiles. They are not part of `scripts/test-native.sh`.
- Not checked: whether the installed app leaves tiles when its window is opened and closed repeatedly before it quits.
- Existing tiles from earlier runs need one `killall Dock`.
