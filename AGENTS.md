# Agent guide

Keep the app, CLI, installer, and dashboard portable across Apple Silicon and Intel Macs. Do not commit local state, certificates, credentials, private logs, or machine-specific checkout paths. The menu bar app owns the queue processes through one helper, `agent-heavy supervise`, which it starts with a lifeline: `supervise` starts and supervises the queue daemon, resource scheduler and phone-access service and stops them when the app exits for any reason (quit, crash or force quit); queue jobs keep running. The app and `supervise` refuse to launch a binary whose build on disk changed (the update gate runs first). Preserve fail-closed process ownership checks, including the daemon's own lifetime locks, which still refuse a duplicate instance. Tests use temporary private daemons and simulated dashboard jobs.

Run the applicable commands documented in CONTRIBUTING.md. Resource-intensive local validation follows the operator's shared queue policy. CI runs on separate hosted machines.

Commits require cryptographic signing and a DCO sign-off matching the author identity. Keep configured signing enabled. Use Conventional Commits. Install the repository's pre-push hook with `git config core.hooksPath .githooks`.

Do not bypass required checks, branch protection, lint rules, tests, signatures, or ownership verification. Do not use em dashes.

## API shape changes

API shape changes start in `internal/wire` and regenerate the fixtures. The Go types there define the status and learning JSON. Regenerate the Swift, dashboard and browser fixtures with `go test -p 2 ./internal/backend -run '^Test(StatusContract|LearningContract)Golden$' -update`, then update `native/Learning/AgentLearning.swift`, `native/Client/QueueModels.swift` and `remote/static/schema.mjs` until their fixture tests pass. Do not hand-build `Object` maps for responses that have a wire type.

## Naming map

The code keeps older names where the product vocabulary in [GLOSSARY.md](GLOSSARY.md) changed. Use the glossary word in user-facing copy and the code word in code, API and CLI.

| Glossary | Code, API and CLI |
|---|---|
| Workload group | profile (`profiles`, `internal/backend/profiles_*.go`, `wire.Profile`) |
| Workload | family (job family) |
| Variant | variant |
| Run | run |
| Harness | runner |
| Shell (a platform's desktop app) | the app per platform: `native/` on macOS; `native/Shell` is only its app-level code |

## Where code lives

- `cmd/`: the entry points: `agent-heavy` (CLI and queue daemon), `agent-remote` (phone access server), `queue-preview` (fixture dashboard) and release tools.
- `internal/backend`: queue daemon, scheduler, learning store and CLI, including `supervise`, the update gate (`update-gate`) and `setup next`.
- `internal/wire`: the typed JSON of the status and learning APIs.
- `internal/remote`: phone access server. `remote/static`: its dashboard, including `schema.mjs`.
- `internal/preview`: a fake queue that serves the dashboard with simulated data.
- `internal/queueorder`: the lane reorder planner shared by the queue daemon and the preview.
- `native/`: the menu bar app in Swift, one directory per area: `Shell` (app delegate, main window, the client of `supervise`), `Components` (shared tokens and views), `Client`, `Queue`, `Learning`, `System`, `Settings`, `MenuBar`, `Setup`, `Updates`, `Assist` and `Reporting` (crash and problem reports). `native/tests/fixtures`: Go-generated API fixtures, plus the hand-made `crash-report.ips` with a fake identity.
- `linux/`: the Linux app in Rust (gtk4-rs, libadwaita-rs, ksni): `src/model.rs` parses Go's status strictly, `src/client.rs` is the `agent-heavy` client, `src/ui.rs` the window, `src/tray.rs` the tray, `src/supervisor.rs` the client of `supervise` (lifeline, build pinning, status channel). `linux/data/tokens.css` is generated. Check it with `bash scripts/test-linux-app.sh native|debian:13|fedora:latest|archlinux:latest`.
- `internal/paths`: where state, data and configuration live (the Linux `paths.json` record, the daemon socket directory) and the one private-file reader.
- `internal/census`, `internal/lifeline`: process identity and lifetime checks that keep fail-closed ownership. `internal/winproc`: the Windows process model (creation-time identity, Job Objects, the breakaway query, console cancellation, boot identity, host counters).
- `internal/buildinfo`, `internal/selfexec`: the build linked into each binary, and self-spawns that run the running image on Linux (ADR 0014, decision 9).
- `docs/`: guides, ADRs (`docs/adr`) and specs (`docs/specs`).
- `design/`: `tokens.json`, the design tokens every shell and the dashboard share ([cross-platform desktop spec](docs/specs/cross-platform-desktop.md#3-design-tokens)).
