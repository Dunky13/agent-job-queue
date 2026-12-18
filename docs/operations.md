# Local data and service operation

The installation uses these intentional per-user locations:

| Purpose | Location |
| --- | --- |
| App (everything runs from inside it) | `/Applications/Agent Queue.app` or `~/Applications/Agent Queue.app` |
| CLI commands (wrappers that call the app's bundled tools) | `~/.local/bin/agent-heavy`, `~/.local/bin/agent-remote` |
| Installation markers (`installation.json`, `build-info.json`), no binaries | `~/.local/share/agent-heavy/` |
| Private configuration | `~/.config/agent-heavy/` |
| Private jobs, receipts, logs and daemon state | `~/.local/state/agent-heavy/` |
| Queue processes | Children of the menu bar app (`agent-heavy daemon`, `agent-heavy scheduler`, and `agent-remote serve` when phone access is on), logging to `daemon.log`, `resources.log` and `remote/service.log` under `~/.local/state/agent-heavy/`, each bounded to 1 MiB when the process starts |
| Login item | The app's own login item, registered with Service Management (open at login) |

No executables are copied out of the app bundle, and new installs write nothing to `~/Library/LaunchAgents`. When migrating from an earlier installer-based install, setup can retire and back up the `io.went.agent-*.plist` definitions that older Go builds left there. Setup also unregisters queue, resource and phone-access registrations from earlier app versions; `Agent Queue.app/Contents/Library/LaunchAgents` still holds their definitions in the bundle so that upgrades can do this.

The dedicated Go daemon uses a private Unix socket and a durable SQLite database. The app restarts it after a failure, adopts a daemon that is already running instead of starting a second one, and the daemon's own lifetime locks refuse duplicate instances. Restart policy: the daemon and resource controller restart after any exit while the app runs; the phone-access service restarts after a failure or while its settings remain enabled, and a restart waits until 10 seconds after the previous start. The queue fails closed when its daemon, state, or process ownership cannot be verified. Do not clear a lock or kill a process to bypass an unknown owner.

After an unclean daemon restart, including quitting the app while jobs are active, automatic scheduling remains paused while owned workers and their outcomes are reconciled. Inspect `agent-heavy status`, then choose **Resume** in the app’s paused banner or use `agent-heavy resume` to resume the queue. `agent-heavy pause` holds future automatic starts without stopping active jobs; see [Queue heavy commands](usage.md#queue-heavy-commands) for what a paused queue does to `agent-heavy run`. An uncertain command attempt is never automatically replayed.

See [Phone access](phone-access.md) to set it up. `agent-remote status --json` reports the remote service. `agent-remote disable` stops it. Passwords are passed privately through the native settings form, not command-line arguments.

For an optional migration bridge, `AGENT_HEAVY_LEGACY_SLOT` selects an existing external lease directory; otherwise the queue uses its private execution lease. `AGENT_HEAVY_STATE` selects an alternative private queue state directory. It covers the state directory only: the data directory, where the installation lives, always comes from the install (macOS) or the paths record (Linux), so a state override cannot redirect which binaries the update and ownership checks trust. `AGENT_HEAVY_CONFIG` names a file whose folder holds installed plugins. Set overrides consistently for both submitters and the daemon environment.

`AGENT_HEAVY_STATE` must be an absolute, clean path on every platform. On Linux, a `/proc` mounted with `hidepid` (and no `gid=` group you belong to) makes process identity checks fail closed, because it hides processes without an error; mount `/proc` without `hidepid`, or with `gid=` naming a group of yours. On Linux the first setup (`agent-heavy setup`, which Agent Queue runs on first launch) resolves `XDG_STATE_HOME`, `XDG_DATA_HOME` and `XDG_CONFIG_HOME` once and writes them to `.local/state/agent-heavy/paths.json` under the home directory of the user's passwd entry. Every other command, the daemon and the helpers read only that record, so a terminal with another `XDG_STATE_HOME` reaches the same queue; later setups keep the record unchanged. Without a valid record (missing, a symlink, owned by another user, readable by others, or malformed) commands fail with an error that says to open Agent Queue; `setup`, `version` and help still run. The daemon socket is `/run/user/<uid>/agent-heavy/queue.sock`, found from the user ID and never from `XDG_RUNTIME_DIR`. It belongs to the recorded state directory: with `AGENT_HEAVY_STATE` pointing elsewhere, a process uses `<that state>/run/queue.sock` and is a separate queue; the directory must be owned by the user with mode 0700, and the daemon fails visibly when `/run/user/<uid>` does not exist. macOS keeps the fixed paths above and never reads the XDG variables.
