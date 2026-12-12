# Cut pass

## Goal and scope

PR 1b of the learning and adaptive redesign (spec sections 12 and 13): a bounded cut pass, a web lint glob, an em dash check in `check-source` and shared Swift test support. The stack was reordered to 1a, then 2, then 1b and 3a in parallel, so this branch sits on PR 2 (`dunky13/update-readopt`, base commit `0b19440`). The one visible change is the dashboard's placeholder text: a missing value reads "Not available" and the counts show "…" until the first load.

Other pull requests were rewriting the scheduler, the learning store and CLI, the wire types, the runner registry, the update code, the native views, the dashboard and `internal/remote` at the same time, so apart from those placeholders this one leaves them alone. That is narrower than spec section 12.2.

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

A fourth round, from the independent review:

| Cut | What went | Evidence |
|---|---|---|
| `Run`, `RunInLane` (`execution.go`), `runArguments` (`cli.go`), `PersistedLimit` (`inspection.go`), `ValidateQueueState` (`queue_store.go`) | test-only wrappers; their tests now call `RunInLaneOnDrain`, `runLaneArguments` and `openQueueStore` | a word grep for each matched only the definition, its doc comment and tests |
| `native/install.sh` | 14 lines | `install\.sh` matched nothing but this handoff; it replaced the installed app without draining |
| `emDashPlaceholders` exemption and its four test cases | the dashboard no longer uses em dashes | `check-source` passes with no exemption |

`google/uuid` and `x/term` are only dropped as direct requirements. Both are still in `go.mod` as indirect ones. After the separate Caddy removal merges, `go mod tidy` should drop `x/term`, which only Caddy's dependency tree imports. It will keep `google/uuid`, which `modernc.org/libc` (the SQLite driver) also imports.

`Drain(path, offset)` is now `readLogFrom`, so it no longer reads as part of the queue drain.

## LoC before -> after

Measured against `0b19440`, not counting this file.

| Area | Lines before -> after | `git diff --shortstat` |
|---|---|---|
| Code, scripts and CI (`':!docs' ':!*.md'`; line count skips vendored files) | 106871 -> 106793 | 43 files changed, 213 insertions(+), 290 deletions(-) |
| Docs (`docs '*.md'`) | 10316 -> 9371 | 50 files changed, 111 insertions(+), 1064 deletions(-) |

## Recommended removals

Larger, riskier or the owner's call, so none of these were made.

| Candidate | What goes | Evidence and risk | Owner | Next step |
|---|---|---|---|---|
| `aws-sdk-go-v2` in the notary client | 12 of `queue-tool`'s 29 modules | used for one `PutObject` (`notaryapi/submit.go`). The whole client (1008 lines, 1955 test lines, plus `go-jose`) exists because `notarytool submit` crashed (`notary-api-recovery.md`). Retry `notarytool` on a current Xcode; do not hand-write request signing | owner decision | try `xcrun notarytool submit` on a current Xcode in a throwaway run |
| Go test sharding | `test-go-runtime.sh` (204), `backend-test-weights.tsv` (722), `test-go-tooling.sh` (48), their tests (755) | exists to fit a 12-minute budget. Re-measure once Caddy is gone | owner decision | time each partition after the Caddy removal merges |
| Intel tooling shards | two CI jobs per run | every release job in `distribution*.yml` runs on Apple Silicon; check `ci-required` expectations in `workflow_test.go` first | owner decision | decide whether release tooling must pass on Intel |
| Recovery schedule | `distribution-recovery.yml` cron, every 15 minutes (96 runs a day) | it also runs after each distribution run; a slow notarization still needs some schedule, so hourly is the smaller step | owner decision | change the cron to hourly if a slower retry is acceptable |
| `scripts/configure-repository.sh`, `repository/main-protection.json` | 43 lines | nothing references them; they are the only record of branch protection | owner decision | say whether branch protection is kept as code |
| `scripts/generate-readme-art.py` | 110 lines of Python | keep the three SVGs; loses regeneration | owner decision | say whether the README art will change again |
| Native screenshot capture | `capture-native-screenshots.sh`, `shift-fixture` (56 lines), `native-fixture.json` | regenerates three doc images; decide when the UI rewrite lands | owner decision | revisit when PR 5a lands |
| Six screenshots only old handoffs link | `adaptive-*.png`, `app-updates.png`, `mac-learning.png`, `phone-learning.png` | would break links in `pr-6.md` and `pr-7.md` | owner decision | say whether old handoffs need their images |
| `docs/specs/sparkle-updates.md`, `docs/learning-grouping.md` | a shipped spec and an unlinked note | `updates.md` and `learning.md` cover current behaviour; merge with the learning work | owner decision | fold the learning note into `learning.md` in PR 3b, then delete both |
| Legacy Pueue migration | the `pueue` paths in `install.go`, `install_preflight.go`, `drain.go`, `execution.go` and `common.go` | the queue moved to Go on 2026-10-20; retire after declaring the oldest version an upgrade may start from. Untouched here | owner decision | name the oldest version an upgrade may start from |
| Notarization tooling | 2820 lines in `scripts/macos-*`, `scripts/distribution-*`, `with-apple-signing.sh` and the `notarization-stage` action, plus `internal/notaryapi` | release-only, and tied to the `notarytool` question in the first row. Untouched here | owner decision | decide after the `notarytool` trial |

## Left on purpose

- The dead `if changed` branch in `SetSchedulingMode` (`scheduler.go`): scheduler pull request.
- The unused second result of `queueDaemon.lane`: most callers are in the dispatch path the scheduler pull request rewrites.
- `unparam` findings in `queue_handover.go`: legacy handover finishing code is never cut.
- `decodeQueueHandoverStatus`, which only tests call: it belongs to the legacy handover finishing code.
- Test-only or unused code in the scheduler, learning store and `internal/remote` (`ResourceDecision`, `SchedulingPermit`, `ProfileOperations`, `ProfileStore.Catalog`, `Prediction`, `Observe`, `Match`, `controller.configure`): owned by those pull requests.
- The `check` methods in the three UI suites: they also record each result for their reports.
- The Markdown handoffs: the record stays. `README.md` in this directory now indexes them.

## Comment strip

Spec 12.1 step 4 is done. Comments this branch adds were checked against the Teifi comment-stripper bar: one restating comment was removed from `TestSupport.swift`; the ones kept say why boot UUIDs must be lowercase, why binary files skip the em dash check, and what `RunInLaneOnDrain` accepts. The full batch ran after it.

## PR notes

- `TestPrePush` now runs only in the macOS tooling shards, no longer in the Linux commit policy job.
- The dashboard text changed, so the pull request needs before and after screenshots of the job detail and the summary counts.
- `google/uuid` and `x/term` stay as indirect requirements, as described above.

## Validation

Batch on `5bd8a64` through `agent-heavy`. Only this file changed afterwards. The local Go is a Nix 1.27.4 build without a `LICENSE` file, which `build-app` bundles, so the last four steps were run again with `GOTOOLCHAIN=go1.26.11`, the `go.mod` version CI uses.

| Step | Result | Seconds |
|---|---|---|
| lint (includes `check-source`, vet, ShellCheck, actionlint) | PASS | 9 |
| go core-1 | PASS | 229 |
| go core-2 | PASS | 229 |
| go https | PASS | 66 |
| go installer | PASS | 85 |
| go tooling 1 | PASS | 205 |
| go tooling 2 | PASS | 193 |
| Linux queue-preview | PASS | 5 |
| Linux queue-tool | PASS | 3 |
| build-go | PASS | 20 |
| test:web | PASS | 1 |
| test:browser | PASS | 19 |
| test-native | PASS | 119 |
| resume UI | PASS | 15 |
| bootstrap UI | PASS | 26 |
| menu bar UI, compile only | PASS | 14 |
| screenshot app, compile only | PASS | 13 |
| govulncheck, Go 1.27.4 / 1.26.11 | FAIL / FAIL | 36 / 49 |
| build-app, Go 1.27.4 / 1.26.11 | FAIL / PASS | 68 / 200 |
| test-installer, Go 1.27.4 / 1.26.11 | FAIL (no app built) / PASS | 107 / 219 |
| test-dmg, Go 1.27.4 / 1.26.11 | FAIL (no image built) / PASS | 0 / 5 |

`govulncheck` reports 9 called vulnerabilities on Go 1.26.11: `go-jose/v3` (reached through Caddy), `x/net` 0.63.0 and the standard library. This branch changes no module version. A `dunky13/fix-govulncheck` branch exists; it was not reviewed here.

NOT-COVERED: hosted CI (the workflow changed), Intel hardware, running the menu bar UI suite, a Sparkle update from the previous build, signed and notarized distribution, and before/after dashboard screenshots.
