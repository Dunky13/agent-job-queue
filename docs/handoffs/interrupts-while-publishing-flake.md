# `TestRealDaemonWorkerSurvivesInterruptsWhilePublishing` missed its start deadline (daemon lock held across sysctl)

## Symptom

Hosted CI run 50150137068, job 154645386636 (`macos-15-intel`, backend shard 1/3, race), the first test of the shard on a docs-only PR: `acceptance_test.go:366: isolated queue condition did not become true before deadline`, empty private daemon output, FAIL after 9.03s. The job's worker never wrote the `worker` file within 8s. The client streams the job log and exits 125 when its job fails, so a worker that failed to start would also have ended the client; the old wait did not look at either. Other `TestRealDaemon*` tests in the same job ran in 0.2 to 8s, so the runner was not uniformly slow.

## Fixed cause (read from code, not observed)

`checkLeaseOwners` runs every second (`leaseOwnerCheckInterval`). It took `d.mu` and ran `d.bootIdentity()`, an exec of `sysctl` bounded by 5s plus the 1s `WaitDelay`, before it knew whether any lease existed. Every request and the 100ms tick need `d.mu`, so a slow first `sysctl` on a cold VM stalled submission and worker launch. A failure left the cache empty and was dropped when no lease existed, so it repeated every second under the lock and logged nothing. The first check lands about a second after start, when the test client submits.

Now:

- No command runs under `d.mu` on this path. `checkLeaseOwners` reads the job list under the lock and returns early when no lease has an owner.
- Boot identity is resolved by `resolveBoot` outside the lock: once before serving, and again from the one-second loop only while it is unknown. Only a success is cached, because the boot cannot change within a daemon process.
- Fail-closed is unchanged: `knownBoot` (used under `d.mu` by `leaseOwner`) never runs a command and refuses when the identity is unknown, so no lease decision is made without it.

## Not changed, still under `d.mu`

These also run `ps` while holding the lock, but only on rare paths, and lifting them means restructuring cancel and restart adoption:

- `leaseOwner` runs `leaseProcessSnapshot` (one `ps`) for each lease request that names an owner pid.
- `queueDaemon.signal` calls `VerifyGroupIdentity` on a cancel.
- `tick` calls `VerifyGroupIdentity` for an adopted running row after a restart.

## Remaining hypothesis

The worker execs `ps` twice and `sysctl` twice before its command (`identityCommand`, 5s plus 1s `WaitDelay`, fail-closed to exit 125). If a cold first exec on a fresh VM exceeds that, the worker exits 125 and the client exits 125. This is unconfirmed. Nothing here proposes raising the bound or retrying.

## Diagnostics

On any failure the fixture now records, before cleanup: the processes descended from the daemon and the clients, the jobs' states and store phases. It then SIGQUITs the daemon and live clients, so goroutine stacks reach `daemon.log` and client stderr, and kills the workers the daemon started. It prints the tail of `daemon.log` (20000 bytes), the tail of each job log, each client's output, and any read error. This covers every wait in the file. A live job that never started is a symptom to explain from those stacks, not a cause.

## Validation

- `TestSlowBootIdentityDoesNotBlockRequests`: a stubbed `sysctl` blocks while a request is served; no command runs with no lease; a failure is not cached and is retried; a lease needing an unknown boot is refused.
- Not reproduced: the original failure did not recur in 40 sequential and 150 parallel runs (6 at a time, 24 CPU hogs, arm64, `-race`). The fix is argued from the code and the new test, not shown to remove the hosted failure.
- `go test -race -p 2 -parallel 2` over `Lease|RealDaemon|Drain|Hooks|SlowBoot|Lane` in `internal/backend`: passed (165 s). `gofmt -l` and `go vet`: clean.
- `scripts/validate.sh` stopped at the Go vulnerability scan: the local Go 1.27.4 standard library has six known advisories fixed in 1.27.5 (unrelated to this change), so the steps after it did not run locally. Hosted CI is the evidence for those.
