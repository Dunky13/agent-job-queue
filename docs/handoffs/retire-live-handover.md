# Retire finishing a live handover

## Result

The live handover machinery that PR #67 kept for resuming older journals is removed ([ADR 0012](../adr/0012-retire-live-handover-resume.md)). About 2,200 lines of code and 3,500 lines of tests go, with the `installer` runtime partition, the slowest CI job.

## Evidence it was dead

- Begin: only builds 150 to 212 (`2c1bac6` through `7b4b27c`, 2026-10-27 to 2026-11-02) could start one. Build 220 (`0f23ec1`, #67) removed starting, `handover-capabilities` and the `handover-status` operation.
- Resume needs the exact target executable, also one of those builds. Each app launch since build 220 runs setup, which already finished or refused such a journal. A released receipt from an earlier boot could not be finished by any build ([retire-handover-begin.md](retire-handover-begin.md), follow-up 1).
- Entry points traced: installer (`managedDrain`, `execute`, preflight), daemon start and socket operations, `run` callers and workers, lanes, relocation. No caller in `native/`, `remote/`, `scripts/` or the workflows other than the removed partition and packaged test. `deadcode` on `./cmd/...` reports no new unreachable function after the removal.

## Removed

- `install_live_upgrade.go`, `install_runtime_generations*.go` and the handover half of `queue_handover.go`, with their tests.
- Daemon receipt adoption, the handover freeze and release, `prepare-handover`, `commit-handover` and `cancel-handover`, the `handover-busy` error code and the submission caller identity.
- Caller and worker follow paths that read the receipt during an outage. An outage now ends only by the daemon answering, the bound, or a drain, as before for every non-handover case.
- The non-supervised `managedActivate` and `managedVerifyRegistrations` branches, `managedReadiness` and `withLoginItem`, reachable only by resuming.
- The relocation wait for retained runtimes (`errInstallRelocationWaiting`).
- The `installer` scope in `scripts/test-go-runtime.sh`, CI and `validate.sh`; `TestInstallerPackagedLiveResume`; stale weights.

## Kept, and why

| Code | Reason |
|---|---|
| `queueDaemonIdentity`, `queueProcessSnapshot` (renamed from the handover names, in `queue_identity.go`) | The ADR 0005 update-restart marker binds the daemon's boot, PID and birth with them. |
| `queueReadOnlyStore` | `queueStoredOutcome` reads a finished job without migrating the store. |
| `VerifyGroupIdentity`, census, lifeline, lifetime locks, ownership checks | Untouched. Update re-adopt and crash recovery depend on them. |
| Refusal of `handover-status`, `prepare-handover`, `commit-handover` and `cancel-handover` as "Unknown queue operation" | An older installer reads it as "use the drained path". Without it they would fail with "Invalid queue job ID". |
| Pending installations and `finish-pending-installation` | Still used by interrupted setups that have nothing to do with handover. |

No stale-state reader was kept: leftover journals and receipts are ignored, and the daemon runs ordinary crash recovery. Leftover runtime generations are documented for manual removal in [upgrade recovery](../upgrade-recovery.md#leftovers-of-a-live-handover).

## Validation

Recorded in the PR description, pinned to its head.

## Next steps

1. Push, open the PR and run hosted CI. The workflow test pins the four-scope matrix and the notarized job's cache key.
2. The notarized job now restores the `core-1` cache instead of the removed `installer` cache; confirm the next distribution run stays within budget.
