# One unverified job no longer stops the queue

## What happened

On 2027-01-01 at 09:17:41 (Amsterdam) an agent ran `pkill -f agent-heavy` to end its own test run. The pattern matches every process of the shared queue: `supervise`, the daemon, the scheduler, the workers and each waiting `agent-heavy run`. The app restarted the helper within a second, paused as designed, and the killed callers' jobs were cancelled (exit 130).

After Resume nothing started and finished jobs stayed on "Finishing cleanup" for over eight minutes. The worker of job 15272 was dead, but the command it had started was still running in the worker's process group. The daemon could not verify that group, and `tick` returned that error before it reached any other job. It did so every 100 ms and wrote a log line each time. The queue recovered by itself when that command ended.

## The change

- `tick` in `internal/backend/queue_daemon.go` treats a running job it cannot verify as it already treated a corrupted one: the job keeps its slot, nothing is signalled or settled, and the pass goes on to the other jobs. It settles (130 if cancelled, else 125) once the group is gone.
- The job is logged at most twice per daemon run (once for an unverified group, once for any other failed check) instead of ten times a second.
- After an update restart, a job that cannot be verified on the first pass, for a lasting or a passing reason, no longer keeps the adoption open. If its worker was lost during the update, its log no longer says so; it still reports 125.

## Evidence

`TestUnverifiedRunningRowDoesNotStopTheQueue` reproduces the state (dead worker, live child, one finished and two waiting jobs; Unix only, because its fixture has no Windows Job Object). Without the change it fails with the error the daemon logged.

## Remaining

- The fix reaches a Mac only with a build that contains it.
- An unverified job holds its slot until its group ends, and `cancel` refuses it. That is the existing fail-closed rule.
- Nothing stops a process of the same user from killing the queue by name. Agents should end jobs with `agent-heavy cancel <id>`.
