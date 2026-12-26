# WP10, Windows: single instance and reopen, keyboard shortcuts and app commands

Fourth of the WP10 pull requests for Windows (one per parity row group, [spec](../specs/cross-platform-desktop.md) section 4; after [Queue](wp10-queue.md), [System](wp10-windows-system.md) and [Scheduling](wp10-windows-scheduling.md)). It closes two rows: **Single instance and reopen** and **Keyboard shortcuts and app commands**. The Mac's behaviour and names (`AppDelegate`, `QueueAppAction`, the main menu) are the reference, the Linux port's ([handoff](wp10-linux-instance-shortcuts.md)) is its sibling, and Windows' conventions carry them.

## What changed

- **A request instead of a "show" file** ([ADR 0015](../adr/0015-windows-install-and-updates.md), "Single instance and reopen, as built"). The lock stays what it was: an exclusively opened file in `%LOCALAPPDATA%\AgentQueue\app`. The `show-request` file is gone; a second launch connects to the running app's per-user named pipe (`AgentQueue.Launch.<SID>`, `CurrentUserOnly` on both ends, message mode), sends one `LaunchRequest`, and ends with the app's answer (`SingleInstance.cs`, `Program.cs`). The ADR compares the lock-and-file mechanism, the Windows App SDK's `AppInstance` redirection and the pipe, and records why the pipe.
  - **Requests** (`AgentQueue.Core/Shell/LaunchRequest.cs`): no arguments (show the window), `--open-window` (the Mac's flag: show it even with `--background`), `--page <id>`, `--setup` (the Mac's setup window: the main window for now, the Setup window is its own row) and `--background`. `--setup` with `--page` is refused; so is a page that does not exist, with the list. A release build takes these and no other argument, as before.
  - **Test options never reach a running app.** `LaunchRequest.TryParse` has no case for `--status-fixture`, `--smoke-report`, `--command-log`, the proofs and the rest: it refuses them wherever they stand. A launch that carries one while the app runs is refused where it is made, in a message box that names the option, and ends with status 2. The running app parses a forwarded line with the same method, so a client that skips the launcher (the launch check does) gets `Refused` and nothing is read or written. The first launch's own request part is checked by the same parser.
  - **Refusals reach the launcher** as the running app's answer (`Served`, `Refused` with the sentence, `Quitting`); a launch shows it in a message box, which is what a window app has instead of a terminal, and ends with 0, 2 or 1.
  - **Foreground**: the launch grants the running app the right (`AllowSetForegroundWindow` on the process id the pipe names), the app answers after `Reveal()`, which now also restores a minimized window and calls `SetForegroundWindow`; where Windows still refuses, the taskbar button flashes (Windows' own answer). Hidden in the notification area, not yet shown (`--background`), open and minimized are one state for a request.
  - **`--background`**: the first launch starts with no window; a sign-in launch while the app runs asks for nothing, does not connect and ends 0 (as before). One that names `--page`, `--setup` or `--open-window` is served.
  - **While the first app quits**: from the start of Quit a request is answered `Quitting`; the launcher says "Agent Queue is quitting. Start it again once it has stopped." (status 1). The pipe closes before the lock is released; a launch that cannot connect for 10 seconds tries to claim the lock once more.
  - **Another session** of the same account is told so, and nothing is sent.
- **Commands and keys** (`AgentQueue.Core/Shell/AppCommands.cs`, `Commands.cs`). One table registers every accelerator once; the app builds `KeyboardAccelerator`s from it.

  | Command (the Mac's name) | Mac | Windows | Where it is registered | Action |
  |---|---|---|---|---|
  | Open Agent Queue | File menu, status item | none (the icon, its menu, a second launch) | tray menu | `Reveal()` |
  | Settings… | Command-Comma | Ctrl+, | the window's root grid | the Settings page the window is on, else General (`ShowSettings`; the tray's Settings is the same request) |
  | Close Window | Command-W | Ctrl+W (Alt+F4 and the caption's X are the system's and do the same) | the window's root grid | hides to the notification area; the app keeps running |
  | Quit Agent Queue | Command-Q | none (the tray menu) | tray menu | stops the helpers, jobs keep running |
  | Refresh | Command-R | Ctrl+R and F5 | each page's Refresh button (`Ui.Refresh`) | the button's click; tooltip "Refresh (Ctrl+R)"; UI Automation announces `Control+R` |
  | Done (job detail) | Escape | Escape | the detail | closes the detail |

  The names are the Mac's, shared in `ui-copy.json` (`commands`, merged with the Linux PR) and checked against the Mac's Swift source by `TestQueueCopyIsTheMacsWords`; `CommandWords` mirrors them and `AppCommandsTests` pins them. The tray's strings now read `CommandWords` too.
- **Not commands of this app**, and why: About Agent Queue (the sidebar already holds "About and updates"; a command with no surface would be dead code), Hide, Hide Others, Show All, Minimize, Zoom, Bring All to Front and Services (the window manager's: Win+Down, the caption), Undo, Redo, Cut, Copy, Paste and Select All (the text fields'), **Report a Problem…** (no Windows `ProblemReport` yet).

## Decisions to check

- **Ctrl+, for Settings.** Microsoft's [keyboard accelerators](https://learn.microsoft.com/windows/apps/develop/input/keyboard-accelerators) page lists Refresh (F5 or Ctrl+R) and Close (Ctrl+W) as common accelerators and has no Settings entry, so Ctrl+, is the Mac's Command-Comma mapped, with Windows Terminal and Visual Studio Code as precedent; it collides with no common key. I did not open Windows 11 inbox apps (no Windows machine here), so "some inbox apps use none" is NOT VERIFIED. A focused text field handles the key before the window if it ever claims it.
- **No Ctrl+Q.** The spec already says Quit is the tray menu on Windows; Ctrl+Q is not a Windows convention, closing never quits (spec section 2), and an accidental Quit stops the helpers. A keyboard-only person reaches the menu through Win+B (the notification area) and the Menu key. If this should change, add the shortcut to `AppCommands.Quit` and `App.OnTrayCommand`'s quit path; the table, the tooltip text and the tests follow.
- **Refresh has two keys, on the button, not a window command.** Each page owns its Refresh button, so the accelerator lives there (WinUI shows the key in the tooltip and announces it); a page without the button has no Refresh, as on the Mac. The first key (Ctrl+R) is the one the tooltip and UI Automation name.
- **A tooltip and the accelerator key are the "hints".** WinUI shows an accelerator's key in a button's tooltip, which `Ui.Refresh` sets explicitly in the Mac's form ("Refresh (Ctrl+R)"). Access keys (Alt+letter) are not added: the window has no menu bar and the sidebar items are reached by arrows; this is not a gap in the Mac's names.
- **A pipe, not `AppInstance`** (ADR 0015 has the table). The lock stays a file because a file in the user's profile is per user across sessions and cannot be squatted; the process and session ids it used to carry are replaced by what the pipe says (`GetNamedPipeServerProcessId`, `ProcessIdToSessionId`).
- **Command log.** `--command-log <file>` (test-hook builds only, refused as a request like every other test option) appends each command the app runs, after its effect, so the launch check waits on a file's change and then reads the state. A release build compiles `Commands.Record` away.

## Tests

- **Core** (`AgentQueue.Core.Tests`, run on Windows CI and, by the author, in a .NET 10.0.405 container on a Mac: 217 passed, 1 skipped, the real-registry test): `LaunchRequestTests` (every page, the combinations, every test option refused wherever it stands, the wire both ways, a forwarded line is parsed as a command line, replies survive the wire), `AppCommandsTests` (the names equal `ui-copy.json`, no key is bound twice, the Mac's keys map to Windows ones, Quit and Open have none, the tooltip form).
- **The launch check** (`scripts/test-windows-app.ps1`, case `single-instance`; `detail-escape`; the UI Automation helper `test-windows-app-uia.ps1` gained `-Dialog`, `-Selected` and `-Accelerators`). The waits are on events: a file's change (`FileWaiter`: the report and the command log, ending early with an error if the app exits), a process's exit (a second launch ends after the app showed the window), UI Automation's window-opened event (the launcher's message box). The case starts the app with `--background`, then: a second sign-in launch ends 0 and wakes nothing; a plain launch shows the window in front (`GetForegroundWindow`); `--page scheduling` puts the window there (UI Automation reads the selected sidebar item); Ctrl+, keeps Scheduling; from Queue it opens General; Ctrl+R and F5 each run Refresh; the Refresh button's accelerator key reads `Control+R`; Ctrl+W hides the window and the app keeps running, a launch brings it back in front; Alt+F4 the same, `--open-window` brings it back; a minimized window comes back restored and in front; `--background --page system` is served; refused launches (a fixture, a capture, an unknown page, `--setup` with `--page`) show their message to UI Automation and end 2 without the running app writing the probe file; hostile lines (`--smoke-report`, `--status-fixture`, `--command-log`, a request too long) sent straight to the pipe are answered `Refused`, and a forwarded `--page learning` is served. `detail-escape` presses Escape with a job's detail open and waits for `done`.
- The keys are real input (`keybd_event`) into the foreground window, which the case asserts first.

## Not done and not verified

- **A launch during Quit** is refused by code only: the window for it is the helpers' stop, and the launch check's fixture run has no helpers.
- **A second launch from Explorer, the Start menu or a taskbar click**, which is where the launcher's foreground right comes from in real use: the launch check starts the second launch from a script, which is what CI has. NOT PERFORMED.
- **Another session of the same account**: by code, no test (CI has one session).
- **Narrator** reading the accelerator keys, **a keyboard layout without the US comma position**, and **the tooltip's appearance**: NOT PERFORMED. No captures were produced: nothing at rest changed on screen (the tooltip appears on hover or focus).
- **The Setup window** itself, and **Report a Problem…**, are other rows.
- Nothing ran on Windows on the author's machine (a Mac): the app was compiled and run only by the hosted Windows jobs.

## Next

1. The Setup window row gives `--setup` its window (`App.Serve`).
2. The remaining Windows rows: Agents, Phone access, About and updates, Permissions, Assist, notifications.
