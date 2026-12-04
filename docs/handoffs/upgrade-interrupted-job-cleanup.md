# Upgrade blocked by an interrupted job's cleanup markers

## Symptoms

After a Sparkle update from build 369 to 382, the app's menu showed "Agent Queue setup: Automatic setup requires review: Cannot inspect completed queue jobs. The queue snapshot is unavailable or invalid; cleanup evidence was retained." Setup could not continue, so the queue never started.

State on the affected Mac:

- No queue daemon was running and `run/queue.sock` did not exist.
- `installation.json` was present, so the previous app supervised the daemon.
- `queue.sqlite3` held one job in phase `outcome` and every other job in phase `done`.
- That job's `receipts/<id>.json` remained, and `execution.slot` still held `agent-heavy-lease.json`, `owner` and `agent-heavy-jobs/<id>-<token>.json`.

## Root cause

The app stops its daemon when it quits. A job that was finishing when the update quit the app keeps its receipt and lease markers until the restarted daemon finishes it.

For a same-location upgrade of a supervised app, `managedOfflineDrainHolding` already skips the drain check, because only the app can start the daemon that re-adopts unfinished work. It still called `requireLegacyCleanup`, which reports those markers as pending cleanup. Preflight then asked the stopped daemon for a snapshot to list the jobs, which failed with the message above. The daemon starts only after setup, so setup could never finish.

The installer code was unchanged between builds 369 and 382. Any update that quits the app mid-job could hit this.

## Fix

When an installation record exists (`p.previous != nil`), the same-location supervised path no longer waits for cleanup markers. The restarted daemon processes `running` and `outcome` rows and runs `Cleanup`, which removes the receipt, the job marker and the lease manifest.

Without an installation record, a stopped legacy LaunchAgent still reports pending cleanup, because preflight offers `repair-service` to restart it. Removal and relocation still require completed cleanup.

## Evidence

Local Apple Silicon:

| Check | Result |
| --- | --- |
| `TestManagedAppBundleUpgradeAfterInterruptedJobCompletes` without the fix | Fails with "Cannot inspect completed queue jobs" for `running` and `outcome` |
| The same test with the fix | Passes; queue rows and markers are unchanged by setup |
| `TestManagedAppBundleRemovalRequiresCompletedCleanup` | Passes with and without the fix |
| Unconditional skip, tried first | Breaks `TestInstallerPreflightModernUpgradeRetainsActiveJobsAndOffersStoppedServiceStart` |
| `scripts/test-go-runtime.sh core-1`, `core-2`, `installer` | Pass |
| `go test -race ./internal/backend -run 'TestManaged\|TestInstaller'` after the review fixes | Pass |

An independent review found no blocking issues. Its three low-severity findings were fixed: the test now simulates the stopped daemon, removal is covered, and the comments were updated.

Not checked: the native app and Sparkle flow end to end, and the affected Mac after the fixed build is installed.

## Remaining work

1. Release a build with this fix.
2. On the affected Mac, install that build from the DMG; Sparkle refuses update checks while setup is incomplete. Then confirm that setup completes, the queue runs, and the interrupted job's receipt and slot markers are gone.
3. Relocation or removal with markers left by a stopped daemon still shows "Cannot inspect completed queue jobs". That matches the documented drain rule, but the message could name the cause more clearly.
