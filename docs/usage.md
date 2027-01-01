# Queue and manage jobs

## Queue heavy commands

```sh
agent-heavy run --label "Build and unit tests" -- npm run build
agent-heavy -- npm run typecheck
agent-heavy -- go test -p 2 ./...
```

Commands run in their original working directory with their literal arguments and environment. The wrapper waits, streams output, and returns the command's exit status. Several repositories, worktrees, terminals, and agents share the same queue.

The app adds `agent-heavy` to `~/.local/bin`. If `agent-heavy` is not found, add that directory to your `PATH` (for zsh: `echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zshrc`, then open a new shell), or call `~/.local/bin/agent-heavy` directly, as the installed agent instructions do.

A job writes its standard output and standard error to one log, in the order it wrote them, and the wrapper streams that log to its own standard output; only the queue's own notices go to standard error. So `agent-heavy -- tool --json > out.json` also captures whatever the tool prints on standard error. To keep a machine-readable stream clean, redirect inside the job: `agent-heavy -- sh -c 'tool --json > out.json'`. One log is what `agent-heavy logs`, `agent-heavy wait`, the app and the phone view read; two separate streams could not keep their relative order.

`run` prints `job N queued` on standard error. SIGINT, SIGTERM or SIGHUP to the wrapper cancel the job, but a SIGKILL, such as an agent harness killing a tool call that timed out, leaves the job running with no reader. Do not start the command again: `agent-heavy wait N` re-attaches to a queued, running or finished job, streams its output from the start of its log and exits with the job's own status. Stopping a `wait` never cancels the job.

`run` and `wait` exit with the command's own status. Because many tools (make, grep, go vet) exit 2, `run` and `wait` report their own failures, including a command line they cannot parse, with 125; `--on-drain fail` exits 75, and an unknown or refused `--lane` keeps its documented exit 2. The admin commands (`status`, `limit`, `cancel`, `drain`, `settings`, `agents`, `install`, `lane`, `plugins` and the rest) exit 2 for a command line they cannot parse and 125 when the queue fails. `profiles` keeps exit 125 for every failure, as its JSON contract documents.

Queue resource-intensive parallel work. Small serial compilations, focused tests, source inspection, and editing can run directly. Keep persistent development servers and watch modes outside the queue and account for their memory separately. Wrap an outer batch once. An `agent-heavy run` inside a running queued job runs its command inline in the outer job's slot and returns its status, because the outer job already holds a slot; a nested `--lane` run is refused with exit 125. Jobs are noninteractive and receive EOF on stdin; pass scripts as files or arguments.

A queue you paused (`agent-heavy pause` or the app) does not block `agent-heavy run`: a new default-lane command runs outside the queue, and a caller whose job is still queued or held withdraws it (it is recorded as withdrawn) and runs the command itself, with the environment a queued job gets. Lane commands and leases still wait or are refused, because lanes protect exclusive resources. The pause the queue takes by itself after an unclean restart (a crash, or an update installed at quit) is different: nothing runs outside the queue, new commands are queued, and every caller waits until `agent-heavy resume` or `agent-heavy undrain`, so the work stays queued and learned. `agent-heavy status` and the caller say which pause it is.

For other runners, add the shared rule in [Connect your coding agents](agents.md#other-runners) to their instructions.

The Go queue daemon owns submitted jobs independently of the calling terminal. The menu bar app starts and supervises the daemon, so the queue is available while the app is running; without it, `agent-heavy` reports that the queue daemon is unavailable instead of running the command directly. While a drain is active the daemon is not needed to decide what happens: the default `wait` caller waits, `--on-drain fail` exits 75, and only the explicit `--on-drain direct` choice runs the command outside the queue (see [Drain the queue](drain.md)). Closing the window does not stop jobs. Quitting the app stops the daemon, but running job processes keep running (see below). Abruptly losing a submitter leaves its accepted job visible until it finishes or is explicitly cancelled.

The queue limits how many wrapped commands can run. A command may still create many workers or use substantial memory, so configure worker limits within your build and test tools too. There is no host memory quota, and persistent agent processes are not controlled by this queue.

## View and manage jobs

The menu-bar app provides project and branch labels, queue positions, elapsed time, results, job details, and bounded log tails. A job's details show the command as it was submitted, for running, waiting and recently finished jobs. It stays on the computer: phone access does not send it. Background checks leave unchanged content in place. Details and confirmations stay within the queue panel.

The menu-bar icon shows running and waiting jobs as two counts. Its top layer is outlined while nothing runs, solid while jobs run, cut with a pause sign while the queue is paused, dashed while a drain closes intake, and cut with an exclamation mark when the queue is unavailable or its drain file cannot be trusted. Click the menu-bar icon to open its panel: the queue's state, the Mac's memory and CPU, the running jobs and how many wait. Click a job to open it in the main window; the gear opens Settings. The panel never brings Agent Queue to the front, so the app you were using keeps focus, and clicking elsewhere or pressing Escape closes it. Right-click or Control-click the icon for **Open Agent Queue**, **Settings…** and Quit. Quit stops the queue: the app sends its queue daemon, resource controller and phone-access service SIGTERM, then SIGKILL to any that do not exit within a grace period. Running job processes are not stopped. If jobs were active, the queue comes back paused when you next open the app, as after any unclean daemon restart. Double-click the icon, or open Agent Queue from Finder, to show the main window. Its sidebar has Queue, Learning and System, and the settings groups: Agents, Phone access, About and updates, and Permissions. In Queue, Running, Waiting and Finished each list their jobs with the learned workload and project as labels; click a job to see its detail and output beside the list, and use the buttons at the end of a row, or its context menu, to run it next, start it now, pause or resume it, cancel it or open its log. Tick the checkbox of several waiting jobs to move them together with **Move to top** or **Move to end**. Agent Queue shows a Dock icon only while the main window is open.

Use the app or CLI to change future scheduling:

```sh
agent-heavy status
agent-heavy status --json
agent-heavy limit 2
agent-heavy next 17
agent-heavy next 17 21 24          # move several to the front, in the order they have
agent-heavy last 17
agent-heavy move 17 --before 12
agent-heavy move 17 --after 12
agent-heavy start 17
agent-heavy pause-job 17
agent-heavy resume-job 17
agent-heavy cancel 17
```

Every action command (`next`, `last`, `start`, `cancel`, `pause-job`, `resume-job`, `limit`, `scheduling`, `resume`, `drain`, `undrain` and `settings set`) accepts a trailing `--json`: it then prints only `{"message": "..."}`, the sentence an app shows once the action succeeded, and a refusal still fails with its reason.

Replace `17` and `12` with real job IDs. `move` places a waiting job or lease directly before or after another waiting item in the same lane and prints the moved job's new priority, as `next` and `last` do. Both must be waiting (queued or stashed) in one lane and differ; otherwise it exits 125 with the reason, and an unparseable command line exits 2. Other waiting items keep their order. The moved job takes a priority strictly between its new neighbours when one exists; otherwise the fewest neighbours shift by one, and all changes commit together. Items with equal priority run in job ID order. `next` and `last` use the same placement, so they change nothing when the job is already first or last in its lane and never fail because another item sits at the priority limit. Given several job IDs, `next` and `last` move them as one block that keeps its order, each job within its own lane, in one change; if any of them no longer waits, nothing moves. Running jobs, held leases and other lanes are never touched, but changing priorities within a lane can change how it interleaves with other lanes of equal lane priority, as `next` and `last` can. The default parallel limit is one, adjustable from one through eight. Lowering the limit lets active jobs finish and holds future jobs. **Start now** starts one selected job alongside active work without changing the limit. Cancellation targets that job's positively identified owned processes. `pause-job` stops a running job's whole process group and `resume-job` starts a paused job again (on Windows, a job that is not running cannot be paused and one that is not paused cannot be resumed); the job shows Paused meanwhile and still counts against the parallel limit. On Windows, which suspends every thread of the worker's Job Object, a job is refused, with the reason and nothing paused, if one of its processes has left the Job Object (an msys or Cygwin child can); the Mac, Windows and Linux apps have Pause and Resume on a job's row and in its menu, and the phone dashboard on the row and in the job's detail.

<details>
<summary>Start a waiting job in parallel</summary>

![Native confirmation for starting a waiting job outside the parallel limit](screenshots/mac-start-now.png)

</details>

## Plugins and lanes

Plugins add **lanes**: named queues with their own concurrency, priority and share of the parallel limit. A plugin is a declarative manifest in `~/.config/agent-heavy/plugins/<name>/plugin.json`; it runs no code inside the queue. Optional hooks are separate, time-limited processes started on queue events. Without plugins, the queue behaves exactly as before in its `default` lane.

```sh
agent-heavy plugins list
agent-heavy run --lane qa -- npm run e2e
agent-heavy lane acquire qa --owner-pid "$PPID" --label "QA session" --timeout 60
agent-heavy lane release 42 --owner-pid "$PPID"
```

A **lease** holds a lane slot without a command, for multi-step work such as driving an emulator across many agent tool calls. It ends when released, when its owner process exits, or when its optional TTL passes. See [plugins and lanes](plugins.md) for the manifest, scheduling rules, lease commands, status fields and hooks.

## Learn job costs and schedule by available resources

The app also starts and supervises a resource controller (`agent-heavy scheduler`), restarting it whenever it exits. It samples host CPU, memory pressure, available memory, swap activity and disk capacity, and measures the owned workers of running jobs. Job details show predicted memory and CPU demand, observed memory peaks, CPU-seconds, sample counts and confidence. Monitoring keeps working when the queue window or the submitting terminal closes, and runs for as long as the app does.

Both modes learn from every run. The default **Fixed** mode runs up to your parallel limit, and records the decision Adaptive would have made. **Adaptive** treats the limit as a floor: it runs exactly like Fixed up to the limit, even under memory pressure, and starts further jobs beyond it only when it is confident the Mac can take them. Choose the mode in the menu app or dashboard, or use:

```sh
agent-heavy status
agent-heavy limit 2
agent-heavy scheduling adaptive
agent-heavy scheduling fixed
```

Above the limit, Adaptive starts a job only when the queue knows it well (an exact estimate with at least five recent successful runs, or at least five recent successful runs of its sibling jobs), its peak with the usual safety margin fits the memory and CPU left after reserving every running job's predicted peak, and every running job is measured. At most one such job starts every couple of seconds, and there is no fixed ceiling. Unfamiliar jobs only run within the limit, and an unfamiliar job at the front of the queue holds back the known jobs behind it, so it takes the next free slot. If resource telemetry is unavailable or stale, Adaptive behaves like Fixed. Returning to Fixed never stops active jobs. **Start now** is an explicit override of resource admission and the parallel limit.

Adaptive keeps part of the Mac free for other apps. Set how much, from 5 to 50 percent of memory and of CPU (10 percent each by default; memory never drops below 1 GiB):

```sh
agent-heavy settings get
agent-heavy settings set headroom.memory 15
agent-heavy settings set headroom.cpu 20
```

Swapping puts a separate brake on jobs above the limit. It engages when the Mac swaps out faster than 1 MiB/s, swaps in faster than 4 MiB/s for two samples, or grows its swap by 256 MiB in a minute, and releases after 30 calm seconds. It starts engaged after the resource controller restarts, until it has watched a full minute. The brake and the headroom never hold jobs within the limit: when those jobs alone leave less than the headroom free, the status says it is running over headroom, and a lower limit helps.

Worktrees of the same repository share a logical workload family, using repository-relative task and target identity rather than checkout paths or branch names. Changed scripts, dependencies, toolchains, arguments and worker settings create variants that cautiously borrow the family's history. A new source revision alone keeps the variant; it is recorded only with the cache state as context. New worktrees can have cold caches; their timing is not assumed to match a warm checkout. For opaque commands, an optional logical name can relate comparable jobs deliberately:

```sh
AGENT_HEAVY_PROFILE=project-validation agent-heavy -- bash scripts/validate.sh
```

Use the same explicit profile only for related workloads. Their meaningful arguments and settings still distinguish variants. Do not put credentials in profile names. History stores opaque identities and numeric observations, with bounded retention; raw environment and command contents are not copied into the history database.

Open **Learning** in the app's main window or the phone navigation to inspect measured peaks, variants, confidence and recent runs. Rename profiles, share learning between similar job families, separate a family, set minimum RAM/CPU reservations, or reset obsolete measurements. Saved corrections affect future estimates without stopping active jobs. The CLI exposes the same controls through `agent-heavy profiles`; see [Inspect and correct workload learning](learning.md) for details.

Measurements are sampled estimates, not enforced CPU or memory quotas. Workers and peaks entirely between samples can be missed. Failed, cancelled, interrupted and incompletely observed runs cannot establish that a workload is cheap, while their observed peaks still raise conservative estimates. Adaptive mode does not suspend or terminate jobs, control unrelated apps, or rewrite tool flags. See [the scheduling contract](adaptive-scheduling.md) for learning, ownership and recovery details.

## Report a problem or a crash

### macOS

**Help, Report a Problem…** opens a prefilled GitHub issue form with the app version and build, macOS version and hardware model. You read and edit it before posting; sign in to GitHub to submit.

If Agent Queue quit unexpectedly, the next time its window opens it finds the newest `AgentQueue-*.ips` report it has not offered before in `~/Library/Logs/DiagnosticReports` (only reports from the last 7 days the first time) and asks "Agent Queue quit unexpectedly. Report it?". A launch that stays in the menu bar waits until you open the window. The alert shows the summary that would be shared: exception, termination, the top stack frames and a one-line signature used in the issue title. **Report…** opens the issue form with that summary and replaces the clipboard with the full redacted report, to paste into the issue. **Not Now** does nothing. A crash is offered once, whichever you choose.

The report is rebuilt from a fixed list of fields: app version and build, macOS, hardware model, exception, termination, stack frames of every thread, and the names, versions and build ids of the loaded libraries. Process and library paths, parent and responsible process names, user and session ids and the rest of the file are left out. In the free text that remains (the exception reason and thread names), your home folder becomes `~`, other user folders, volumes and temporary folders are shortened, your host name is replaced and UUIDs are removed. Nothing is sent automatically; the report leaves the Mac only if you post the issue.

### Windows

**Report a Problem…** in the notification-area icon's menu, and on About and updates, opens the prefilled GitHub issue form with the app version and build, Windows version, processor architecture and the computer's maker and model. You read and edit it before posting.

If Agent Queue crashed, the next time its window opens it asks "Agent Queue quit unexpectedly. Report it?". A start that stays in the notification area waits until you open the window, and the question waits for the setup page. **Report…** copies the full report and opens the form with a summary; if the copy fails, the app says so first. **Not Now** does nothing. A crash is offered once, and with no record of an earlier offer only crashes from the last 7 days count.

At the time of a crash the app writes `%LOCALAPPDATA%\AgentQueue\app\crash-report.jsonl`: app version and build, exception types with their result codes, and method names from the app and the platform. The report is built from that file only, so messages, file paths, arguments and job output cannot be in it. `crash.log` beside it keeps the full text and never leaves the computer through the app. A crash that ends the process without a .NET exception is not recorded.

