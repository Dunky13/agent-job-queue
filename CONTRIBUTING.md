# Contributing

Use Go 1.26.12+, Node.js 26.12.1+, macOS 15+, and Xcode command-line tools. Building the native apps and the Darwin resource sampler requires the macOS SDK. The distributed app includes universal Apple Silicon and Intel binaries, so installed users need neither Xcode nor a Go toolchain. Builds and tests do not use Python or uv; only optional asset generators, such as the README banner generator below, use Python 3.

```sh
brew install go actionlint shellcheck
npm ci
npx playwright install chromium
git config core.hooksPath .githooks
```

Run the complete finite validation batch through your shared heavy-job queue:

```sh
agent-heavy run --label "Agent Queue validation" -- bash scripts/validate.sh
```

The batch checks source portability and em dashes, Go formatting and vet, known reachable Go vulnerabilities, shell and workflow lint, Go race tests run as the same partitions hosted CI requires (`scripts/test-go-runtime.sh core-1`, `core-2`, `core-3` and `https`, then `scripts/test-go-tooling.sh 1`, `2` and `3`; `-timeout` applies per package, so one `go test` over `internal/backend` or `internal/tooling` cannot fit the 12-minute budget, which stays unchanged), Pages delivery tests, Linux compilation of CI tools, a cross-platform build and vet of every package (tests included) for Windows and Linux on amd64 and arm64 without cgo (`scripts/cross-vet.sh`, required in hosted CI as `cross-platform-vet`), browser schema and interaction tests, native regressions, and the universal installer. Hosted CI runs separate required runtime and native test matrices on Apple Silicon and Intel Macs, the same four runtime partitions on `ubuntu-24.04` (`linux-tests`), and the tooling shards on Apple Silicon. Each keeps its 20-minute job budget; Go tests retain race detection, two package/test workers and the 12-minute test timeout. The runtime adapter dynamically enumerates the original Go scope and excludes only `internal/tooling`, which runs completely in its own matrix. Tooling emits per-test timings for timeout diagnosis. All matrices remain required by `ci-required`.

The tooling matrix uses three deterministic shards on Apple Silicon only, because these tests check scripts and workflows rather than the built binaries, invoked with `bash scripts/test-go-tooling.sh 1`, `2` and `3`. Three shards keep a large margin under the unchanged 12-minute timeout. Their complete discovered test, example and fuzz-seed inventory is partitioned exactly once; malformed or incomplete enumeration fails before testing. Every shard remains required, with the same race detection, worker limits and time budgets.

The runtime matrix independently runs `bash scripts/test-go-runtime.sh core-1`, `core-2`, `core-3` and `https` on both Mac architectures, and `linux-tests` runs the same four partitions on `ubuntu-24.04` with the same race detection, workers, 12-minute test timeout and 20-minute job budget; `ci-required` requires it. The three core shards split the complete discovered backend test, example and fuzz-seed inventory by measured duration: `scripts/backend-test-weights.tsv` records each test's Intel race-built milliseconds, unmeasured tests count one second, and the heaviest remaining test always joins the lightest shard, so every runner, Linux included, gets the same balanced selection (the weights stay Intel-measured and are reused on Linux). Both shards emit per-test timings and print their weight sums, unmeasured count and how many recorded tests no longer exist; refresh the weights from those `--- PASS` lines when the sums drift apart. The core shards run only the backend. HTTPS runs the complete `internal/remote` package on its own runner so real cost-14 bcrypt does not compete with the backend suite on that host, then runs every other dynamically discovered runtime package, including `cmd/*` and future remote child packages, in a second invocation that reuses the job's race-built dependencies without competing with the gateway's time budgets. The runtime driver (for both `https` invocations, including `cmd/agent-remote` and `internal/preview`, and the unscoped run) builds `golang.org/x/crypto/blowfish` without race instrumentation (`-gcflags='golang.org/x/crypto/blowfish=-race=false'`), because the detector makes each cost-14 bcrypt operation about ten times slower (roughly 1 s becomes 10 s, and over 30 s on a hosted Intel runner), which exceeded the gateway's 30-second response budget and the fixtures' 35-second command budget. Blowfish is sequential arithmetic with no shared state; the admission, gateway and certificate code stay instrumented. Pass the same flag when running `go test -race ./internal/remote` by hand on a slow or busy host.

The Linux app (`linux/`, Rust) has its own required job, `linux-app`: `cargo fmt --check`, `cargo clippy -D warnings` and the contract, client and GTK tests (under Xvfb) on Ubuntu 24.04 (libadwaita 1.5), Debian 13, current Fedora and Arch. Run one target with `bash scripts/test-linux-app.sh native|debian:13|fedora:latest|archlinux:latest` (Docker for the containers; `native` needs GTK 4, libadwaita, Xvfb and Rust installed). `linux/Cargo.lock` is committed and CI passes `--locked`.

Windows has its own required matrix, `windows-tests`, on `windows-2022` and `windows-2025` with two partitions: `bash scripts/test-go-windows.sh backend` and `other`. It runs the Go tests without the race detector, which needs cgo and a C toolchain on Windows, and without `internal/tooling`, whose tests cover the macOS signing and release scripts. Tests that cannot run there are excluded by name in `scripts/windows-skipped-tests.txt`, each with its reason; a name that no longer exists fails the job, and entries for the Windows process model carry the `shortcut` marker that WP4b removes. A test with no Windows form at all sits behind a `unix` build tag instead. The job prints a summary of passed, skipped and failed tests and fails unless every `TestWindows*` test ran and passed, except the `TestWindowsAlone*` tests, which change the machine (the clock) and run alone in their own step, `bash scripts/test-go-windows-clock.sh`, behind `WINPROC_STEP_CLOCK=1`, so the log shows the Windows-only tests ran. The backend test harness (`TestMain` and the daemon fixtures in `queue_test.go`) is Unix-only, so most backend test files carry the `unix` tag; WP4b owns porting the harness and those files (see the WP4 row of the cross-platform spec), and `queue_helpers_test.go` holds the portable fixtures meanwhile.

The driver validates each partial selection before execution. The four CI runtime partitions cover the original runtime scope exactly once; absent required packages, duplicate or malformed inventory, incomplete summaries, empty shards and invalid selectors fail before testing. Omitting the selector retains the complete original runtime scope; `core` retains the unsharded backend for local use, so `core` and `https` also cover that scope exactly once. Both run `internal/backend` under one 12-minute timeout, which it can exceed. All four CI runtime partitions keep the existing race detection, workers, 12-minute test timeout and 20-minute job budget; all remain required by `ci-required`. Each Go job restores its own build and module cache, keyed by job, matrix entry, `go.sum` and commit, falling back to the newest earlier entry; only successful pushes to main save one, so pull requests never write caches.

The Windows app has two required hosted jobs on `windows-2025`. `windows-app-tests` runs `dotnet test windows/AgentQueue.Core.Tests` (the contract, client and mark tests, which also run on macOS and Linux with a .NET 10 SDK). `windows-app` publishes the self-contained WinUI app and runs `scripts/test-windows-app.ps1`, which launches it against the recorded status fixture, fails unless its window and notification-area icon exist, and captures the Queue page and the Start now confirmation in light and dark as the `Windows-app-*` artifact. The WinUI project builds on Windows only; no Windows or macOS machine is needed to read the logs (`gh run view --log-failed`).

The Windows packaging has two more required jobs on `windows-2025`. `windows-installer` runs `scripts/test-windows-installer.ps1`, which builds three installers with Inno Setup 6 (preinstalled on the image) and runs the install, update, scanner, abort, wait and uninstall cases against the installed files, one of them as a local standard user. `windows-winget` runs `scripts/test-winget-manifest.ps1`, which installs a pinned winget client and validates `packaging/winget`. Signing is in the distribution workflow only and skips with a notice until the owner adds a certificate ([signing and winget](docs/windows-signing.md)).

For focused development, these commands use only this checkout and private fixtures:

```sh
go test -p 2 -parallel 2 ./internal/backend -run TestResults
go test -p 2 -parallel 2 ./internal/backend -run TestRealDaemon
go test -p 2 -parallel 2 ./internal/remote
go test -p 2 ./internal/tooling ./internal/pages
bash scripts/build-go.sh
npm run test:web
npm run test:browser
bash scripts/test-native.sh   # fetches and checksum-verifies Sparkle into build/sparkle on first use
scripts/build-app.sh
scripts/test-installer.sh "dist/Agent-Queue-$(cat VERSION)-universal.zip"
bash scripts/test-dmg.sh "dist/Agent-Queue-$(cat VERSION)-universal.dmg"
```

`TestStatusContractGolden` fails when the status fixtures shared by the Swift, dashboard and browser tests are stale. After an intended change to the [status contract](docs/plugins.md#status-json-contract), regenerate them with `go test -p 2 ./internal/backend -run '^TestStatusContractGolden$' -update`.

`TestLearningContractGolden` does the same for the learning fixtures (`native/tests/fixtures/learning-*.json`) that the Swift and dashboard tests read; `TestLearningCharacterization` holds the learning CLI to the output captured before the typed schema (the family, confident, pending and empty captures were generated by the typed code and verified to match the pre-refactor producers at 8b81764). After an intended change to `internal/wire/learning.go`, regenerate with `go test -p 2 ./internal/backend -run '^TestLearningContractGolden$' -update`.

Apply the shared queue policy to broad tests, builds, analyzers, browser suites, and installers. Keep the Go package and test worker limits at two unless explicitly authorized otherwise. Do not nest queue wrappers. Persistent preview servers stay outside the queue.

Core and HTTPS acceptance tests launch temporary private daemons, directories, child processes, ports, and test credentials. They remove inherited queue overrides before creating their fixture. Browser tests use simulated jobs through the actual Go HTTP interface. Installer and agent integration tests use isolated user directories. They must never operate on the installed queue or real agent instructions. The installer artifact test installs the actual packaged Go binaries into a temporary home and exercises their private queue and scheduler. It also runs the actual outer managed installer, setup and removal with a parent-owned native lifecycle fixture; a private HOME alone cannot isolate real Service Management.

The disk-image check requires the DMG explicitly, mounts it read-only at a private mountpoint, and verifies that it holds exactly `Agent Queue.app` and an `Applications` link, plus the app's signatures, executable permissions, universal architectures, and build identities. A failed detach fails validation and retains its temporary directory. Packaging flushes staged files and disables indexing on its HFS+ image; verbose image-creation diagnostics remain available if macOS reports resource contention.

Disk images and ZIP archives contain only the self-contained `Agent Queue.app`; the DMG adds an `Applications` link for drag-and-drop. There is no installer. The app carries its runnable helpers in `Contents/MacOS`. Its support payload contains metadata and documents, with no recursive app or duplicate helper binaries. The three agent plists in `Contents/Library/LaunchAgents` (using `BundleProgram`) and the `AgentQueueServiceManagement` marker are retained so upgrades can unregister registrations left by earlier versions and packaging validators stay stable; the marker now means the bundle owns its helpers, not that launchd runs them.

The menu bar app runs the queue itself through one helper. After setup it starts `agent-heavy supervise` (`native/Shell/AgentSupervisor.swift` is its client) with a lifeline pipe on descriptor 3, a status channel on its standard output and a command channel on its standard input, and `supervise` starts and supervises `agent-heavy daemon`, `agent-heavy scheduler` and, when phone access is enabled, `agent-remote serve` (`internal/backend/supervise.go`, protocol in [ADR 0014](docs/adr/0014-shell-policy-in-go.md#decisions-6-to-8-as-built-wp6b)). Each helper gets its own session, its own lifeline, a minimal launchd-like environment (an allowlist, never the app's own `AGENT_HEAVY_*` or `AGENT_REMOTE_*` variables) and a private log under `~/.local/state/agent-heavy` (`daemon.log`, `resources.log`, `remote/service.log`) that is bounded to 1 MiB when the process is spawned; the app's own log of `supervise` is `supervise.log`. The daemon and the scheduler restart after any exit while the app runs; the phone service restarts after a failure or while its settings remain enabled, and starts when its settings turn phone access on; a restart waits until 10 seconds after the previous start. `supervise` adopts a daemon that is already running instead of starting a second one, and the daemon's lifetime locks still refuse duplicates. The app and `supervise` never launch a binary whose build on disk differs from their own, and the update gate (`agent-heavy update-gate`) runs first. The helpers stop when the app exits for any reason (quit, crash or force quit): quitting sends the graceful stop command and then SIGTERM and SIGKILL to anything that outlasts a grace period, and after a crash or force quit the lifeline pipe ends `supervise`, which ends the helpers; running job processes are independent and keep running, and if any were active the next launch finds the queue paused under the existing unclean-restart rule. Service Management is used only for the app's login item, and its approval never blocks startup.

Opening the app from `/Applications` or `~/Applications` runs `agent-heavy install --app-bundle` invisibly from inside the bundle. It writes the CLI wrappers, migrates existing state and unregisters any queue, resource or phone-access launchd registrations left by older versions, including crash-looping or approval-pending ones. It does not register those services or wait for daemon readiness, and copies no executables anywhere. The menu bar appears before preparation starts and shows only "Starting…". Setup wording and **Retry** appear only after an actual failure, and no setup window opens for ordinary launches, waits or failures. The same status item then becomes the normal queue menu. Only explicit `--setup` diagnostics can open the recovery window. `agent-remote enable` on an app install records the choice and no longer starts the service itself: the app starts it when access is enabled from its settings and at each launch while enabled. The app is installed by dragging it from the DMG or ZIP, or by a Sparkle update; its first launch uses the same background lifecycle. Validate a standalone app with `go run -p 2 ./cmd/queue-tool verify-app --app APP_PATH`.

Local app builds use ad hoc development signatures by default. They are untracked unless built with `BUILD_NUMBER` and `SOURCE_COMMIT`, and setup refuses an untracked build over a tracked completed or pending installation. Removal keeps the build number in `~/.local/share/agent-heavy/build-info.json` so it cannot reset version ordering, so this also applies after `--unregister-services`. To install a local build there, build it with a higher number: `BUILD_NUMBER=N SOURCE_COMMIT="$(git rev-parse HEAD)" scripts/build-app.sh`. The queue helpers are the app's own child processes, so replacing an ad hoc build needs no re-registration; only the login item is registered with Service Management. Main CI validates and retains the universal app ZIP and DMG. A separate main-only distribution workflow consumes that exact build, requires Developer ID signing, app-first Apple notarization, stapled app and DMG tickets, and fresh Apple Silicon and Intel acceptance before publication and Pages delivery. Distribution fixes can process a retained build with newer trusted main automation. PRs receive no Apple secrets. See [Apple signing and notarization](docs/apple-signing.md) for credential custody, recovery commands and acceptance evidence. Never remove quarantine to make a notarized release pass.

The app's code, every Swift file in the area directories `native/build-library.sh` lists (`Shell`, `Components`, `Client`, `Queue`, `Learning`, `System`, `Settings`, `MenuBar`, `Setup`, `Updates`, `Assist` and `Reporting`), compiles as one static library, `AgentQueueCore`, so a new file in one of them needs no script changes; a new directory is added to that list. `native/app/AgentQueueMain.swift` is the app's thin `@main`. The `release` flavour is what ships. The `test` flavour adds `-enable-testing`, `-D AGENT_QUEUE_TEST_HOOKS` and `native/tests/hooks`, and tests link it through `native/tests/build-test.sh` with `@testable import AgentQueueCore`. The `--fixture`, `--snapshot*` and `--verify*` options work only in test builds, including the app that `scripts/capture-native-screenshots.sh` links from the same entry point. The shipped app exits with an error when given them, `scripts/test-installer.sh` launches the packaged app once with `--fixture` to confirm that, and `native/build.sh` fails if hook symbols reach its binary. A `--fixture` launch of a test build gives the app coordinator `QueueFixture` from `native/tests/hooks` as its `QueueBackend` instead of the live one: reads come from the fixture file and canned data, changes and desktop requests are only recorded, and controls behave as in the live app. A new backend call belongs in `QueueBackend`, so a fixture run cannot reach the installed queue. `AgentServices.swift` and `AgentSupervisor.swift` also compile alone with their tests, which keeps their limited dependencies enforced.

The native regression tests are headless. For menu-bar gestures, a logged-in graphical macOS session is also needed:

```sh
mkdir -p build
bash native/tests/run-menu-bar-ui-tests.sh build/menu-bar-verification.json
```

The runner builds a private fixture app and sends AppKit events through the actual status button, menus, and window handlers. When the invoking terminal already has event-posting permission, it also sends system mouse events to the menu bar panel's actual Settings button and a separate private nonactivating helper panel. These checks cover the first Settings click in a newly opened panel and after another app takes focus, and outside-click dismissal without application deactivation. The fixture never requests additional input permissions. It records `skippedChecks` when event-posting permission is absent or macOS declines foreground activation. `--require-system-events` and `--require-foreground` fail their respective unavailable checks. `--interaction-regressions` runs only the Settings and cross-process dismissal checks. It cleans up its own fixtures, restores the pointer position, and preserves the installed app and clipboard.

Menu-bar startup, automatic preparation, retries, leftover-registration migration and explicit diagnostic recovery are included in the native suites. `native/tests/run-supervisor-tests.sh` (part of `scripts/test-native.sh`) compiles `AgentSupervisor.swift` for both arm64 and x86_64 and exercises the app's client of `supervise` with a private stand-in script: launch shape, status lines, commands, the lifeline, build pinning, relaunch throttle and the graceful then forced stop. The restart policy, throttle, adoption, protocol, update gate, lifeline and SIGKILL acceptance are Go tests (`internal/backend/supervise*_test.go`, `update_gate_test.go`), which run on Linux and macOS with a test parent standing in for the app. Private test fixtures can disable setup to check read-only startup, and fixtures never supervise helpers unless a test injects a fake supervisor. Service-management tests inject inert adapters and never register real services. A temporary HOME alone does not isolate macOS's per-user Service Management registry; live registration acceptance (the login item, and retirement of old registrations) needs an isolated login session. See [automatic upgrade recovery](docs/upgrade-recovery.md). In a logged-in graphical session, the private fixture verifies the immediate status item, failures in its menu, no ordinary setup windows, safe quit, the `--supervised-quit` scenario (a completed managed launch starts the queue, resource and phone helpers, quit waits for them to stop, and termination replies once with no SIGKILL or restart), and transfer of that exact item to the simulated queue:

```sh
agent-heavy run --label "Menu-bar startup UI checks" -- bash native/tests/run-bootstrap-ui-tests.sh build/bootstrap-ui-verification
```

This runner uses temporary app and home directories and an injected setup executor. It writes verification results, screenshots, and a self-contained HTML view into the output directory without installing or changing the real queue.

## Design tokens

`design/tokens.json` is the one source for spacing, radii, status colors, motion and the mark. Edit it, then run `go run ./cmd/queue-tool tokens` to rewrite the generated Swift, dashboard CSS, Windows XAML, GTK CSS and mark SVG files. The generator rejects unknown keys and any text or fill color below the file's contrast minimum. `go run ./cmd/queue-tool tokens --check` fails when a committed generated file is stale; `scripts/validate.sh` and the required `tokens` CI job run it.

## Preview and screenshots

The app, dashboard and homepage share the stacked-layers mark. Its geometry lives in `design/tokens.json`, and `native/Components/QueueBrand.swift` draws it from the generated `Tokens.generated.swift`. Native surfaces use it as a template image so macOS can
adapt its color. The app bundle uses `native/Resources/AppIcon.icns`;
the dashboard header, browser favicon, and phone home-screen icon use the PNGs in
`remote/static`, and the homepage uses `site/img/icon.png` and `site/favicon.png`. These generated files are committed, so ordinary builds require
no asset generation. After changing the identity, regenerate them on macOS with
`bash scripts/generate-icons.sh`. The generator uses AppKit and `iconutil`, with
no external image dependencies. See [icon consistency](docs/icon-consistency.md).

The README banner and buttons in `docs/images/readme` are committed SVGs too. GitHub strips styles from
README HTML, so the banner carries its own CSS, the homepage display font and the app icon. After changing
the icon, the font or the banner, regenerate them with `python3 scripts/generate-readme-art.py`.

```sh
go run -p 2 ./cmd/queue-preview --screenshots --bind YOUR_PRIVATE_LAN_IPV4 --port 8080
```

The Go preview serves the actual dashboard with public simulated jobs, including mobile and desktop layouts. It cannot read installed queue state, change instructions, or load real credentials. Share the printed LAN URL and keep the process running for the review window. Stop it with Ctrl+C afterward.

```sh
scripts/capture-native-screenshots.sh
```

Native screenshot capture uses artificial jobs and a stand-in backend that records changes instead of running them. It needs a graphical session. Never capture private queue logs, passwords, certificates, or real instruction files.

## Migration contracts

The CLI command names, JSON fields, SQLite schema and workload identities stay compatible across upgrades. Preserve lifecycle, cancellation, process ownership, crash recovery, authentication, scheduling, history and UI regression coverage. macOS resource observations use the same native Mach and libproc counters. Missing or stale telemetry cannot authorize adaptive work.

Upgrades from older Go builds and managed removal require a fully drained queue before service changes. Removal quits a running app itself, only after its daemon reports that the queue is drained. Credentials, configuration, and trusted certificates remain available. Before replacing a running daemon, setup waits for that daemon's active and queued jobs. Uncertain attempts and process ownership fail closed. An enabled Go remote service is restarted through its ownership-checked lifecycle (in an app install, the app starts it once setup finishes) to adopt the embedded gateway. Its existing bcrypt hash, CSRF secret, and certificate authority storage remain in place, including the CA trusted by phones. Private state, history, lease settings, credentials, and the incomplete installation marker remain authoritative across failures and retries. Installs from before the Go rewrite are refused without changes ([ADR 0011](docs/adr/0011-pre-go-installs-reinstall.md)). Pueue and a separate Caddy executable are not required for development, installation, or acceptance tests.

Setup no longer finishes a live handover an older release left behind, and leftover journals, receipts and runtime generations are ignored ([ADR 0012](docs/adr/0012-retire-live-handover-resume.md)). Private regressions cover waiting for active jobs, interrupted publication and installer upgrades from older Go builds. They do not establish native Service Management worker survival, Apple acceptance or SentinelOne acceptance; those require separate platform evidence.

The command queue uses the existing pure Go SQLite driver. A durable attempt is claimed before process creation, and detached workers publish their own outcomes. Never automatically retry an attempt with an uncertain outcome. An unclean daemon restart pauses automatic dispatch; verified process ownership and explicit operator recovery remain required before the queue dispatches again. A paused queue never blocks `agent-heavy run`: default-lane commands run outside the queue, and lanes keep their exclusion. Queue RPC handlers must not acquire backend filesystem locks already held by the scheduler or submitting process.

Go dependencies are pinned in `go.mod` and `go.sum`; run `go mod tidy` after deliberate dependency changes. App builds omit Go debug sections to keep universal binaries and downloads within the existing size limits; developer builds keep them. Installer builds collect the runtime and dependency notices into `source/licenses`. The Sparkle feed and homepage are deployed to GitHub Pages by the distribution workflow after each release, as described in [Verified delivery through GitHub Pages](docs/pages-delivery.md); nothing is committed to `main` for delivery, and the generated `appcast.xml` and `latest.json` are never edited by hand.

## Commit policy

Keep configured cryptographic signing enabled and include an author-matching DCO sign-off:

```sh
git commit -s -m "feat(queue): describe the change"
```

The pre-push hook checks the complete PR range from `origin/main`, including previously pushed commits, through the Go commit policy tool. Fetch `origin/main` before pushing. A bootstrap repository without that reference checks initial history or commits since the remote branch. GitHub verifies DCO and signatures and protects `main` with the aggregate required check. Do not bypass checks or branch protection.

A squash merge creates a new commit. Its author identity, after `.mailmap`, must exactly match a `Signed-off-by` trailer. Keep the final identity and signature checks intact.

For this repository's maintainer, use `Marc Went <marc@went.io>` as the author and committer identity for future commits. Keep exactly one maintainer certification in each commit and final squash body: `Signed-off-by: Marc Went <marc@went.io>`. Let `git commit -s` add the trailer once. When preparing an amended or squash message, consolidate duplicate maintainer trailers and the maintainer's noreply alias into that single primary-email trailer; preserve other contributors' certifications.

GitHub's web squash merge authors the commit as the maintainer's noreply address, `Dunky13@users.noreply.github.com`, even when every source commit has the primary identity. Green PR checks validate the source commits, not the future squash commit, so PRs 47 and 48 and the six merges from PR 77 to PR 83 failed on `main`. `.mailmap` maps that alias and its `991668+Dunky13@users.noreply.github.com` form to `Marc Went <marc@went.io>`, and the commit policy reads the mapped identity, so a web squash merge with the single primary trailer passes. GitHub's signature verification remains the identity control. Do not map any other address to the maintainer. The one other entry maps Dependabot's bot noreply author, `49699333+dependabot[bot]@users.noreply.github.com`, to the `support@github.com` identity in its own sign-off trailer, so its commits and web squash merges pass without changing the rule for people. The guarded command below still sets the primary author explicitly and verifies the result.

After owner approval, the guarded command runs from the repository root:

```sh
sh scripts/merge-pr.sh PR_NUMBER REVIEWED_HEAD SQUASH_BODY_FILE
```

Replace the placeholders with the PR number, full reviewed commit SHA, and a prepared text file containing the squash body. The body must contain exactly one `Signed-off-by: Marc Went <marc@went.io>` trailer and no other maintainer alias; retain other contributors' certifications. The command accepts only a maintainer-owned PR targeting `main`, pins the reviewed head, and passes the primary author email and validated body together. GitHub still enforces required checks and branch protection. A changed head or CLI failure aborts the command; it never requests an administrator bypass or automatic merge. After merging, it verifies the actual squash author, single primary maintainer certification, and GitHub signature. A queued merge, missing result, metadata lookup failure, or invalid merge metadata returns failure and requires inspection; the command never rewrites main. Successful main CI remains a separate completion gate. The command does not grant merge authorization or intercept web merges.

A Dependabot PR merges with its own sign-off; do not add a certification in the bot's name. To add a maintainer certification, open a maintainer-owned replacement PR from the validated changes and close the bot PR, because `gh pr merge --author-email` does not reliably change the squash author of a bot PR. Verify the resulting merge author, trailer, and GitHub signature after merging.

## CI and branch protection

See the [CI workflow](.github/workflows/ci.yml) for exact hosted checks. The separate [distribution workflow](.github/workflows/distribution.yml) signs, notarizes, verifies and publishes retained main-build artifacts.

Pull requests run Go formatting, vet, vulnerability scanning and race tests, JavaScript lint, shell and workflow checks, isolated Go daemon acceptance tests, embedded HTTPS gateway and API tests, browser regression tests, native Swift regression tests, and universal app and disk image verification. The workflow runs macOS behavior on Apple Silicon and Intel runners. All validation jobs feed one required `ci-required` check; a failure, cancellation, or skipped required job fails that check.

`main` requires a pull request, current passing checks, resolved review conversations, and verified commit signatures. Force pushes and deletion are blocked, including for administrators. Commits also require an author-matching DCO sign-off. The initial repository import bootstraps the branch; later changes use pull requests.

Distribution requires a successful, verified `main` CI build. A manual distribution run can use corrected main automation with that same build's retained artifacts, preserving its original commit, version and build number. See [Apple signing and notarization](docs/apple-signing.md) for reruns. Pull request code receives read-only repository permissions. Actions are pinned to immutable commit SHAs, npm dependencies use a lockfile, and Go dependencies are pinned in `go.mod` and `go.sum`.
