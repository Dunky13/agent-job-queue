---
status: superseded by ADR-0005
---

# Updates restart the app only when the queue is idle

The app runs the queue daemon as its own child, so the restart that installs an update also stops the daemon. [ADR 0001](0001-sparkle-updates-in-place.md) drained before that restart, but its drain only closes intake. A job that finished while the daemon was down kept its receipt and lease markers, and the next setup could not continue (see the setup fix in PR #116).

When the user chooses to install and relaunch, the app now restarts only when the queue is idle. Idle means the same condition `agent-heavy drain --wait` waits for: every job is done and no cleanup receipt is left. If the queue is idle, the app drains, checks again and installs. If it is busy, the app asks whether to drain and update, update when idle, or update later. Later installs at the next real quit, as before. Before the restart it always tries to drain and checks once more, so a job submitted at the last moment is not stranded. An undrain during the wait is honoured until that last step.

## Consequences

- The gated restart does not interrupt a running job or its cleanup. Install Now still restarts at once, whatever is running. Setup's rule that it never takes over a running daemon is unchanged.
- The interface update waits as long as the daemon update, which can be hours on a busy queue. "Install Now" in the menu keeps the old immediate behaviour.
- `agent-heavy idle --json` reports the idle condition once. It shares its check with `drain --wait`, so the two cannot drift apart.
- Quitting the app while jobs run still stops the daemon. A later restart recovers through the existing unclean-restart rule, which the setup fix in PR #116 keeps from blocking setup.

## Considered options

- Update the interface first and the daemon later. The relaunched app would adopt the previous daemon, running from a preserved copy, and replace it once the queue is idle or drained. This gives interface fixes at once. It needs the daemon to outlive the app, setup to accept an older running daemon, a compatibility contract between a newer app and an older daemon, and the same handling for the scheduler and phone access. It is deferred as a follow-up and would amend this decision.
- Keep draining and restarting at once. It is the simplest option, but it strands jobs that finish during the gap.
