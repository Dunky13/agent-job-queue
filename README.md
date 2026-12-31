<p align="center">
  <img src="docs/images/readme/hero.svg" width="100%" alt="Agent Queue. Agents think in parallel, builds take turns. A timeline shows four agents working at once while their heavy jobs take turns in two slots.">
</p>

<p align="center">
  <a href="https://dunky13.github.io/agent-job-queue/"><img src="docs/images/readme/download.svg" height="48" alt="Download for macOS"></a>
  &nbsp;
  <a href="#guides"><img src="docs/images/readme/guides.svg" height="48" alt="Read the guides"></a>
</p>

<p align="center">
  <a href="https://github.com/Dunky13/agent-job-queue/actions/workflows/ci.yml"><img src="https://github.com/Dunky13/agent-job-queue/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/Dunky13/agent-job-queue/actions/workflows/distribution.yml"><img src="https://github.com/Dunky13/agent-job-queue/actions/workflows/distribution.yml/badge.svg" alt="Distribution"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="License: MIT"></a>
</p>

Run many coding agents on one Mac without their builds fighting over it. Agents keep reading, reasoning and editing together; builds, test suites, type checks and other expensive commands wait for one of a few shared slots. The macOS menu-bar app shows what is running, what is waiting, and which project and branch each job belongs to.

<table>
<tr>
<td width="33%" valign="top"><b>One queue for everything</b><br>Every repository, worktree, terminal and agent shares it.</td>
<td width="33%" valign="top"><b>Nothing to babysit</b><br>The app sets itself up, runs the queue and updates itself.</td>
<td width="33%" valign="top"><b>Smarter over time</b><br>It learns what each job costs and can start jobs when they fit.</td>
</tr>
</table>

<p align="center">
  <a href="docs/screenshots/mac-queue.png"><img src="docs/screenshots/mac-queue.png" width="440" alt="Mac queue showing running and waiting jobs, project labels, and the parallel job limit"></a>
</p>

The screenshot uses sample jobs and comes from a test build whose stand-in backend runs no queue command.

## Install

1. Use macOS 15 or later on an Apple Silicon or Intel Mac.
2. Download `Agent-Queue-<version>-universal.dmg` (or the ZIP) from the [homepage](https://dunky13.github.io/agent-job-queue/) or the [Releases](https://github.com/Dunky13/agent-job-queue/releases) page.
3. Open the DMG and drag **Agent Queue** onto **Applications**, then open it. It sets itself up silently and appears in the menu bar.

Xcode, Go, Python, Pueue and Caddy are not required, and setup never uses `sudo`. Releases are signed and notarized, and **Check for Updates…** installs new versions in place. Upgrading from the old installer, removing the app, Homebrew and Gatekeeper are covered in [Install, upgrade and remove](docs/install.md).

Installs from before the Go rewrite (the Python and Pueue versions) cannot be upgraded. [Remove the old install](docs/install.md#remove-a-pre-go-install), then install from the DMG.

## Connect your coding agents

Open **Agent integration** from the queue's gear menu, select **Codex** and/or **Claude Code**, review the instructions and choose **Save instructions**. Start new agent sessions afterward. From a terminal:

```sh
agent-heavy agents install --runner codex
agent-heavy agents install --runner claude
```

Your existing instructions are kept and backed up. See [Connect your coding agents](docs/agents.md) for file locations, removal and a rule for other runners.

## Queue heavy commands

```sh
agent-heavy run --label "Build and unit tests" -- npm run build
agent-heavy -- go test -p 2 ./...
```

`agent-heavy` waits for a slot, streams the output and returns the command's exit status. It prints the job ID on standard error; if the caller is killed, `agent-heavy wait JOB_ID` re-attaches. Queue builds and broad test suites; run small focused checks directly. The app installs `agent-heavy` in `~/.local/bin`; add that directory to your `PATH` or call `~/.local/bin/agent-heavy`. See [Queue and manage jobs](docs/usage.md) for output streams, what a paused queue does and what happens when the app quits.

## Manage jobs

```sh
agent-heavy status               # what runs and what waits
agent-heavy limit 2              # run up to two jobs at once (1 to 8)
agent-heavy next 17              # move job 17 to the front of its lane (or several: next 17 21)
agent-heavy move 17 --before 12  # place job 17 just ahead of waiting job 12 (or --after)
agent-heavy start 17             # start job 17 now, beyond the limit
agent-heavy pause-job 17         # stop job 17's processes until resume-job 17
agent-heavy cancel 17
```

The menu-bar app has the same controls: **Run next**, **Move to end**, **Start now…**, **Pause job**, **Resume job** and **Cancel job…** on each job, and the **Parallel job limit** at the top. See [View and manage jobs](docs/usage.md#view-and-manage-jobs).

## Guides

- **[Install, upgrade and remove](docs/install.md):** upgrades, the old installer, removal, Homebrew, signing and Gatekeeper.
- **[Queue and manage jobs](docs/usage.md):** queue behaviour, the menu-bar icon and app controls.
- **[Drain the queue](docs/drain.md):** close intake so the queue can empty, for example before a restart.
- **[Plugins and lanes](docs/plugins.md):** named queues with their own limits, and leases for emulators.
- **[Learned costs](docs/usage.md#learn-job-costs-and-schedule-by-available-resources):** measured CPU and memory per workload, [workload learning](docs/learning.md) and [adaptive scheduling](docs/adaptive-scheduling.md).
- **[Updates](docs/updates.md)** and **[operations](docs/operations.md):** where data lives and how the queue processes run.

## Development

See [CONTRIBUTING.md](CONTRIBUTING.md) for local commands, CI and branch protection, and [Apple signing and notarization](docs/apple-signing.md) for releases.

## License

[MIT](LICENSE). See [third-party notices](THIRD-PARTY-NOTICES.md) for bundled Go modules, Zod, and separately installed dependencies.
