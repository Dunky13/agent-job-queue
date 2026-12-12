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

A second round asked of each tool, script, CI step and doc whether the queue, the DMG installer or the updater needs it:

| Cut | Lines removed | Grep evidence |
|---|---|---|
| `queue-tool verify-release` and `VerifyRelease` | 48 | `verify-release\|VerifyRelease` matches only the command and the function; `distribution-publish.sh` compares release bytes itself (`verify_remote_bytes`) |
| Five HTML copies of guides in `docs/` | 279 | only each other and history notes linked them; links now point at the Markdown |
| Four `docs/images/complete-installation` screenshots and `phone-queue.png` | binary | each file name matches nothing in the repository |
| `scripts/preview-screenshots.sh` | 9 | one reference, in `CONTRIBUTING.md`, which now gives the command it ran |
| `TestPrePush` step in the commit policy job | 2 | both `tooling-tests` shards run the test and `ci-required` needs them |
| `run-resume-ui-tests.sh --before-ref`, `--capture-only` and the job's full-history checkout | about 55 | `before-ref\|capture-only` matched only the runner, the test and the one CI step; the historical run asserted nothing about current code |

A third round, from a necessity audit:

| Cut | What went | Evidence |
|---|---|---|
| Direct `google/uuid` requirement | two `uuid.Parse` calls, now one pattern (`bootUUIDPattern`) | both callers also required `String()` to equal the input, so only the canonical lowercase form passed; `input_identity_test.go` covers it. The module stays indirect |
| Direct `x/term` requirement | one `term.IsTerminal` call, now a termios ioctl from `x/sys` | the only use; tests cover a file, a pipe and a pseudo-terminal. The module stays indirect |
| The 20 HTML copies of handoffs | every remaining committed file under `docs/**/*.html` | `internal/pages` and `site/` publish none, the app and README link none; only handoffs linked them, and each Markdown twin holds the same text. All 25 committed HTML files are now gone, none kept |

`Drain(path, offset)` is now `readLogFrom`, so it no longer reads as part of the queue drain.

## Size

`git diff --shortstat <base>`: 82 files changed. Outside `docs/`: 34 files, 207 insertions, 224 deletions, of which the new em dash check and tests account for most insertions.

## Recommended removals

Larger, riskier or the owner's call, so none of these were made.

| Candidate | What goes | Evidence and risk |
|---|---|---|
| `aws-sdk-go-v2` in the notary client | 12 of `queue-tool`'s 29 modules | used for one `PutObject` (`notaryapi/submit.go`). The whole client (1008 lines, 1955 test lines, plus `go-jose`) exists because `notarytool submit` crashed (`notary-api-recovery.md`). Retry `notarytool` on a current Xcode; do not hand-write request signing |
| Go test sharding | `test-go-runtime.sh` (204), `backend-test-weights.tsv` (722), `test-go-tooling.sh` (48), their tests (755) | exists to fit a 12-minute budget. Re-measure once Caddy is gone |
| Intel tooling shards | two CI jobs per run | every release job in `distribution*.yml` runs on Apple Silicon; check `ci-required` expectations in `workflow_test.go` first |
| Recovery schedule | `distribution-recovery.yml` cron, every 15 minutes (96 runs a day) | it also runs after each distribution run; a slow notarization still needs some schedule, so hourly is the smaller step |
| `scripts/configure-repository.sh`, `repository/main-protection.json` | 43 lines | nothing references them; they are the only record of branch protection |
| `native/install.sh` | 14 lines | nothing references it; it replaces the installed app without draining. It is named like the installer, which is never cut |
| `scripts/generate-readme-art.py` | 110 lines of Python | keep the three SVGs; loses regeneration |
| Native screenshot capture | `capture-native-screenshots.sh`, `shift-fixture` (56 lines), `native-fixture.json` | regenerates three doc images; decide when the UI rewrite lands |
| Six screenshots only old handoffs link | `adaptive-*.png`, `app-updates.png`, `mac-learning.png`, `phone-learning.png` | would break links in `pr-6.md` and `pr-7.md` |
| `docs/specs/sparkle-updates.md`, `docs/learning-grouping.md` | a shipped spec and an unlinked note | `updates.md` and `learning.md` cover current behaviour; merge with the learning work |
| Legacy Pueue migration | the `pueue` paths in `install.go`, `install_preflight.go`, `drain.go`, `execution.go` and `common.go` | the queue moved to Go on 2026-10-20; retire after declaring the oldest version an upgrade may start from. Untouched here |
| Notarization tooling | 2820 lines in `scripts/macos-*`, `scripts/distribution-*`, `with-apple-signing.sh` and the `notarization-stage` action, plus `internal/notaryapi` | release-only, and tied to the `notarytool` question in the first row. Untouched here |

## Left on purpose

- The dead `if changed` branch in `SetSchedulingMode` (`scheduler.go`): scheduler pull request.
- The em dash placeholders in `remote/static/app.js` and `index.html`: dashboard pull request. `check-source` exempts exactly those two strings in those two files; delete `emDashPlaceholders` in `internal/tooling/tooling.go` with them.
- The unused second result of `queueDaemon.lane`: most callers are in the dispatch path the scheduler pull request rewrites.
- `unparam` findings in `queue_handover.go`: legacy handover finishing code is never cut.
- Functions only tests call (`Run`, `RunInLane`, `runArguments`, `PersistedLimit`, `ValidateQueueState`, `decodeQueueHandoverStatus`): existing tests drive behaviour through them.
- Test-only or unused code in the scheduler, learning store and `internal/remote` (`ResourceDecision`, `SchedulingPermit`, `ProfileOperations`, `ProfileStore.Catalog`, `Prediction`, `Observe`, `Match`, `controller.configure`): owned by those pull requests.
- The `check` methods in the three UI suites: they also record each result for their reports.
- The Markdown handoffs: the record stays. `README.md` in this directory now indexes them.

## Validation

See the pull request body for the batch on the final commit.
