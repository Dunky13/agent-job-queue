# Cut pass

## Goal and scope

PR 1b of the learning and adaptive redesign (spec sections 12 and 13): a bounded cut pass, a web lint glob, an em dash check in `check-source` and shared Swift test support. The base is the update re-adopt branch (PR 2). No behaviour or user-visible name changes.

Other pull requests were rewriting the scheduler, the learning store and CLI, the wire types, the runner registry, the update code, the native views, the dashboard and `internal/remote` at the same time, so this one leaves them alone. That is narrower than spec section 12.2.

## Cuts

Greps ran at the base commit over `internal cmd scripts native remote site .github packaging`.

| Cut | Lines removed | Grep evidence |
|---|---|---|
| `Follow` (`execution.go`) | 3 | `\bFollow\(` matches only the definition |
| `Execute` (`execution.go`) | 3 | `\bExecute\(` matches only the definition |
| `queueDaemon.laneList` (`queue_lanes.go`) | 8 | `laneList` matches only the definition; `sortedLanes` keeps its four other callers |
| `checkLive` parameter `wantLatest` (`pages/site.go`) | 0 | the one caller passed it and the body never read it |
| `--sage` token (`site/style.css`) | 0 | `--sage` matches only the declaration |
| `DrainFixture.clearDrain` (`UpdateTests.swift`) | 2 | `clearDrain` matches only the definition |
| Eight identical suite `check` helpers into `tests/TestSupport.swift` | about 33 net | `func check\(_` matched 11 definitions; 8 only printed and threw |

`Drain(path, offset)` is now `readLogFrom`, so it no longer reads as part of the queue drain.

## Size

`git diff --shortstat <base> -- . ':!docs'`: 22 files changed, 80 insertions, 80 deletions. Line count of the code under the backend, tooling, pages, notaryapi, site, census, lifeline, `cmd`, `scripts`, `site` and Swift test directories: 87070 before, 87070 after. The cuts remove about as much as the em dash check and its test add.

`deadcode`, staticcheck `U1000` and `unparam` found nothing to cut in the installer, tooling, notary, census or lifeline code.

## Left on purpose

- The dead `if changed` branch in `SetSchedulingMode` (`scheduler.go`): scheduler pull request.
- The em dash placeholders in `remote/static/app.js` and `index.html`: dashboard pull request. `check-source` exempts exactly those two strings in those two files; delete `emDashPlaceholders` in `internal/tooling/tooling.go` with them.
- The unused second result of `queueDaemon.lane`: most callers are in the dispatch path the scheduler pull request rewrites.
- `unparam` findings in `queue_handover.go`: legacy handover finishing code is never cut.
- Functions only tests call (`Run`, `RunInLane`, `runArguments`, `PersistedLimit`, `ValidateQueueState`, `decodeQueueHandoverStatus`): existing tests drive behaviour through them.
- Test-only or unused code in the scheduler, learning store and `internal/remote` (`ResourceDecision`, `SchedulingPermit`, `ProfileOperations`, `ProfileStore.Catalog`, `Prediction`, `Observe`, `Match`, `controller.configure`): owned by those pull requests.
- The `check` methods in the three UI suites: they also record each result for their reports.
- Handoffs and their HTML copies: the record stays. `README.md` in this directory now indexes them.

## Validation

See the pull request body for the batch on the final commit.
