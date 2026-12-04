# Update restarts only when the queue is idle

## Symptoms and goal

Choosing Install and Relaunch ran `agent-heavy drain --for 4h`, which only closes intake, and then called Sparkle's install block at once. Sparkle quit the app, which stopped the supervised queue daemon in the middle of a job. Jobs that finished during that gap were left half-done.

The goal is that the app restarts for an update only when the queue is idle. Idle is the condition `waitDrained` already used: every task is Done and the receipts directory is empty or missing.

## Design

- `internal/backend/drain.go`: `readQueueIdle` holds the shared check. `waitDrained` and the new `agent-heavy idle --json` both call it, so the definition cannot drift. `waitDrained` keeps its messages and behaviour.
- `agent-heavy idle --json` checks once and prints `{"idle":bool,"unfinished":N,"cleanupPending":N}` with exit 0. Errors exit 125 with nothing on stdout. It is listed in the usage text and the README drain section.
- `QueueClient.Command.idle` is a discardable read with an 8 second budget. The fixture backend answers it.
- `QueueUpdateGate` (`native/AgentUpdates.swift`) replaces `drainThenInstall`. Idle: begin the drain, check again, install; if busy after the drain, wait in drain mode. Busy: an alert offers Drain and Update, Update When Idle and Later. Later keeps the block held in a deferred state (menu line "Update ready: installs when you quit Agent Queue" and **Install Update…**, which runs the gate again; the panel and menu Install Update item routes there too instead of `checkForUpdates`). Every drain begin runs in one serialised unstructured task, so Install Now during an in-flight begin cannot lose the marker, and in drain mode begin runs before each poll so a lapsed drain closes again. Waiting polls every 10 seconds, begins the drain when idle, checks again and installs. A failed check counts as not idle. Only one gate is active, and the install block runs at most once.
- The status menu shows the waiting line and an Install Now item through `QueueUpdateStore.waitingToInstall`.

## Sparkle and Later

Sparkle 2.10.1 calls the postpone delegate once per installer session (`_postponedOnce`, `Sparkle/SPUInstallerDriver.m`). The block only resumes stage 2. By then the installer tool has prepared the update and listens for the host app to terminate, and on termination it installs without the block (`Autoupdate/AppInstaller.m`, `finishInstallationAfterHostTermination`). So Later installs at the next real quit, without relaunching. This was read from source, not run. Because Sparkle will not ask again, the gate keeps the block itself and offers Install Update… to re-run the flow. Sparkle's "Install and Relaunch" button is spent after one click (`installAndRestart:` clears its handler in `SPUStandardUserDriver.m`), and its window cannot be closed, so the gate dismisses that window when it starts waiting. Sparkle runs one session at a time, so a new postponed relaunch replaces the held block, and a session that ends while held (`didFinishUpdateCycleFor`) drops the block and releases the flow's drain. While the session stays open, Sparkle's check button stays disabled.

## Evidence

| Check | Result |
| --- | --- |
| `gofmt -l internal`, `go vet ./internal/backend` | clean |
| `go test -race -p 2 ./internal/backend -run 'TestRealDaemonIdle\|TestDrain\|TestStatusContract\|TestRealDaemonDrainWait'` | pass; the idle test covers idle, an unfinished job, a Done job with a retained receipt, a bad argument and a stopped daemon |
| `gofmt`, `go vet`, `scripts/test-go-runtime.sh core-1`, `core-2`, `installer` through `agent-heavy run` (job 8438) | all pass |
| `bash scripts/test-native.sh` through `agent-heavy run` (job 8459) | exit 0, no FAIL lines; includes the gate tests for replaced and ended sessions, a lapsed drain and an undrain while waiting |

## Not checked

- A real Sparkle update from one build to the next, and the Later-then-quit install, which was read from source only.
- The alert and the menu items on screen. The tests inject the alert choice and do not open a window.
- The menu-bar UI tests, which need a graphical session.
- Intel hardware.
- The dismissed Sparkle window, and a session that aborts while held, on screen.
