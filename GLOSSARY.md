# Agent Queue

Agent Queue runs heavy agent commands one at a time, or a few at a time, on one Mac so builds and test suites do not overload it. This glossary fixes the words used for its queue, its setup and its app.

## Queue

**Job**:
A unit of queued work, either a command submitted through `agent-heavy run` or a lease, owned by the queue daemon until it finishes.
_Avoid_: Task, process

**Lease**:
A job without a process, acquired with `agent-heavy lane acquire`, that holds a lane slot while an agent does multi-step work.
_Avoid_: Lock, reservation

**Lane**:
A named queue; every job and lease belongs to exactly one. The built-in lane is `default`.
_Avoid_: Channel, pool

**Parallel limit**:
The number of jobs that may run at once across the lanes that share it. Start now may exceed it. In adaptive scheduling it is the guaranteed minimum while jobs wait, and confident jobs that fit the headroom may run beyond it.
_Avoid_: Concurrency, slots

**Workload**:
A recurring kind of job that the queue learns resource use for, grouped from similar commands.
_Avoid_: Profile, job type

**Queue action**:
An operator decision on the queue, one job or several waiting jobs, such as Run next, Start now, Cancel, Resume, or changing the parallel limit or scheduling mode.
_Avoid_: Command, button, operation

## Learning and scheduling

**Workload group**:
Workloads that share learning, such as one project's Go tests. The code and API call it a profile.
_Avoid_: Profile (in user-facing copy), cluster

**Variant**:
One exact setup of a workload: its full arguments, dependency fingerprints, toolchain and environment.
_Avoid_: Version, flavour

**Run**:
The learning record of one job attempt: its peaks, duration, outcome and tags.
_Avoid_: Sample, execution

**Tag**:
A derived attribute of a workload or run, shown as a chip: project, operation, tool, parameter set or cache state.
_Avoid_: Label (a job's display name)

**Parameter set**:
The argument shape that tells sibling workloads in a group apart, such as a package path, a flag or a script name, stored without argument values. The code calls its parts features.
_Avoid_: Arguments, options

**Significant parameter**:
A feature whose runs use measurably different memory, CPU or time than the rest of the group, seen in more than one workload unless it is a cache state, or that the operator pinned as such, so estimates stop borrowing across it.
_Avoid_: Important flag

**Headroom**:
The share of memory and CPU that admission keeps free for the rest of the Mac, set by the operator.
_Avoid_: Reserve, buffer

**Swap brake**:
A hold on starting jobs beyond the parallel limit while the Mac is actively swapping.
_Avoid_: Swap limit

**Queue advice**:
A recommendation to raise, lower or keep the parallel limit, drawn from how often the queue is full, how long jobs wait, memory pressure its own jobs cause and jobs killed under pressure.
_Avoid_: Autoscaling

**Resource hog**:
An app outside the queue that uses a large share of memory or CPU while the queue lacks headroom.
_Avoid_: Culprit

**Harness**:
An agent program, such as Claude Code or Codex, that submits jobs or runs the assist command. The code calls it a runner.
_Avoid_: Model, provider

**Assist report**:
The redacted summary of learning and system state that the operator chooses to send to a harness.
_Avoid_: Telemetry, prompt

**Suggestion**:
One proposed change from a harness or from queue advice, applied only when the operator chooses it.
_Avoid_: Recommendation (for harness output), fix

**Wire type**:
The Go type in `internal/wire` that defines one API response's JSON. The Swift and dashboard schemas follow it.
_Avoid_: DTO, payload shape

**Contract fixture**:
A JSON file the Go producers generate from the wire types and the Swift, dashboard and browser tests read, so a change in shape fails a test.
_Avoid_: Mock, sample data

## Upgrades and setup

**Service**:
A background program registered with the user's login session so macOS keeps it running. Older versions registered the queue, the resource controller and phone access as services; current setup retires those and registers only the app's login item.
_Avoid_: Daemon (for every service), agent (unqualified)

**Paths record**:
On Linux, the `paths.json` file the first setup writes once. It holds the state, data and configuration directories that every later command, the daemon and the helpers read, so no path depends on the environment a process happens to see.
_Avoid_: Paths file, path config

**Drain**:
An operator-declared window, started with `agent-heavy drain`, during which new runs wait so a restart cannot strand their callers.
_Avoid_: Pause, freeze

**Drained queue**:
A queue with no unfinished jobs and no pending cleanup.
_Avoid_: Empty queue, idle queue

**Preflight**:
The read-only check setup runs before installing, reporting each issue that blocks it and the recoveries it offers.
_Avoid_: Diagnostics, health check

**Recovery**:
One operator-chosen fix for a single preflight issue, such as disabling phone access or replacing a custom callback.
_Avoid_: Repair (unqualified), fix

**Approved repair**:
The automatic sequence of recoveries setup may run without asking per step, once the operator has approved continuing.
_Avoid_: Auto-fix, self-heal

## App

**Surface**:
Any window, or the menu bar panel, that shows live queue data.
_Avoid_: View, screen, popover

**Shell**:
One platform's desktop app: Swift on macOS, WinUI on Windows, GTK on Linux. It renders what Go decides and handles the OS integration; it holds no queue policy. Not the Unix command shell, and not the `native/Shell` directory, which holds only the macOS app's app-level code.
_Avoid_: Frontend, client (the CLI client inside a shell)

**Tray**:
A shell's status icon with its quick panel or menu: the macOS menu bar, the Windows notification area or a Linux StatusNotifierItem host.
_Avoid_: System tray (unqualified), menu bar (outside macOS)

**Action state**:
Whether a queue action is shown and available for a job or the queue, why not, and whether it needs confirmation, as Go publishes it in the status JSON.
_Avoid_: Button state, permissions

**Design token**:
A named value for spacing, radius, color, motion or the mark, defined once in `design/tokens.json` and generated into every shell and the dashboard.
_Avoid_: Style constant, theme variable
