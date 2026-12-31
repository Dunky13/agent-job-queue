# Job command in the job details

The job details of the Mac, Windows and Linux apps show the command a job runs, as submitted, for debugging. Before this, the arguments were only in the private payload, which is removed when the job starts.

## What changed

- **Record** (`internal/backend/queue_daemon.go`): submission stores `command_line` on the queue's job record, quoted for a shell and cut with an ellipsis after 4096 characters. It is not in the job description, because Learning reads descriptions and retains no raw arguments.
- **Retention** (`queue_store_transitions.go`): job rows are never deleted, so a finished job gives up its command about 200 jobs later. This bounds how long a secret typed as an argument stays, and the size of a full snapshot (32 MB limit).
- **Contract** (`internal/wire/status.go`): optional `command` per job in `status --json`. Absent for leases and for jobs submitted before this change.
- **Phone access** (`internal/remote/server.go`): removes `command` from the status it serves.
- **Apps**: a **Command** row after **Executable**, shown whole. Other rows still stop at three lines.

## Limits

- Jobs submitted before the update show "Not provided".
- The plain-text `agent-heavy status` and the dashboard do not show the command.
- A Windows or Linux app still running its old version refuses the new field until it restarts, as with any added field.

## Checks

Go runtime partitions, tooling, native Mac, dashboard unit and browser tests ran on a Mac. The Linux and Windows apps build only on their own hosts: CI is the proof there.
