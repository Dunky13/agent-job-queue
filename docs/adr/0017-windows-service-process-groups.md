---
status: accepted
---

# A Windows service owns its children's Job Objects

The remote service (phone access) starts its gateway and API children, keeps a record of each by PID and creation time, and ends them as a group when it stops or restarts. On macOS and Linux a process group is the kernel's, and `kill(-pgid)` ends a child and everything it started. Windows has no such group. The Windows queue worker already uses a named Job Object that it joins itself ([ADR 0014](0014-shell-policy-in-go.md) and `internal/backend/process_windows.go`); the service's children needed their own form of the same idea, which this decision fixes.

## Decision

- **The group is a named Job Object the service creates and owns** (`winproc.StartGroup`). It is named by the child's PID and creation time (`winproc.WorkerJobName`), has an owner-only DACL, and holds the child and everything the child starts. Any process of the same user and session can find it by that name and prove the child is a member, which is what a restarted control process needs.
- **The child is created suspended, assigned, then resumed.** Go's `exec.Cmd` gives no hook between creating a process and letting it run, and `PROC_THREAD_ATTRIBUTE_JOB_LIST` needs `CreateProcess` called directly, which `exec.Cmd` does not allow. A suspended start puts no line of the child, and no child of its own, outside the group. `StartGroup` resumes exactly one thread that was suspended exactly once, and kills and reaps the child if any step fails.
- **Kill on job close, no breakaway.** The service's children are its own binary, which creates no process that needs to leave a group. A member that asks for `CREATE_BREAKAWAY_FROM_JOB` is refused with access denied instead of leaving unseen. The queue worker's Job Object keeps breakaway on for build tools, which is the cause of [#185](https://github.com/Dunky13/agent-job-queue/issues/185); this decision does not touch it. Kill on close ties the group's lifetime to its owner: when the service closes the handle after it has waited for the child, or dies, the kernel ends whatever is left. A named Job Object loses its name when its last handle closes even while members live, so a group without kill on close would be left running and unfindable after the service died.
- **Identity is the creation time.** `processGroupOf`, `signalProcess` and `signalProcessGroup` take the creation time the caller recorded with the PID. They open the process, compare the time, and only then act through the handle they hold, so a recycled PID reads as no such process and a live process that leads no Job Object of the service is refused with `ErrNotMember`. On Unix the extra argument is ignored, because `kill(2)` takes only a PID and the callers' own birth checks are the proof there.
- **No graceful signal.** A Windows process can be sent `CTRL_BREAK` only through a console it shares, and a service child has none of its own: the queue worker gets a hidden console and a helper process that attaches to it, which is justified for a user's commands but not for the service's own children. `SIGTERM`, `SIGINT` and `SIGHUP` therefore end the target at once, as `SIGKILL` does, and the `SIGTERM`, wait, `SIGKILL` sequences end at their first step. A signal with no Windows meaning is refused, never sent as a stronger one. The supervisor's orderly stop on Windows is its lifeline closing (`internal/lifeline`), not a signal.
- **`ownProcessGroup` is only a console process group.** It gives a short-lived probe its own `CREATE_NEW_PROCESS_GROUP`, so a `CTRL_BREAK` aimed at the caller does not reach it, as the Unix `Setpgid` does for the same probes. A child that must be signalled as a group starts with `startOwned`.

## Rejected

- **A launcher process that joins a Job Object and runs the command**, as the queue worker does. It adds a process and an exit-code relay to every command, and it cannot cover a command that is not this binary.
- **No kill on close, so a restarted service can reopen the group.** The name does not survive the service, which is the gap the queue's reopening deferral names; reopening what nothing holds is not possible, and an unfindable group is worse than an ended one.
- **Passing `CREATE_BREAKAWAY_FROM_JOB`-permitting limits to be safe with msys.** The service's children are Go programs; allowing breakaway would let a member leave the group silently.
