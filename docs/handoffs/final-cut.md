# Final cut pass over the learning and app-shell stack

Branch `dunky13/final-cut`, on top of `dunky13/dashboard-mirror` (PR #137). A cut pass over the Go and Swift code that `origin/main...HEAD` adds or changes. No behaviour or user-visible copy changes.

## Cuts

"Main used it" means the symbol had a caller on `origin/main` and this stack removed that caller. Evidence is `git grep -nw <name>` over the whole repository, plus `deadcode -test ./...` for Go.

| Cut | LoC | Evidence |
|---|---|---|
| `integrationTarget` (`integration.go`) | 8 | 4 references on main, only its definition on the stack; `deadcode` unreachable |
| `mustSchedulerID` (`scheduler.go`) | 2 | Same: main used it, only its definition was left |
| Test helpers `setPressure`, `acceptanceTaskState` (`scheduler_acceptance_test.go`) | 17 | Only their definitions were left; `deadcode -test` unreachable |
| `profileGroupOperation`, `profileGroupTool` | 7 | One caller each (`profileSummary`), both only forwarded to `profileShared` |
| `LearningInspect` wrapper over `learningDetail` | 9 | Callers: `LearningCorrect` (passing the default options) and one test. One function now carries the name |
| Second `assistCommandOf` call and `chosen` pointer in `assistPrepare` | 5 | The loop already resolved the same runner; the second error branch could not fire |
| `fileExistsAt`, a copy of `fileExistsPath` (`update_restart_test.go`) | 5 | Identical bodies in one file |
| `QueueJob.resourceLine` | 21 | Main used it in the popover row; only `BehaviorTests` referenced it after `JobRowContent` replaced that row |
| `checkQueueRowSummaries` | 24 | Tested only `resourceLine` |
| `QueueNavigation.dismiss()` and its four test lines | 10 | Main called it from the popover's Escape monitor; no production caller remains. Escape now runs through the `.cancelAction` shortcuts on the decline, Done and Cancel buttons and `QueueMenuBarPanel.cancelOperation` |
| `QueueClient.Command.setting(_:_:)` in `Assist.swift` | 1 | Duplicate of `setting(_:percent:)` in `QueueClient.swift` |
| `LearningFixture.emptyHierarchy` and `hierarchyEmpty` | 2 | Main's tests called it; no caller on the stack |
| `UpdateTests` `clearDrain` | 2 | Same |
| Two descriptions that still said popover (`GLOSSARY.md`, `WindowCoordinator.swift`) | 0 | The popover was replaced by `QueueMenuBarPanel` |

Total: 113 net lines (136 deleted, 23 added). Go 53, Swift 60.

## Size of the stack's code

`git diff -M --numstat origin/main`, without `internal/preview`, `internal/remote` and `remote/`.

| Set | Before (added, deleted) | After (added, deleted) | Net change |
|---|---|---|---|
| Go production | +3988 -541 | +3964 -548 | -31 |
| Go tests | +4567 -362 | +4554 -371 | -22 |
| Swift production | +6190 -4269 | +6162 -4269 | -28 |
| Swift tests | +1042 -659 | +1042 -691 | -32 |

Swift production counts include code the stack moved into the new directories and Git did not pair as a rename.

## Kept on purpose

- `Follow`, `Execute` and `queueDaemon.laneList` are unreachable, as are a few functions only tests reach. They were already so on main, outside this pass.
- Swift properties that are decoded and never read (advice signals, learning detail fields, lease fields). They mirror the wire types, and `LearningTests` compares the learning ones key path by key path.
- `LearningRegroup` and `native/tests/fixtures/learning-regroup.json`: no window runs `profiles regroup`, but spec section 11 requires both clients to decode every contract fixture.
- `secondaryAction(enabled:)` has one caller; inlining it would repeat the button.
- `run-resume-ui-tests.sh` still named `AgentQueue.swift` and `QueuePanel` in its `--before-ref` path. Merging the cut pass (PR #128) removed that path and the `ResumeUITests` markers it used.
- Trust-boundary validation, ownership and fail-closed checks, and behaviour tests are untouched.

## Seen, not changed

`docs/plugins.md` ("App and dashboard") says the menu bar popover and window show a section per lane and that a gear menu lists plugins. The app on main had no lane sections either, so rewording it is a product question, not a cut.

## Validation

On the tree rebased onto `dunky13/dashboard-mirror` with `LearningRegroup` restored (arm64), run directly one step after another at the owner's request, without the shared queue:

- `go build ./...`, `go vet ./...`, and the Go partitions `core-1`, `core-2`, `https`, `installer`, `test-go-tooling.sh 1` and `2`: pass.
- `scripts/lint.sh` (including `check-source`), `npm run test:web`, `scripts/build-go.sh`, `npm run test:browser` and `scripts/test-native.sh`: pass.

Before the rebase, `MenuBarUITests` and `ResumeUITests` compiled against the test library and `run-bootstrap-ui-tests.sh` ran in full and passed. Those three were not repeated.

NOT-COVERED: the graphical suites on the rebased tree, `govulncheck`, the app, installer and disk image builds, Intel hardware, and a hands-on Escape check in the running app. `remote/static`, `internal/remote` and `internal/preview` were excluded from the cuts.
