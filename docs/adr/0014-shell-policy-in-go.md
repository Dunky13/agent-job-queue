---
status: proposed
---

# Shells render; Go decides

[ADR 0013](0013-native-desktop-app-per-platform.md) adds a Windows app in C# and a Linux app in Rust beside the Swift app. Today the Swift app holds policy that each new shell would otherwise copy, and some of it is already copied into the dashboard:

- **Status words.** `StatusWord` and `StatusPill` (`native/Components/`) and `statusWord()` in `remote/static/ui.js` each turn a job or queue state into "Running", "Waiting", "Failed (exit 2)", "Drain needs attention" and so on. They already agree only because tests compare them.
- **Action enablement.** `QueueAction.isEnabled` (`native/Queue/QueueActions.swift`) decides when Run next, Move to end, Start now, Cancel, Resume, Drain, Undrain, the parallel limit and the scheduling mode are available, and with which values. The daemon publishes only `canCancel`, `canReorder` and `canStart`; the rest is Swift logic, mirrored in the dashboard.
- **Result and refusal copy.** "Job #12 moved to the front of its lane.", "This job is no longer available to cancel." and similar strings live in Swift and JavaScript.
- **Setup decisions.** `QueueBootstrapDecision` and the phase machine in `native/Setup/AgentBootstrap.swift` decide between a legacy install, ready, or install with a reason, and which recovery comes next.
- **The update restart gate.** `QueueUpdateGate` (`native/Updates/AgentUpdates.swift`) opens a drain, asks the daemon to prepare a restart ([ADR 0005](0005-update-readopts-running-jobs.md)), retries a refused prepare once a minute, keeps a lapsed drain closed and only then releases the updater's relaunch.
- **Supervision and launch policy.** `AgentSupervisor` decides which helpers run, their environment allowlist, the 10-second restart throttle, the 1 MiB log bound, adoption of a running daemon, and SIGTERM then SIGKILL on quit.
- **The assist runner.** `native/Assist` runs the harness command and parses its report ([ADR 0007](0007-agent-assist-through-harness-command.md)).

Copied three or four times, each rule drifts. The decision: **move these rules into Go, publish their results in the wire types, and let every shell render them.**

## Decision

1. **Status words and tone in the status JSON.** Each `wire.Job` gains `statusWord` (the exact text every surface shows) and `tone` (`neutral`, `positive`, `caution`, `critical`), and `wire.Queue` gains `statusWord`, `tone` and `mark` (`idle`, `running`, `paused`, `draining`, `attention`, the [icon states](../icon-consistency.md)). The shells map `tone` to the token colours and `mark` to the shared mark geometry; they no longer compute either.
2. **Action state in the status JSON.** Each job gains `actions`, an object keyed by action name with `{enabled, reason, confirm}`, for example `"actions": {"cancel": {"enabled": false, "reason": "The job already finished."}}`. `reason` is the user-facing text for a disabled action (a tooltip or caption) and `confirm` says the shell must ask first. The queue gains the same object for `resume`, `drain`, `undrain`, `limit` and `scheduling`, with the allowed values (`drainMinutes`, `limits`, `modes`) so no shell hard-codes the lists. The existing `canCancel`, `canReorder` and `canStart` stay for one release so an older dashboard or app keeps working, then go.
3. **Result copy from the command.** Each `--json` action command returns `message`, the sentence the shell shows after it succeeds, and a refusal carries the reason the shell shows instead. Confirmation titles and bodies come with the action state.
4. **Setup decisions in Go.** A new `agent-heavy setup next --json` (exact name chosen in the work package) returns what the shell should do now: nothing, install with a reason, run an approved repair, wait, or ask the operator about specific issues and recoveries, using the existing [preflight](../../GLOSSARY.md) report. The shell keeps only presentation state: which step it is showing and whether a request is in flight.
5. **The update restart gate in Go.** A new command runs the whole gate (open the drain, prepare the restart, retry a refusal every minute, keep a lapsed drain closed) and reports progress as JSON lines. The shell starts it when its updater is ready to relaunch, shows its progress line ("Update ready: waiting for starting jobs before it restarts"), and releases the relaunch when the command reports ready. macOS calls it from the Sparkle delegate, Windows from its updater (ADR 0015), and Linux when a package upgrade replaced the binaries under a running app (ADR 0016).
6. **Supervision in Go.** A new `agent-heavy supervise` is the one helper the app starts. It inherits the app's lifeline on fd 3 and starts the daemon, the scheduler and, while enabled, the phone-access service with today's rules: the environment allowlist, private bounded logs, the restart throttle, adoption of a running daemon, and the graceful then forced stop. Each helper gets its own lifeline from the supervisor, so a crash or force quit of the app still ends all of them. On Windows the lifeline is an inherited pipe handle plus a kill-on-close Job Object; worker processes break away from it so jobs survive, as they do today.
7. **Assist in Go.** `agent-heavy assist` runs the configured harness command, applies the redaction and returns the parsed report and suggestions as JSON.

New fields start in `internal/wire` and regenerate the [contract fixtures](../../GLOSSARY.md), per AGENTS.md. Each shell, including the dashboard, gets a fixture test that renders the words, tones and action states from those fixtures unchanged.

## What stays in each shell

- Rendering with the platform's own controls, layout and accessibility, following the [idiom map](../specs/cross-platform-desktop.md#idiom-map).
- OS integration: the tray icon and panel or menu, the login item, notification delivery, the updater framework and its user interface, file reveal, the clipboard, keyboard shortcuts, window management and the Dock or taskbar presence.
- Spawning `agent-heavy supervise` with the lifeline, and the CLI client that spawns `agent-heavy ... --json` and `agent-remote ...`.
- Local view state: selection, scroll position, whether the inspector is open, and in-flight indicators.
- Motion, honouring each platform's reduce-motion setting.
- Platform-only pages and copy, such as the macOS Permissions page, and the Linux note that updates come from the package manager.

## Consequences

- The Windows and Linux apps start with only presentation and OS integration to write, which keeps three UI codebases affordable.
- The dashboard drops its copy of status words and action rules and reads the same fields.
- The macOS app migrates in steps. Words, tones and action state come first and are cheap; the supervisor and update gate move after the Go commands have their own tests, and `AgentSupervisor.swift` and `QueueUpdateGate` are deleted once the app uses them. Until then the Swift versions stay authoritative on macOS.
- Status JSON grows by a few fields per job. It stays one call per refresh.
- Status words become English strings chosen by Go. No shell is localized today; localization would add a locale argument to the same commands.
- The status contract and daemon socket keep the compatibility rules from ADR 0005; the boolean `can*` fields are removed only after one release.

## Considered options

- **Keep policy in each shell with shared tests.** No backend change, but four copies of every rule, and the tests only find drift after it happens.
- **A shared library per language generated from Go.** Code generation into Swift, C#, Rust and JavaScript for logic, not only types, is far more machinery than publishing the results.
- **A local HTTP API for the shells.** The phone-access server already exists, but ADR 0008 and the current client keep the desktop app on the CLI, and an HTTP surface adds authentication and port handling to every desktop install.
