# `TestRealDaemonWorkerSurvivesInterruptsWhilePublishing` missed its start deadline once (cause unproven)

## Symptom

Hosted CI run 50150137068, job 154645386636 (`macos-15-intel`, backend shard 1/3, race), the first test of the shard on a docs-only PR: `acceptance_test.go:366: isolated queue condition did not become true before deadline`, empty private daemon output, FAIL after 9.03s. The job's worker never wrote the `worker` file within 8s. Other `TestRealDaemon*` tests in the same job ran in 0.2 to 8s, so the runner was not uniformly slow.

## What was ruled out

- Not the cancel race in `cancel-ownership-race.md`: that failure reports exit 125 instead of 7, after the worker started. Here the worker file never appeared.
- Not reproduced on arm64 with `-race`: 40 sequential runs under 24 CPU hogs, then 150 runs (6 parallel, 24 hogs) with the new diagnostics. A probe measured fixture start at 31-52ms and launch to worker file at 317-483ms under the same load, so the 8s wait is about 20 times the observed time.
- An amd64 build under Rosetta hung at process start (state U), which says nothing about the queue.

## Hypotheses, not confirmed

- The worker execs `ps` twice and `sysctl` twice before the command (`identityCommand`, 5s timeout, fail-closed to exit 125). A cold first exec on a fresh hosted VM could exceed that. A worker that fails there logs only to the job log, which the old wait never read.
- The first test follows a 23s cold race build on the same runner.

## Change

The wait for the worker file now uses `untilClientRuns`. If the client ends first it fails at once, and any deadline failure includes the client's output and every job log. A recurrence therefore names its cause (a 125 with the worker's message, or a live job that never started). No deadline, retry or check changed.

## Next

If it recurs, read the `logs=` part of the failure. A `Cannot establish process identity` line confirms the cold `ps`/`sysctl` hypothesis; the fix then belongs in `identityCommand`'s 5s bound or in how a first worker start is retried, in production code.
