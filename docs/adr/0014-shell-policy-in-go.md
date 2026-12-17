---
status: accepted
---

# Shells render; Go decides

[ADR 0013](0013-native-desktop-app-per-platform.md) adds a Windows app in C# and a Linux app in Rust beside the Swift app. Today the Swift app holds policy that each new shell would otherwise copy, and some of it is already copied into the dashboard:

- **Status words.** `StatusWord` and `StatusPill` (`native/Components/`) and `statusWord()` in `remote/static/ui.js` each turn a job or queue state into "Running", "Waiting", "Failed (exit 2)", "Drain needs attention" and so on. They agree only because tests compare them. The tray's count line ("3 running · 1 lease · 1 paused", `activeText` in `ui.js`) is the same kind of rule.
- **Action enablement and visibility.** `QueueAction.isAllowed(in:)` (`native/Queue/QueueActions.swift`) decides when Run next, Move to end, Start now, Cancel, Resume, Drain, Undrain, the parallel limit and the scheduling mode are available, and with which values. Rows also hide actions: Start now is not shown when it is not allowed, and Run next and Move to end are hidden for a job already at that end of its lane (`native/Queue/JobRows.swift`, `isAtLaneEnd`). The daemon publishes only `canCancel`, `canReorder` and `canStart`; the rest is Swift logic, mirrored in the dashboard.
- **Result and refusal copy.** "Job #12 moved to the front of its lane.", "This job is no longer available to cancel." and similar strings live in Swift and JavaScript.
- **Learning rules.** Merge and split validation, member search limits and the controller status sentence ("Waiting for the controller to apply these corrections. Active jobs continue.") live in `native/Learning/AgentLearning.swift` and again in `remote/static/profiles.js`.
- **System and scheduling copy.** The queue advice word and its color (Raise, Lower, Keep in `native/System/SystemSection.swift`), the headroom range of 5 to 50 percent and the saved-setting messages (`native/Settings/QueueSettings.swift`).
- **Setup decisions.** `QueueBootstrapDecision` and the phase machine in `native/Setup/AgentBootstrap.swift` decide between a legacy install, ready, or install with a reason, and which recovery comes next.
- **The update restart gate.** `QueueUpdateGate` (`native/Updates/AgentUpdates.swift`) opens a drain, asks the daemon to prepare a restart ([ADR 0005](0005-update-readopts-running-jobs.md)), retries a refused prepare once a minute, keeps a lapsed drain closed and only then releases the updater's relaunch.
- **Supervision and launch policy.** `AgentSupervisor` decides which helpers run, their environment allowlist, the 10-second restart throttle, the 1 MiB log bound, adoption of a running daemon, and SIGTERM then SIGKILL on quit. The startup menu shows its phases ("Starting…", failures, **Retry**, **Stop waiting**; `native/MenuBar/MenuBarController.swift`).

Copied three or four times, each rule drifts. The decision: **move these rules into Go, publish their results in the wire types, and let every shell render them.**

## Decision

1. **The CLI is the only client.** Every shell reaches the backend only by spawning `agent-heavy ... --json` and `agent-remote ...`, as the macOS app does today (`native/Client/QueueClient.swift`). No shell links backend code or opens the daemon socket itself.
2. **Status words and tone in the status JSON.** Each `wire.Job` gains `statusWord` (the exact text every surface shows) and `tone` (`neutral`, `positive`, `caution`, `critical`), and `wire.Queue` gains `statusWord`, `tone`, `mark` (`idle`, `running`, `paused`, `draining`, `attention`, the [icon states](../icon-consistency.md)) and `activeText` (the count line the tray and panel show). The shells map `tone` to the token colors and `mark` to the shared mark geometry; they no longer compute either.
3. **Action state in the status JSON.** Each job gains `actions`, an object keyed by action name with `{visible, enabled, reason, confirm}`, for example `"actions": {"cancel": {"visible": true, "enabled": false, "reason": "The job already finished."}}`. `visible` says whether the shell shows the control at all, `reason` is the user-facing text for a disabled action, and `confirm` carries the confirmation title and body when the shell must ask first. The queue gains the same object for `resume`, `drain`, `undrain`, `limit` and `scheduling`, with the allowed values (`drainMinutes`, `limits`, `modes`) so no shell hard-codes the lists. The existing `canCancel`, `canReorder` and `canStart` stay for one release so an older dashboard or app keeps working, then go.
4. **Result copy from the command.** Each `--json` action command returns `message`, the sentence the shell shows after it succeeds, and a refusal carries the reason the shell shows instead.
5. **Learning, System and Scheduling copy in Go.** The learning detail publishes the controller status sentence and the merge and split rules (which members may be combined, search limits, validation messages); the learning commands return their result and refusal messages. The system reading publishes the advice word and tone. The settings reading publishes the headroom range, and saving returns its message.
6. **Setup decisions in Go.** A new `agent-heavy setup next --json` (exact name chosen in the work package) returns what the shell should do now: nothing, install with a reason, run an approved repair, wait, or ask the operator about specific issues and recoveries, using the existing preflight report. The shell keeps only presentation state: which step it is showing and whether a request is in flight.
7. **The update restart gate in Go.** A new command runs the whole gate (open the drain, prepare the restart, retry a refusal every minute, keep a lapsed drain closed) and reports progress as JSON lines. The shell starts it when its updater is ready to relaunch, shows its progress line ("Update ready: waiting for starting jobs before it restarts"), and releases the relaunch when the command reports ready. macOS calls it from the Sparkle delegate, Windows from its updater (ADR 0015), and Linux when a package upgrade replaced the binaries under a running app (ADR 0016). On Linux that upgrade replaces `agent-heavy` while the old daemon still runs, so the CLI must work against a daemon one build older at least for status, queue actions and the gate. On Linux the daemon starts workers, and `supervise` starts the `agent-heavy` helpers, from their own running image through `/proc/self/exe`, never from the path on disk (Go's `os.Executable` strips the ` (deleted)` suffix and would return the new file), so an old daemon never starts a new build's worker. `agent-remote` is a separate binary, which the build pinning below covers.
8. **Supervision in Go.** A new `agent-heavy supervise` is the one helper the app starts. It starts the daemon, the scheduler and, while enabled, the phone-access service with today's rules: the per-platform environment allowlist, private bounded logs, the restart throttle, adoption of a running daemon, and the graceful then forced stop. Its protocol with the shell:
   - **Lifeline.** The shell passes a lifeline (fd 3 on macOS and Linux, an inherited pipe handle on Windows). `supervise` refuses to start without a valid one, so it can never outlive the app. Each helper gets its own lifeline from `supervise`, so a crash or force quit of the app still ends all of them. On Windows a kill-on-close Job Object that allows breakaway holds the helpers as a second guard. A worker is created with breakaway, so under Windows' nested-job rule it leaves that job and every parent job up to the first one that forbids breakaway ([nested jobs](https://learn.microsoft.com/en-us/windows/win32/procthread/nested-jobs)); when the app was started inside a terminal's or IDE's job that forbids it, the worker stays only in that outer job. The worker then joins its own named job before it starts the command, so no grandchild escapes, and if that assignment fails the job is refused (the spec's Windows runtime work package).
   - **Status channel.** `supervise` writes JSON lines on stdout: each helper's phase (starting, running, failed with the reason, waiting to restart, waiting for jobs before stopping) and the startup states the tray shows today ("Starting…", a failure with **Retry**, **Stop waiting**).
   - **Commands.** The shell writes JSON lines on stdin: retry, stop waiting, phone access on or off at run time, and a graceful stop. The graceful stop replaces SIGTERM, which Windows does not have, on every platform.
   - **Build pinning.** `supervise` records the build it started from and refuses to restart a helper from a changed build on disk; it reports that the update gate must run instead (ADR 0016).
   - **Paths.** `supervise` resolves the state, data, configuration and socket paths once and passes them to each helper explicitly, so no helper depends on the session environment.

Agent assist stays as [ADR 0007](0007-agent-assist-through-harness-command.md) decided: no CLI command runs a harness. Go already owns the redaction and the strict parsing (`agent-heavy assist prepare` and `assist parse`, `internal/backend/assist.go`). Each shell keeps ADR 0007's run rules: an argv with an absolute executable and no shell, an empty private directory, a minimal environment, a 5-minute timeout and a 1 MiB output cap. Shared contract fixtures for prepared reports and harness outputs keep the shells' runners in step.

New fields start in `internal/wire` and regenerate the contract fixtures, per AGENTS.md. Each shell, including the dashboard, gets a fixture test that renders the words, tones and action states from those fixtures unchanged.

## What stays in each shell

- Rendering with the platform's own controls, layout and accessibility, following the [idiom map](../specs/cross-platform-desktop.md#2-idiom-map).
- OS integration: the tray icon and panel or menu, the sign-in launch, notification delivery, the updater framework and its user interface, file reveal, the clipboard, keyboard shortcuts, window management and the Dock or taskbar presence.
- Starting `agent-heavy supervise` with the lifeline and speaking its protocol, and the CLI client.
- The assist runner under ADR 0007's rules.
- Local view state: selection, scroll position, whether the inspector is open, and in-flight indicators.
- Motion, honoring each platform's reduce-motion setting.
- Platform-only pages and copy, such as the macOS Permissions page, and the Linux note that updates come from the package manager.

## Consequences

- The Windows and Linux apps start with only presentation and OS integration to write, which keeps three UI codebases affordable.
- The dashboard drops its copy of status words, action rules and learning rules and reads the same fields.
- The macOS app migrates in steps. Words, tones and action state come first and are cheap. `AgentSupervisor.swift` and `QueueUpdateGate` stay authoritative on macOS until `supervise` and the gate command have passed their own tests, and are deleted once the app uses them. AGENTS.md's description of the helpers as the app's own children is updated in the same change.
- Status JSON grows by a few fields per job. It stays one call per refresh.
- Status words become English strings chosen by Go. No shell is localized today; localization would add a locale argument to the same commands.
- The status contract and daemon socket keep the compatibility rules from ADR 0005; the boolean `can*` fields are removed only after one release.

## Considered options

- **Keep policy in each shell with shared tests.** No backend change, but four copies of every rule, and the tests only find drift after it happens.
- **A shared library per language generated from Go.** Code generation into Swift, C#, Rust and JavaScript for logic, not only types, is far more machinery than publishing the results.
- **A local HTTP API for the shells.** The phone-access server already exists, but it would add authentication and port handling to every desktop install, against decision 1.
- **`agent-heavy assist run`.** Rejected by ADR 0007: a CLI command that runs a harness lets an agent session start a run.
