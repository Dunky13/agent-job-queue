# Spec: Learning, adaptive headroom, in-place updates and one coherent app

Status: draft for owner review. This revision incorporates an independent advisor review.

Decisions: locked owner decisions D1 to D6, the resolved decisions in section 14, and the draft ADRs [0005](../adr/0005-update-readopts-running-jobs.md) (supersedes [0004](../adr/0004-update-restarts-only-an-idle-queue.md)), [0006](../adr/0006-headroom-admission-swap-brake.md), [0007](../adr/0007-agent-assist-through-harness-command.md) and [0008](../adr/0008-single-window-app-shell.md). Vocabulary follows [GLOSSARY.md](../../GLOSSARY.md), which gains a Learning and scheduling section.

The work ships as stacked pull requests in five stages (D4), split for reviewable size; section 13 gives each PR's base branch and parallelism. The owner approves every merge.

## 1. Rules and invariants for every PR

- Follow `AGENTS.md` and `CONTRIBUTING.md`: Conventional Commits, signed commits with DCO sign-off, no em dashes, no machine-local paths in committed content. Run heavy validation through `agent-heavy run --label '...' -- <cmd>` with at most two Go workers.
- Agent Queue stays a queue for large tasks run by many parallel agents (R27). The `agent-heavy run`, `lane acquire/release`, `drain` and `idle` contracts do not change. Every existing real-daemon and acceptance test keeps passing unchanged unless this spec names the change.
- Keep fail-closed process ownership: the lifeline (`internal/lifeline`), `internal/census`, `VerifyGroupIdentity` (`internal/backend/ownership.go`), the daemon lifetime locks, private-file checks (`ReadPrivate`, `WritePrivate`) and the remote server's authentication and CSRF.
- Settings stay Go-owned files that every surface changes by invoking the CLI, as today (`native/AgentQueue.swift` `QueueClient`, `internal/remote/server.go`).
- No new runtime dependency. Parse every external input once at the boundary with strict decoding.

## 2. Traceability

Every requirement maps to a section, a PR and an acceptance check. A PR in brackets delivers the UI for behaviour shipped earlier.

| Req | Summary | Section | PR | Acceptance check |
|---|---|---|---|---|
| R1 | Learning precedes adaptive | 4 | 3a, 3b | In fixed mode a finished job adds a `runs` row, tags and a shadow decision; switching to adaptive uses that history with no warm-up. Go test. |
| R2 | Adaptive still learns | 4 | 3a | The same job in adaptive mode writes the identical row set. Go test comparing both modes. |
| R3 | Identify runs with slightly different parameters | 3.1 to 3.3 | 3b (5b) | Two commands differing only in a path argument or a flag land in one workload group as two workloads with distinct parameter-set tags. Go test on `IdentifyWorkload` plus the store. |
| R4 | Admit a queued job when its confident prediction fits headroom | 5 | 3a | The decision-table test covers fit, no fit, a candidate that is not confident, an unmeasured active and active jobs' predicted peaks. A real-daemon test admits jobs above limit 2 only when they fit, with no count cap. |
| R5 | User-set headroom | 5.1 | 3a (5b) | `agent-heavy settings set headroom.memory 10` changes the reserve used by the next decision. Go and CLI tests. |
| R6 | Swap | 5.4 | 3a | Simulated host samples engage and release the brake with the stated thresholds and hysteresis, including the restart case; swap used never counts as free memory. Go test. |
| R7 | Browse and filter learning, merge and split | 9.4 | 5b, 5c | Native UI test: filter by project, operation, tool, tag and confidence; dragging a workload onto a group merges after confirmation; dragging one out splits; keyboard paths exist. Playwright: the dashboard does the same with buttons. |
| R8 | Reconsider UI and settings | 9 | 5a, 5b | One window with Queue, Learning, System and Settings replaces five windows. Before and after screenshots, and the owner walkthrough of a 5a build. |
| R9 | Project as a grouping | 3.2 | 3b (5b) | The same command in two repositories never auto-groups; project is a tag and a filter. Go test. |
| R10 | Detect parameters that change resource use | 3.4 | 3b (5b) | Synthetic histories are flagged or not per the rule at its boundaries. Estimates stop borrowing across a significant feature. Go tests. |
| R11 | Adaptive runs at least the parallel limit | 5.3 | 3a | With limit 2, memory pressure critical and the swap brake engaged, two queued jobs both start. Real-daemon test. |
| R12 | Queue-length advice in every mode | 6 | 3c (5b) | Synthetic observation windows produce raise, lower and keep advice, and the other-apps flag, per the rule. No code path changes the limit by itself. Go tests. |
| R13 | Identify apps using resources and suggest actions | 7 | 4a (5b) | Fixture and real captured, sanitised `ps` output group into the documented categories with their suggestions; no arguments leave the parser. Go tests. |
| R14 | Consented LLM help | 8 | 4c (5b) | A fake harness round trip: preview, consent, run, strict parse, apply one suggestion through a revision-checked mutation. Redaction test. No-tools presets pinned from each CLI's help. No CLI command runs a harness. |
| R15 | Clearer recent list | 9.3 | 5a | The Finished section has a subtitle, outcome words, run time and finish time, newest first. Screenshot and native snapshot test. |
| R16 | Show learned tags | 9.3, 9.4 | 5a, 5b (wire 1a, 3b) | Job and workload rows render tag chips from the wire fixture. Snapshot and Playwright tests. |
| R17 | Cog menu flashes on first click | 9.7 | 5a | Verified fixed by #112 (build 382+). 5a replaces the popover with a non-activating panel whose gear is a button; `verifySettingsFirstClick` retargeted to the panel passes. |
| R18 | Keep DMG and updater | 10 | 2 | Sparkle, the feed and the DMG are unchanged; `scripts/test-dmg.sh`, the installer test and `UpdateTests` pass. |
| R19 | Non-destructive updates without waiting for an empty queue | 10 | 2 | Real-daemon test: a running job survives a daemon stop and restart with a valid marker, the queue is not paused, and the attached caller gets the job's own exit code and full output. |
| R20 | Modern feel, permissions | 9.1, 9.8 | 5a | Materials, unified title bar, sidebar, motion with Reduce Motion, Dock icon while the window is open, permissions card. Screenshots, UI tests and the owner walkthrough. |
| R21 | A settings option | 9.6 | 5b (CLI 3a) | The Settings section opens with Command-comma and from the panel gear. Every setting round-trips through `agent-heavy settings`. |
| R22 | Coherent UI across surfaces | 9.2, 9.9 | 5a to 5c | One token and component set; the dashboard uses the same four sections and copy. Screenshot comparison. |
| R23 | Clear click flow | 9.2 | 5a to 5c | One rule: a row click opens detail; actions are trailing buttons, the context menu and keys. UI tests per list. |
| R24 | Use Teifi skills to solidify | 12 | 1b (every PR) | The Teifi cut-pass and rules are applied as in section 12. Each PR body lists the cut-pass result. |
| R25 | Cut pass on the whole codebase | 12 | 1b | 1b reports LoC before and after, one grep-backed line per cut within the bounded scope, and a green full validation batch. |
| R26 | Style and coherency gaps vs t3code, Rex and others | 12.3 | 1a, 1b, 5a | The adopted items in 12.3 land; the rest are recorded as follow-ups with reasons. |
| R27 | Still a queue for large parallel agent work | 1, 5.3 | all | Existing acceptance suites pass unchanged; floor semantics never run fewer jobs than fixed mode. |
| R28 | Any harness, any model | 8.7 | 4b | A runner registry replaces the hard-coded `codex`/`claude` lists; an unknown runner is listed with copy-paste instructions; assist works with any configured command. |

Nothing is out of scope. Two parts of R26 are deliberately deferred (section 12.3).

## 3. Domain model

### 3.1 Run identity (existing, kept)

`IdentifyWorkload(argv, cwd, env)` in `internal/backend/profiles_identity.go` produces three hashes:

- **family**, which is one workload: the Git repository identity, the repository-relative directory, and the arguments with worker-count flags stripped, or `AGENT_HEAVY_PROFILE` instead of the arguments.
- **variant**: family plus the full command, provenance fingerprints, semantic environment and toolchain.
- **context**: the Git revision and cache directory state. It describes freshness only.

Workload groups (`learning_profiles`, `learning_members`) group families automatically by repository digest, tool and operation (`profiles_classification.go`). Pinned groups are never regrouped. This hierarchy stays. The UI names are project, operation, workload group, workload, variant and run.

### 3.2 Tags

A tag is a derived attribute shown as a chip. Tags are stored as data, never as raw arguments.

| Tag | Level | Derived from | Values |
|---|---|---|---|
| project | workload | `learning_members.project` (`ProjectDescription`, `internal/backend/inspection.go`) | repository basename, at most 120 characters |
| operation | workload | `learning_classification.operation` | the fixed `profileOperations` vocabulary |
| tool | workload | `learning_classification.tool` | the fixed `profileTools` vocabulary |
| features | run | the command's shape, section 3.3 | `scope:subset`, `flag:-race`, `script:test:unit`, `cache:cold` |

Projects already keep grouping apart, because the classification key includes the repository digest (R9). A test pins this, and `profiles list --project` filters on it. A manual merge across projects stays allowed.

Operations still separate groups first, unchanged: an unfiltered `go test ./...` is `full-tests` and `-race` is `race-tests`, so neither ever shares a group, or an estimate, with focused `go test` runs. Features compare the workloads inside one group.

The wire schema (`internal/wire/learning.go`) publishes them as `Profile.tool` (beside `project` and `operation`, `other` when members differ), `Member.features`, `operation` and `tool` (a member's features are its latest run's, without the cache state), `Run.features` and `Detail.significance`.

Each `Profile` also summarizes what is measured on this Mac: `confidence`, the best exact-variant confidence among its workloads (`unknown`, `low`, `medium` or `high`, graded as in section 5.2), and `significantFeatures`, the features estimates do not borrow across. `profiles list` filters on them before paging with `--tool`, `--confidence` and `--significant`.

### 3.3 Automatic derivation and manual edits

**Features** are derived at submission by `profileFeatures` (`internal/backend/profiles_features.go`) from the command, its directory and its tool. `MakeDescription` writes them to the job's private metadata file, and the controller stores them with the finalized run. The workload identity file keeps its three keys, because a daemon from an earlier build rejects any other shape while it adopts jobs (section 10.3). `env` and `fnm` wrappers are unwrapped first.

- `flag:<name>` for each flag, with its value dropped. A double-dash name matches `[A-Za-z0-9][A-Za-z0-9-]{0,39}`; a single dash takes one letter, so a value glued to a short flag (`-phunter`, `-uroot`) is never stored. Only `go` also keeps a single-dash lowercase word (`-race`). Worker-count flags are removed. At most 16. A program's own command line is not read: parsing stops after the package of `go run`, and after `-args` or `--` for `go`.
- `scope:subset` when a positional argument of a Go, JavaScript or Python run names an existing path below the workload directory (a Go `/...` suffix and a pytest `::` selector are ignored), else `scope:all`. Other tools get no scope feature: their positionals are tasks, targets, images or test names. A leading subcommand or program word (`go test`, `npm run x`, `python -m x`) is not a path, and neither is the value of a known value flag such as `-o`, `-tags` or `--filter`. A bare test runner (`vitest`, `jest`, `mocha`, `ava`, `playwright`) is classified as JavaScript, so `npm test` and `vitest path` share a group. An inline shell program yields no features of its own.
- `script:<name>` for `npm|pnpm|yarn|bun test|start|run <name>`, for each `make` target and for the `just` recipe, when it matches `[A-Za-z0-9:_.-]{1,40}`. Only the first positional after `just` is read, because recipe parameters can be secrets; a `make VAR=value` argument is skipped whole.
- `cache:cold` or `cache:warm`. **Cold** when the command has `--no-cache`, `--no-build-cache`, `--rerun-tasks`, `--skip-nx-cache`, `--force`, `--clean`, `make -B`, `go -a` or `-count=1`, or when its tool keeps a build cache and none exists between the workload directory and the repository root. **Warm** when one exists. No cache feature otherwise. The directories are `.next` and `.turbo` for JavaScript (absent means cold only with `turbo.json` or a Next config), `.pytest_cache` for Python, `target` for cargo and `.build` for Swift. Dependency folders are not build caches. Go's build cache is global, so Go has no warm state. Cargo incremental compilation is not detected: a warm `target` says nothing about how much is rebuilt. Settings that change it, such as `CARGO_INCREMENTAL` or a manifest, make separate variants, so exact estimates stay separate.

**Manual edits** reuse the existing revision-checked mutations: rename and edit minimums, merge and combine, split a workload out, and reset. One is new: `profiles significance <group>`, which reads `{"revision":N,"feature":"flag:-race","pin":"significant"|"ignored"|null}` from stdin, pins a feature over detection, or clears the pin with `null`. A new pin needs a run in the group that carries the feature. A group that is merged away loses its pins, and a split or combine drops the pins only the moved workloads carried.

### 3.4 Parameter significance (R10)

Significance is computed on every read and never stored (`internal/backend/profiles_significance.go`).

**Candidates.** For each feature present in a group, side A is the group's successful runs on this machine from the last 90 days that carry it, and side B is the other runs with recorded features. A cache feature compares only runs whose cache state is known.

**Rule.** A metric (peak memory, peak CPU cores, duration) separates the sides when all of these hold:

1. At least 8 runs on each side.
2. The larger median is at least 1.5 times the smaller.
3. The medians differ by at least 256 MiB, 0.5 core or 30 s.
4. The interquartile ranges do not overlap.

A feature is significant when any metric separates, unless the operator ignored it; a pinned feature is significant without any.

**One-workload guard.** A `flag:`, `scope:` or `script:` feature seen in only one workload is not significant: the difference may be that workload's own, so it must not let a new job borrow from the light ones only. For the same reason, a detected argument feature narrows borrowing for a job *without* it only when at least two workloads lack it, and the matched runs themselves must come from at least two workloads, unless every narrowing feature is a cache state or a pin; otherwise the job borrows from the whole group and is not confident. Cache features and operator pins are exempt, which keeps a `--no-cache` difference between two commands effective.

The detail lists each feature that separates or is pinned with, per metric, both medians, both run counts and the ratio; `oneWorkload` marks one that was seen in a single workload.

**Effect on estimates.** When a group has significant features, only runs that share the candidate's value for every one of them are its parameter-matched siblings. The family confidence rule (section 5.2) counts only the candidate workload's own runs among those. A candidate without an exact estimate, with at least 3 matched runs, is estimated from those runs (plus its own exact envelope) instead of the whole group's envelopes. With fewer, it borrows from the whole group as before, which is conservative, and is not confident. A job whose features are unknown matches nothing. The group estimate in a detail describes all members.

### 3.5 Storage and migration

All changes stay in `resource-history.sqlite3` at `user_version=1`, as `CREATE TABLE IF NOT EXISTS` on every writable open. No existing table is altered, so read-only openers and an older build keep working, and a read-only open of an older store reads without tags. New tables:

```sql
CREATE TABLE IF NOT EXISTS run_details (token TEXT PRIMARY KEY, features TEXT, created REAL, started REAL, code INTEGER);
CREATE TABLE IF NOT EXISTS learning_pins (profile TEXT NOT NULL, feature TEXT NOT NULL, significant INTEGER NOT NULL, PRIMARY KEY(profile, feature));
CREATE TABLE IF NOT EXISTS host_minutes (minute INTEGER PRIMARY KEY, available_min INTEGER NOT NULL, queue_memory_max INTEGER NOT NULL, busy_max REAL NOT NULL, pressure TEXT NOT NULL, brake INTEGER NOT NULL, occupied_max INTEGER NOT NULL, waiting_max INTEGER NOT NULL, parallel_limit INTEGER NOT NULL, mode TEXT NOT NULL);
```

- `run_details` rows are pruned with `runs`. `features` is a JSON array, null when unknown. `created`, `started` and `code` feed queue advice.
- `host_minutes` folds each controller tick into its minute (least available memory, worst pressure, highest of the rest, including the parallel limit) and keeps 7 days. A failed write is logged and never holds admissions.
- Runs recorded before this have no `run_details` row and are left out of significance.
- The sampled disk I/O counters stay unstored, as today.

**Cut** from the draft, as smaller than the requirement needs: the `learning_significance` table, `split-by` (a significant feature already stops borrowing, and manual split covers R7), hysteresis, confidence tiers, hiding findings after 30 days, the two-workload requirement, collapsing identical partitions, the per-family `learning_features` table, and the `overlap` and `limit_at_start` columns (they fed the cut Slowdown signal). `learning_suggestions` is cut with the suggestions inbox (section 8).

## 4. Learning and adaptive (R1, R2)

Learning is always on. The resource controller (`agent-heavy scheduler`, `scheduler_controller.go`) samples the host and every owned job and records runs in every mode, as it already does (`:475`). This PR set makes that explicit:

- Learning writes runs, features, `host_minutes` and a decision for every candidate in every mode; significance is computed when read.
- The scheduling mode only decides whether the controller may start jobs above the parallel limit. **Fixed** never does. **Adaptive** does when headroom allows (section 5).
- Fixed mode records the decision adaptive would have made, as today's shadow decision. That powers "Adaptive could have started 3 more jobs today".
- The `shadow` ("Learn only") mode is retired (section 14). `scheduling.json` containing `shadow` reads as `fixed`, because that is existing data. The CLI rejects `shadow` with a message that names `fixed`.

## 5. Admission (R4, R5, R6, R11, D1)

**How jobs start.** The floor is fixed mode: the daemon runs up to the parallel limit, with no resource checks. Extras are confident jobs that fit. Above the limit, adaptive starts a waiting job only when the queue is confident about that job and the remaining headroom holds it. Nothing else caps extras. Twenty small known jobs that fit all run, one start every controller interval. Unknown and low-confidence jobs never run as extras; they wait for a floor slot.

### 5.1 Settings

A new Go-owned file `state/resource-settings.json` holds these settings. It is private, has strict keys, and a missing file means defaults. The controller and the worker permit read it, and it changes only through `agent-heavy settings get|set`.

| Key | Default | Range | Meaning |
|---|---|---|---|
| `headroom.memory` | 10 | 5 to 50 | Percent of physical memory kept free, never below 1 GiB. |
| `headroom.cpu` | 10 | 5 to 50 | Percent of cores kept idle. |

`scheduling.json` keeps its two strict keys, so an older worker's permit check still parses it. Today's hard-coded reserve is 15 percent of memory and an 80 percent CPU budget (`newHostHeadroom`, `scheduler.go:255`). The 10 percent defaults follow the owner's example, and ADR 0006 records the change.

### 5.2 Prediction, margin and confidence

`profileEstimate` stays the source of the predicted peak, with today's margins unchanged: 1.25 for exact estimates and 1.5 otherwise (`profiles_prediction.go:188`). The margined peak is the value every fit check uses. The prediction gains a `confident` flag, which is true in either of two cases:

- **Exact.** The source is `variant` and the confidence is medium or high. Today's rules for that are at least 5 successful exact runs in the last 30 days, with the latest run successful.
- **Family.** The source is `family`, the candidate workload itself has at least 5 successful runs from the last 30 days across its variants, counting only parameter-matched runs (section 3.4) when the group has significant features, and the candidate variant's latest run did not fail. Runs of other workloads in the group size the estimate but never count toward confidence: a workload that has never run is not confident however many light siblings its group holds.

The displayed `confidence` grades the same count (medium from 5, high from 12), so `confident` is true exactly when the confidence is medium or high.

Every other estimate, including the prior, is not confident. An active job's reservation is its margined predicted peak, raised while it runs to at least 1.2 times its observed peak, as today.

### 5.3 Floor and extras (R11)

In adaptive mode the parallel limit becomes a guaranteed floor.

- **Below the limit**, the daemon dispatches queued jobs and limit-sharing leases itself, exactly as in fixed mode. Adaptive mode stops stashing queued jobs, so the hold and re-hold code in `SetSchedulingMode` (`scheduler.go:600`) and `Tick` (`scheduler_controller.go:521`) is deleted. Jobs stashed by an older build are re-enqueued once, on the first tick.
- **At or above the limit**, when jobs still wait, the controller may start an extra limit-sharing job through the existing `start` op, with an expiring grant, when section 5.6 admits it. There is no fixed upper bound on extras, apart from the queue's existing job and lane bounds.
- **Pacing.** In one controller interval (about 2 s) the controller starts every confident extra that fits, in queue order. Each admitted extra holds its whole margined predicted peak in the active reservations before the next candidate is judged, so the batch stops at the headroom. The next interval judges them again against a fresh sample. There is no cap: if twenty small jobs fit, twenty start. A lease outside the limit starts one per interval.
- **The worker permit** (`schedulingPermit`, `scheduler.go:432`) changes to match. Without a grant, it applies the fixed rule: fewer sharing members than the limit. With an automatic grant, it rechecks the extra-job rule in section 5.6 instead of the limit.

Justification: limit 2 must run at least two jobs. Fixed mode at the same limit already runs them without resource checks, so adaptive must never do less. Above the limit, the only question is whether the Mac can take a job the queue knows; confidence and measured headroom answer it, so a count cap would only turn away jobs that fit.

When the controller is down or telemetry is stale, adaptive degrades to fixed instead of holding every job. The floor also runs when it breaches the headroom or the Mac is under critical pressure (section 14). The UI then shows "Running over headroom" or the brake and pressure state, and the advisor recommends a lower limit when it recurs.

### 5.4 Swap brake (D1, R6)

Swap is never counted as free memory: available memory stays free plus inactive pages (`monitor_darwin.go:150`). Swap acts as a brake on extras only. The controller evaluates it on every 2 s host sample.

**Engage** when any of these holds:

- the swap-out rate is above 1 MiB/s in one sample (today's threshold, `hostSettled`);
- the swap-in rate is above 4 MiB/s in two consecutive samples;
- swap used grew by at least 256 MiB over the last 60 s.

**Release** only after 30 s in which every sample has a swap-out rate of at most 256 KiB/s and a swap-in rate of at most 1 MiB/s, and swap used grew by at most 64 MiB over the trailing 60 s.

**Restart.** After the controller starts or restarts, the brake is engaged until it has observed one full 60 s window. Missing history never reads as calm.

The 30 s release replaces the 10 s `resourceRecoverySeconds` for swap. Memory pressure other than normal keeps its own existing hold and 10 s recovery. The absolute level of swap used is not a trigger, because macOS keeps stale swap long after pressure ends. The brake state is published in `resource-status.json` and recorded in `host_minutes`.

### 5.5 Unknown and low-confidence jobs

Unknown and low-confidence jobs run only within the floor, exactly as in fixed mode. They are never extras. Extras also need the jobs already running to be measured, because their reservations would otherwise be guesses:

- **Every** active job that is not confident needs a complete measurement. A confident active job, pending grant or extra admitted earlier in the interval that is not yet measured reserves its whole margined predicted peak instead.
- An active job that is not confident also needs at least 3 samples. This keeps today's rule (`scheduler.go:308-321`), under which an unfamiliar job runs alone above the floor.
- If the head waiting job, the first in priority order among limit-sharing candidates, is not confident, no extra job starts behind it. That job waits for a floor slot and then starts by the fixed rule. Starting confident jobs past it would keep it waiting longer and would delay its learning.

### 5.6 Pseudocode

An extra is admitted only when every check below passes.

```text
decide(candidate, host, active, settings, mode):
  if not candidate.sharesLimit:
    return laneRules(candidate)                      # unchanged lane logic
  occupied = sharingRunning + pendingGrants + heldSharingLeases
  if occupied < limit:
    return DAEMON_DISPATCHES                         # floor: fixed rules, leases included
  # extras
  # active includes every extra admitted earlier in this interval, unmeasured
  if not headWaitingSharingJob.prediction.confident: return WAIT("an unfamiliar job is next; it starts in the next free slot")
  if not candidate.prediction.confident: return WAIT("not confident enough to run above the limit")
  if not hostFresh or not host.complete: return WAIT("fresh sample")
  if brake.engaged: return WAIT("swap brake")
  if host.pressure != normal or recovering: return WAIT("memory pressure")
  if any(a in active: not a.prediction.confident and (not a.observed.complete or a.samples < 3)):
    return WAIT("active jobs not yet measured")
  memReserve = max(1 GiB, settings.headroom.memory% * host.totalMemory)
  cpuBudget  = host.cores * (1 - settings.headroom.cpu%)
  # Reserve the full predicted peak of every active job, not only what it uses now.
  otherMem   = host.totalMemory - host.available - sum(a.observed.memory for a in active)
  activeMem  = sum(max(a.predicted.memory, a.observed.memory) for a in active) + heldLeaseMemory
  otherCPU   = host.busyCores - sum(a.observed.cpu for a in active)
  activeCPU  = sum(max(min(cpuBudget, a.predicted.cpu), a.observed.cpu) for a in active) + heldLeaseCPU
  if host.totalMemory - otherMem - activeMem - candidate.predicted.memory < memReserve:
    return WAIT("would leave less than H% memory free")
  if otherCPU + activeCPU + candidate.predicted.cpu > cpuBudget:
    return WAIT("would leave less than H% CPU idle")
  if host.diskFree < max(1 GiB, memReserve): return WAIT("disk")
  return mode == adaptive ? ADMIT : SHADOW_ADMIT
```

The memory check is today's `memoryFits` with growth written out (`scheduler.go:259-279`): free memory minus each active job's remaining growth to its predicted peak. Ordering, lane priority, head-of-line fairness and the 60 s starvation rule in `admit` (`scheduler_controller.go:646`) are unchanged. A lease whose lane shares the limit is part of the floor: the daemon grants it exactly as in fixed mode, with no controller, no reservation check and no pressure check, and it waits for a slot when the floor is full. The controller never starts such a lease above the limit. Leases in lanes that do not share the limit keep the controller's `leaseDecision`, using the new reserve and budget. Held lease reservations still reduce the headroom of later extras.

### 5.7 Code touched

- `internal/backend/scheduler.go`: `hostHeadroom`, `resourceDecision`, `schedulingPermit`, `SetSchedulingMode`.
- `scheduler_controller.go`: `Tick`, `admit`, the brake state, pacing and `host_minutes`.
- `profiles_prediction.go`: the `confident` flag.
- New `resource_settings.go`, plus `settings` in `cli.go`.
- `ResourceDecision` is removed with the signature change. It is exported but used only by `scheduler_test.go`.
- `docs/adaptive-scheduling.md` drops "does not autonomously raise concurrency limits" and documents the floor and extras.

## 6. Queue-length advisor (R12)

The advisor identifies and suggests. It never changes the limit itself. `agent-heavy advice [--json]` works it out when asked, from the history the controller records in every mode; nothing runs on a schedule and no advice is stored. It reads the last 7 days at the most recently recorded parallel limit, and ignores time and jobs at another limit. In adaptive mode that limit is the floor, and the rules are the same.

**Signals**, from `host_minutes` and `run_details`:

- **Full**: of the minutes with queue work, the share with the limit reached and at least one job waiting.
- **Wait**: the 75th percentile (nearest rank) of `started - created` over finished limit-sharing jobs that started at this limit. Only limit-sharing jobs store `created`. A job with neither a sample nor exit usage has no run and is not counted.
- **Queue pressure**: of the minutes at the limit, the share with memory pressure not normal or the brake engaged, **and** queue jobs holding a material share of memory. `queue_memory_max` is the measured memory of running jobs plus the reserved memory of held leases. Material means `queue_memory_max` is at least 25 percent of physical memory, or at least half of the memory in use that minute. The other pressured minutes at the limit are pressure from other apps.
- **Kills**: jobs ending with status 137 (including SIGKILL) while the Mac was under pressure as above: memory pressure not normal or the brake engaged, in the minute of the job's last sample or the one before. A cancelled job is not a kill. **Queue kills** are those where queue jobs held a material share of memory in such a minute.

Physical memory comes from the controller's last host sample in `resource-status.json`.

**Rule**, first match wins:

1. **Keep**, not enough data, under 30 finished limit-sharing jobs or under 2 hours at the limit.
2. **Lower by 1**, to at least 1, when Queue pressure is at least 10 percent or Queue kills is at least 2.
3. **Keep** and free memory elsewhere when pressure from other apps is at least 10 percent of the time at the limit, or at least 2 kills are not queue kills.
4. **Raise by 1**, to at most 8, when Full is at least 20 percent, Wait is at least 60 s, all pressure together is under 2 percent, and Kills is 0.
5. **Keep** otherwise.

**Output** (`wire.Advice`): `action` (`raise`, `lower`, `keep`), `limit` (the limit judged, null without history), a plain-words `reason`, the `signals` (both kill counts), and `otherAppsPressure`, true in the cases of rule 3, also when the queue's own evidence lowers the limit. That flag is how a surface points to the resource hogs of section 7.

**Known limits.** Memory is measured per job process group, so work a job hands to another process (a Docker build in its VM) counts as other apps. Leases count at their reservation, not at what they use.

**Cut** from the draft, per the manager amendments and as smaller than R12 needs: the Slowdown and Fit signals, the hourly run, the confidence label, the report of how often adaptive ran above the limit, the 7-day dismiss memory and inbox entries. PR 5b shows the advice.

## 7. Resource hogs (R13)

**When.** Sampling starts in any of these cases:

- adaptive admission has held waiting jobs on headroom, pressure or the swap brake for at least 2 minutes;
- the floor runs over the headroom (`floorOverHeadroom`, section 5.3).

It samples every 15 s while triggered, and not at all otherwise.

The triggers use PR 3a's headroom settings, floor and swap brake. The third trigger, an open System section, waits for that section (PR 5b).

**How.** A new `census.Apps()` in `internal/census` parses `ps -axwwo pid=,ppid=,pgid=,uid=,rss=,%cpu=,comm=` and `ps -axo pid=,ucomm=`, both run through the existing command helper at the same time. `%cpu` is a decaying average over up to a minute.

- For the 20 largest same-user processes it refines memory with the `proc_pid_rusage` physical footprint, which `monitor_darwin.go` already reads.
- Processes in the queue's owned job groups are excluded and shown as "Queue jobs", which follows the same size threshold as any other group.
- A process that matches no category but descends from an agent session counts toward that session: its MCP servers and tools are usually most of its memory. The suggestion counts sessions, not processes, and a session started by another session counts once.
- A WebKit helper process counts toward the app macOS holds responsible for it, not as a browser.
- CPU is `ps %cpu` as sampled; no history is kept to average it.
- Processes of other users keep the memory and CPU `ps` reports, with no footprint refinement. Bundle names come from `proc_pidpath` for every process.

`comm` is a bare name for some processes and a full path for others, and a process can rewrite it to hold arguments, so it is only matched, never published. For example, Claude Code runs as `~/.local/share/claude/versions/<version>` and as `claude`. Matching therefore uses ordered **path patterns** against the whole `comm`, never the basename alone:

| Category | Path patterns (first match wins) | Suggestion |
|---|---|---|
| Containers and VMs | `*/Docker.app/*`, `*com.docker.*`, `*/OrbStack.app/*`, `*/limactl`, `*/colima`, `*com.apple.Virtualization.VirtualMachine*`, `*/UTM.app/*`, `*/Parallels Desktop.app/*`, `*/VMware Fusion.app/*` | Stop idle containers (`docker ps`, then `docker stop`) or shut down unused VMs. Docker's memory limit is in Docker Desktop > Settings > Resources > Memory. |
| Simulators and emulators | `*/Simulator.app/*`, `*/CoreSimulator/*`, `*launchd_sim*`, `*/Android/sdk/emulator/*`, `*/emulator/qemu/*` | Shut down unused simulators (`xcrun simctl shutdown all`) or emulators (`adb emu kill`). |
| Agent sessions | patterns from the runner registry (section 8.7): built-ins `*/claude/versions/*`, `claude`, `*/bin/claude`, `codex`, `*/bin/codex`, `*/codex/codex` | N sessions use X GiB: close idle sessions. |
| Browsers | `*/Safari.app/*`, `*/Google Chrome*.app/*`, `*/Firefox.app/*`, `*/Arc.app/*`, `*/Microsoft Edge.app/*` | Close unused tabs or windows. |
| IDEs | `*/Xcode.app/*`, `*/Visual Studio Code.app/*`, `*/Cursor.app/*`, JetBrains `*.app/*` bundles; never `*/Xcode.app/Contents/Developer/*`, whose compilers and tools are not the IDE | Pause indexing or close unused projects. |
| Other | the outermost `*.app` bundle name, else the kernel's process name (`ucomm`) | Shown by name only. |

Within a category, processes are grouped by the outermost `*.app` bundle name, or by the category for non-bundle matches. A group is surfaced when it uses at least 1 GiB or 10 percent of memory, or at least one core. The list holds at most the 8 largest groups. Suggestions are copyable text; the app never runs them.

**Privacy.**

- Only category names, bundle names or kernel process names, counts, memory and CPU leave the parser. No arguments, environment, other apps' PIDs or paths are stored or sent. Bundle names come from the kernel's executable path (`proc_pidpath`), never from `comm`.
- The phone snapshot omits hogs until the dashboard shows them (PR 5c).
- The latest snapshot lives only in `resource-status.json` (private) and is never written to history.
- The assist report includes hogs only after consent.

**Acceptance** needs both kinds of fixture: synthetic ones per category, and a real `ps` capture from the owner's Mac, sanitised to replace user names and home paths. The capture must at least produce the Claude Code and Docker or VM groups.

## 8. Agent assist and the agent surface (R14, R28, D2)

PR 4c built the smallest version of D2: (a) a consented **Ask agent** in the native app and (b) a read-only CLI surface. There is no suggestions inbox, no `learning_suggestions` table, no `suggestions submit|list`, no terminal `assist run` and no MCP server. Results live in the sheet for that run only.

### 8.1 Report

`agent-heavy assist report [--json] [--names]` prints the assist report (`wire.AssistReport`, `internal/backend/assist.go`). Text is the default; `--json` prints the typed object. It holds:

- **Machine**: CPU cores and memory (0 and "unknown" in the text form while the resource controller is down), scheduling mode, parallel limit, the memory and CPU headroom, the swap brake (engaged and its reason), whether the floor is over the headroom, and the running and waiting job counts.
- **Advice**: the queue advice with its signals (section 6), without hog names.
- **Hogs**: only categories, summed per category: memory, CPU and process count. No app names.
- **Groups**: the 40 groups with the most runs on the controller's machine. Each has a short id (`g1`), label, project, tool (a known tool or `other`), operation (a short word or `other`), confidence, run and incomplete counts, peak memory and CPU, operator floors and significant features. Each group lists up to 10 workloads with a short id (`w1`), label, features, run counts and peaks.
- **Learning revision.**

**Redaction.** The report copies only the fields named above, so it never holds arguments, paths, environment, executables, usernames, hog names or hashes longer than 8 characters. Features pass only when they match the feature grammar (`flag:-race`, `scope:subset`, `script:test`, `cache:cold`), which has no values. A `script:` feature names a make target or package script, which can name anything, so unless names are included only common names (such as `test`, `build`, `lint`, `start`, `check` and `dev`) pass and others become `script:script-1`. Long `flag:` names can name a customer or project too, so only single-letter flags and a fixed list of common ones (such as `-race`, `--release`, `--no-cache` and `--watch`) pass and others become `flag:flag-1`. Unless names are included, projects, group labels and workload labels are pseudonyms (`project-1`, `group-3`, `workload-7`). The pseudonyms and short ids exist only for that report; nothing stores them. `TestAssistReportRedactsSecrets` seeds secrets in argv, paths, environment values, usernames, projects, labels, make targets, run scripts and hog names, and asserts that none reaches the default report, its text form or the prompt, and that names reveal only projects and labels.

### 8.2 Consent and who may run it

**Ask agent** runs only from the native app. Its button sits in the System section. The sheet (`native/Assist/Assist.swift`) shows:

- the harness picker, when more than one runner has an assist command;
- the exact command line that will run;
- the warning "This is a custom command. It runs with your account's permissions and could change files." for any command that is not a built-in preset;
- the **Include names** toggle, off by default, which prepares the report again;
- the exact text that goes to the harness and its size;
- **Send**.

Nothing is sent without that click, every time. The app starts the harness itself after Send. The CLI has no command that runs a harness, so an agent session cannot start a run, and the phone dashboard has no assist control.

### 8.3 Harness command

- **Command.** Each runner's assist command is an argv array whose executable is an absolute path. No shell is involved: arguments are passed as they are, so shell syntax in one stays text.
- **Presets.** Built-in runners carry no-tools presets, pinned against the CLIs' `--help` on the author's Mac. The harness is found by name in `~/.local/bin`, `/opt/homebrew/bin`, `/usr/local/bin`, then `PATH`; a runner whose harness is missing is not offered.
  - Claude Code 2.1.346: `claude -p --tools "" --safe-mode --strict-mcp-config --disable-slash-commands --permission-mode dontAsk --no-session-persistence --output-format text`. `--tools ""` makes no built-in tool available, `--safe-mode` skips CLAUDE.md, skills, plugins, hooks, MCP servers and custom agents while sign-in keeps working, no MCP server or slash command loads, `dontAsk` denies anything not preapproved, and the session is not saved. `--bare` is not used because it skips OAuth and keychain sign-in.
  - Codex 0.172.0: `codex exec --sandbox read-only --ignore-user-config --ignore-rules --ephemeral --skip-git-repo-check --color never --disable shell_tool --disable unified_exec --disable code_mode_host --disable view_image --disable image_generation --disable apps --disable plugins --disable browser_use --disable computer_use --disable in_app_browser --disable multi_agent --disable memories --disable hooks --disable skill_search --disable tool_suggest --disable remote_plugin --disable in_app_local_automation --disable workspace_dependencies --disable browser_use_external -`. Every feature `codex features list` shows enabled that runs commands or code, reads images, makes images, reaches connectors, plugins, skills, tool suggestions, local automations, workspace dependencies, a browser, other agents, memories or hooks is off; without the user config no MCP server loads; the sandbox stays read-only for anything left.
- **User commands.** A `runners.json` entry may set `assistCommand`: 1 to 32 entries of printable text, each at most 1024 bytes, starting with a cleaned absolute path that is not a shell or launcher (`sh`, `bash`, `zsh`, `dash`, `ksh`, `csh`, `tcsh`, `fish`, `env`, `osascript`, `xargs`, `sudo`). On Windows the file must be an `.exe` (a script is not a program) and the command interpreters (`cmd`, `powershell`, `pwsh`, `wsl`), the script hosts (`wscript`, `cscript`, `mshta`) and the programs that run any command line they are given (`rundll32`, `conhost`, `wt`, `forfiles`, `runas`, `explorer`) count as shells and launchers too, in any case and with or without `.exe`. Validation runs when the registry loads; whether the file is an executable is checked when Ask agent prepares, so an uninstalled harness does not break the registry.
- **Input.** The prompt goes to stdin. It holds fixed instructions, the output contract and the report. The instructions name no platform ("a desktop queue"), because the macOS, Linux and Windows apps send the same text and the golden `assist-prepared.json` must not depend on the OS that wrote it.
- **Environment.** The working directory is a new private temporary directory, removed afterwards. The environment is the supervisor allowlist (`HOME`, `USER`, `LOGNAME`, `TMPDIR`, `LANG`), with `PATH` set to the harness's directory followed by `/usr/bin:/bin:/usr/sbin:/sbin`. On Windows the allowlist has the same meaning in Windows' names (`USERPROFILE`, `USERNAME`, `TEMP` and `TMP`, `LANG` when set, and `SystemRoot`, `APPDATA` and `LOCALAPPDATA`), with `PATH` set to the harness's directory, `%SystemRoot%\System32` and `%SystemRoot%`; the working directory is a new directory whose access list grants only the current user and inherits nothing, and the process is created suspended into a Job Object that ends its whole tree, so it cannot run a line outside it.
- **Limits.** A 5 minute timeout and a 1 MiB stdout cap. The last 2 KiB of stderr is kept for the error message. On timeout, overflow or Stop, the harness's process group is killed (on Windows, the whole Job Object, which also ends with the app).
- **Credentials.** The app stores no API keys. Authentication belongs to the harness.

### 8.4 Output contract

The harness is asked for one JSON object. It may be bare or in a code fence, with text around it; with fences, the last block holding an object wins, and without them the answer must hold exactly one object. The app writes the answer to a private file and `agent-heavy assist parse FILE --json` decodes that object strictly into `wire.AssistResult`, with unknown fields refused and empty arrays treated as absent:

```json
{
  "version": 1,
  "summary": "plain text, at most 2000 characters",
  "suggestions": [
    {
      "kind": "merge | split | label | limit | headroom | pin | note",
      "title": "at most 120 characters, one line",
      "rationale": "1 to 1000 characters",
      "groups": ["g1", "g2"],
      "workload": "w3",
      "label": "Go tests",
      "limit": 2,
      "memoryPercent": 25,
      "cpuPercent": 15,
      "feature": "flag:-race",
      "pin": "significant"
    }
  ]
}
```

- At most 20 suggestions.
- Each kind carries exactly its own fields: merge `groups` [from, into]; split `groups` [group] and `workload`; label `groups` [group] and `label`; limit `limit` (1 to 8); headroom `memoryPercent`, `cpuPercent` or both (5 to 50); pin `groups` [group], `feature` and `pin` (`significant` or `ignored`); note nothing else.
- Ids must have the short-id form. They map back to real ids only inside the app, through the `assist prepare` result; an id the report did not hold cannot be applied.
- A `note` is display-only.
- Invalid output is shown as an error, with the first 2 KiB of the raw answer as plain text. Nothing is applied or stored.

### 8.5 Apply

Each valid suggestion shows its source (the harness name) and, unless it is a note, its effect and an **Apply** button. The effect is built from the suggestion's fields and the report's real labels, projects and settings, never from the harness's words: "Merge ‘A’ (project) into ‘B’ (project)", "Split ‘workload’ out of ‘group’", "Rename ‘group’ to ‘new’", "Limit 4 → 6", "Headroom memory 10% → 15%". A short id the report did not hold shows as an error with no Apply. Merge and split ask the same confirmation as Learning. Each Apply has an icon, help text and a unique accessible name. Title, rationale and summary render with `Text(verbatim:)`. Apply maps each kind to an existing operation the app already calls through the CLI:

- merge: `profiles merge FROM` with `{revision, targetId}`;
- split: `profiles split GROUP` with `{revision, family}`;
- label: `profiles edit GROUP` with `{revision, label}` and the group's current floors;
- limit: `agent-heavy limit N`;
- headroom: `agent-heavy settings set headroom.memory|headroom.cpu PERCENT`;
- pin: `profiles significance GROUP` with `{revision, feature, pin}`. A pseudonymised script or flag feature maps back to the real one through the `features` map of `assist prepare`.

Learning changes carry the report's revision, so a change made elsewhere since the report refuses as stale. The sheet advances its revision only when a response shows exactly its own change (revision plus one). Each suggestion is applied by its own click and once; there is no apply-all. The phone dashboard shows no suggestions and applies none.

### 8.6 Read-only CLI surface

Any harness that can run a shell can use:

- `agent-heavy profiles list|show` (existing);
- `agent-heavy assist report [--json] [--names]`;
- `agent-heavy advice [--json]`;
- `agent-heavy system --json`: the queue, the resource controller (with hogs while resources are short), the advice with hog names and the headroom settings (`wire.System`).

An agent session proposes changes by printing the existing `agent-heavy profiles ...`, `limit` or `settings set` commands for the operator. `assist prepare` and `assist parse` are reads the app uses; neither runs a harness.

### 8.7 Runner registry (R28)

Today the runner list is hard-coded. `internal/backend/integration.go` names `codex` and `claude` at `:206`, `:235` and `:441`, and `native/AgentIntegration.swift:81` throws unless exactly those two come back. PR 4b replaces both with a data table:

- **Built-in entries**:
  - `codex`: `CODEX_HOME`, `AGENTS.md` or `AGENTS.override.md`, and its size limit.
  - `claude`: `CLAUDE_CONFIG_DIR` and `CLAUDE.md`.

  Each later also carries its hog path patterns (PR 4a) and assist preset (PR 4c).
- **User entries** live in `~/.config/agent-heavy/runners.json`. Each has an `id`, `name` and `instructionFile`, plus an optional `homeVariable` and `processPatterns`. The reader is the private integration reader (no symlinks, owned by the user, not group or world writable, 1 MiB limit), decoding is strict (unknown fields, trailing data and `null` are errors), validation runs at load time, and any error exposes only the built-ins plus a reserved `runners.json` error row.
- **Assist command.** PR 4c added the built-in assist presets and the optional user `assistCommand` with its validation (section 8.3).
- `agents install|remove|status --runner ID` works for any entry, and the Swift decoder accepts any list.
- A generic "Other harness" row shows copy-paste instructions (`docs/agents.md`).

The learning identity's incidental environment prefixes (`profiles_identity.go:482`) stay as they are, because changing them would reset exact-variant learning.

## 9. UI (R7, R8, R15 to R17, R20 to R23, D3)

### 9.1 Shell and toolchain

The app stays AppKit-hosted SwiftUI built with plain `xcrun swiftc` (`native/build-library.sh`, `native/build.sh`): Swift 6, deployment target macOS 15, no Xcode project and no asset catalogs. CI and distribution built with Xcode 16.4, which has the macOS 15 SDK. The shell therefore uses `NSVisualEffectView` and SwiftUI materials. Liquid Glass waited for a toolchain bump (section 14). Update (2026-12-13): CI and distribution now build with Xcode 26.6 and still target macOS 15; the SDK adopts Liquid Glass chrome automatically, and explicit adoption is a separate decision.

One main window replaces the queue, learning, updates, integration and remote windows.

- **Chrome**: a full-size content view, a unified title bar that SwiftUI fills through `NSHostingController` scene bridging, and frame autosave.
- **Layout**: a `NavigationSplitView` whose sidebar has the sections **Queue**, **Learning** and **System**, and a **Settings** group with General, Scheduling, Agents, Phone access, About and updates, and Permissions. Queue and Learning show the selected job or group in the window's one inspector column.
- **Pages**: every page starts with the same header: the sidebar name as its title, one line on what it holds and a refresh button (Command-R) that shows progress while its store is busy, at the same inset and width as the page's content. Permissions has no refresh button: it reads nothing. The window title is hidden, so each page is titled once. Hosted views drop their own titles and Done buttons. Opening a page, or the window again, loads its data once.
- **Queue controls**: the status pill (running, paused, draining or unavailable, with the counts), the parallel limit, scheduling mode, drain and refresh sit above the Queue lists, with the memory and CPU meters. Resume and Stop draining are banners in the list, as in the panel.
- **Setup window**: the setup diagnostic window (`Setup/AgentBootstrap.swift`) stays separate, because it runs before the queue exists.

Behaviour:

- **Activation**: the app stays `.accessory` while no main window is open. Opening the main window first calls `setActivationPolicy(.regular)`, then explicitly calls `NSApp.activate()` and `makeKeyAndOrderFront`. The policy switch alone neither activates the app nor brings the window forward, and without these calls the window can open behind the frontmost app. Closing the last titled window switches back to `.accessory`, which takes no activation call, so a Sparkle or setup window keeps the Dock icon while it is open.
- **Reopen**: a reopen from Finder or the Dock (`applicationShouldHandleReopen`) shows the main window, and so does a launch whose open-application event comes from Finder, the Dock or `open`. A launch as a login item (its event carries `keyAELaunchedAsLogInItem`), a direct exec as in the test fixtures, and a relaunch after an update (a pending update drain, or a build that differs from the last launch) stay menu-bar-only.
- **Motion**: one shared spring (`Theme.motion`, `.snappy(duration: 0.25)`), disabled under Reduce Motion. It animates row insertion and removal, banners, the inspector and meters. Counts use `.contentTransition(.numericText())`.
- **Actions**: `QueueAppAction` (Open Agent Queue, Settings…, Quit) builds the status item's menu and the main menu, so names and shortcuts match. Settings opens with Command-comma, from the panel gear and from both menus, at the Settings page last shown or General.

**Owner walkthrough.** PR 5a's acceptance includes a walkthrough by the owner of a 5a build, installed locally. It covers:

- opening the app from Finder and from the menu bar;
- the panel's first click while another app is focused;
- navigating Queue and the inspector;
- Dock and Command-Tab presence;
- Reduce Motion.

The owner's notes are fixed or explicitly deferred before 5b starts.

### 9.2 Interaction rule and shared components

Every list uses one click model (R23):

- **Row click** opens its detail: in the main window, the inspector; in the menu bar panel, the main window at that detail.
- **Actions** are explicit trailing buttons with an icon, help text and an accessible name, and the same actions are in the row's context menu. Rows contain no `Menu` controls.
- **Row states**: hover shows a quaternary fill and selection the accent fill, both across the whole row including its trailing buttons; a press scales the row to 0.98 (not under Reduce Motion), and keyboard focus shows the system focus ring. Start now and Cancel confirm in a card over the whole dimmed window (sidebar, page header and list), which is disabled and hidden from VoiceOver until the card closes.
- **Status words**: a row and its inspector say the same word: the state while a job runs (Leased for a lease holding its slot), Waiting while it waits (the row adds the reason: "Waiting for memory headroom"), the outcome once it finished. `StatusWord` holds these words for every surface. Status colours come only from `Theme.green`, `Theme.orange` and `Theme.red`, tuned per appearance to keep 4.5:1 on the window, the panel and their hover and selection fills; the panel's background is opaque for the same reason. Every duration goes through one formatter ("4m 35s").
- **Empty states**: every list section that is empty, and the panel, shows the same `EmptyState`: a symbol in the rows' glyph column, what is missing and how it fills.
- **Drag and drop** exists only in native Learning (section 9.4), always with a keyboard equivalent.
- **Settings and System pages** share one layout (`PageScroll`): the page inset, content no wider than `Theme.contentWidth` (720 points), and titled `Card`s. Switches trail their row and apply on toggle, and a state is a word in a status colour, never a second circle beside a control. A page's main button is prominent while it can run; while it cannot, it shows secondary text on a quiet fill, because the system's faded disabled buttons measured under 3:1. Links use `Theme.link`, darker than the system blue in light mode, which measured 3.8:1 on cards. Tag chips wrap onto further rows instead of being cut off. A mention of another page is a link that opens it.

Shared code lives in `native/Components/`:

- **Theme**: spacing 4, 8, 12, 16 and 24; radius 6 and 10; the panel width; semantic text styles only; `.monospacedDigit()` for numbers; semantic status colors from the job; the motion constant.
- **Components**: `ClickableRow` with `RowAction` trailing buttons, `StatusGlyph`, `TagChip` and `TagRow`, `Meter` and `HostMeters`, `StatusPill`, `SectionHeader` and `EmptyState` (a symbol, one sentence and, in Queue, a copyable `agent-heavy run` snippet). The job row content (`Queue/JobRows.swift`) is shared by the window and the panel.

The dashboard defines the same tokens as CSS custom properties (`--space-1` to `--space-5`, `--radius-s`, `--radius-m`) and uses the same component class names. This section's token list is canonical for both.

### 9.3 Queue section (R15, R16)

Three sections. Past five waiting jobs the rest fold behind "Show N more waiting", so Finished and its failures stay in reach. The page header has no subtitle there; the lists need the height. The status pill counts the Running list by kind ("3 running · 1 lease · 1 paused · 6 waiting") and names no state while the queue simply runs. "Over headroom" and "Swap brake" are one button beside it that opens System, the meters add the memory pressure word while it is not normal, and a caption names the app using the most ("Using the most: Docker 4 GiB") while the hog list is non-empty. While the queue advice is not Keep and was read at the current limit, a hint ("Advice: lower to 1") sits beside the Parallel menu. Clickable rows end in a faint chevron, and trailing actions show their label beside the icon, as on the phone. Finished words exit 137 as "Killed (exit 137)" and 143 as "Stopped (exit 143)".

- **Running**, with no subtitle (its rows and the pill say it): the elapsed time against the predicted duration in one format ("4m 35s of ~6m"), in orange as "7m 2s, over ~6m" once it runs past it, and live memory against the prediction.
- **Waiting**, "In start order": the position, why the job waits in the admission reason's words, and its memory estimate.
- **Finished**, "Newest first". It replaces "Recent", which showed the first 12 non-active jobs in ID order. It lists every finished job the status reports (the daemon's last 30), sorted by finish time. Rows show the outcome as a word in its colour next to the glyph (Succeeded, Failed with its exit code, Cancelled, Released, or the state's own word such as Expired), how long the job ran and when it finished.

Every row shows its labels as chips: the learned workload group first, accented, then project, branch, a non-default lane, and Lease for leases. After the group come the job's learned operation (unless the group's name already says it, or it is `other`) and its parameter features, from `resources.learning`. Trailing actions:

- Running: Cancel.
- Waiting: Run next, Start now, Cancel. Move to end is in the context menu. A checkbox before each waiting row, while more than one waits, picks jobs that **Move to top** and **Move to end** in a bar below the lists move together.
- Finished: Open log.

The inspector shows the existing `JobDetail`: the command summary, timing, prediction against observed use, the admission reason, a link that opens Learning at the workload, and the log tail.

### 9.4 Learning section (R7, R16)

**Filter bar.** A search field (applied on Return) beside a **Significant** toggle, and menus for project, tool and confidence below it. Each maps to a catalog option from PR 3b (`agent-heavy profiles list --query --project --tool --confidence --significant`), they combine, and changing one lists the first page and keeps the open group. The project menu lists every project, from the catalog's `projects`. The project, operation and group drill-down is gone: the filters replace it.

**List.** One row per workload group (`LearningGroupRow`): its name and confidence word, its tags as chips (project, tool, operation, then each significant parameter as an accented chip with a neutral weight marker, never a warning sign), and its runs, incomplete runs, peak memory and CPU and the date of its last run. Rows follow the click rule: a row click opens the group in the inspector; the trailing button adds it to or removes it from the merge selection; the context menu has the same actions and **Merge Selection into This Group…**. Command-click is the keyboard-and-mouse shortcut for the trailing button. Paging is below the list.

**Inspector.** The window's inspector column, as in Queue:

- the name, confidence, workload and variant counts, the tags and the controller's state;
- the estimate on this Mac, with its confidence, the group's successful runs on this Mac in the last 30 days behind it, and the operator's minimums;
- the runs: successful, incomplete or failed, peak memory and CPU, the last run;
- **Parameters**: one caption on what significance does (jobs with and without the parameter are estimated separately) and why to pin or ignore; then each finding in one sentence ("Runs with it use 2.5× more memory than runs without it (9 against 11 runs)."), its state word in primary text (Significant, Not significant, Pinned as significant, Ignored), and **Pin** and **Ignore**, **Unpin** or **Stop Ignoring** (`profiles significance`);
- the workloads, each with its parameter chips (significant ones marked), its runs and peak, and trailing **Add to merge selection** and **Split into its own group** buttons; a search and paging appear only when the group has more workloads than one page;
- the corrections editor (name and minimums), variants and recent runs in disclosures, **Reset Measurements…** and **Reload Group**.

**Merge and split.** The selection holds groups and workloads across pages, filters and groups. A bar over the list counts it ("To merge: 2 groups and 1 workload") with the rows' own check mark, **Clear** and **Merge…**. Merge opens a sheet that names what moves, asks which selected group to keep and calls `profiles combine` with the reviewed selection. The store refuses a destination that is not in the selection, and sends a workload once when its own group is merged too, neither counting it on its own and marking it as moving with its group. Split and reset confirm in the same sheet. The 32-item limit and the revision checks apply.

**Drag and drop** is a thin layer over the same actions. Dropping a group or workload on a group row, or **Merge Selection into This Group…** in its context menu, adds the items and that group to the selection and opens the merge sheet with that group kept, only once both joined. Dropping a workload on the group's "split it into its own group" zone opens the split confirmation.

**On the phone.** The dashboard mirrors the filters, the group row, the inspector's facts and merge and split, as buttons only and without pins (section 9.9).

**Not built.** The Swift Charts scatter (manager amendment), per-workload drill-in (each workload row already shows its runs and peak), and the single-group "Share learning with…" picker (the selection's merge covers it).

### 9.5 System section (R5, R6, R12, R13, R14)

- **Resources card**: a memory bar and a CPU bar, each split into queue jobs (accent), other apps (grey) and free, with a mark where the headroom starts and the amounts in words below. Memory adds its pressure as a word. The **swap brake** is one line in plain words: "Holding extra jobs" with the controller's reason, "Not needed" while the Mac is not swapping, or "Off in Fixed"; swap used and free disk follow. There is no sparkline. The controller's current reason shows, labelled **Scheduler now** so it is not read as the 7-day advice, only while the controller is unavailable or collecting; otherwise the brake and the notice already say it.
- **Over headroom**: while the floor runs over the headroom, a notice says it in numbers for the resource the status names in `overHeadroom` (memory, including the 1 GiB minimum, CPU or both) ("2 queue jobs are running and 1.2 GiB of memory is free (7%), less than your 10% headroom"), that the guaranteed jobs keep running, and links to Scheduling.
- **Using the most**: the hogs with their category, memory, CPU, process count and suggestion. Rows open nothing, so they are not buttons. While the Mac has room, an empty state says why nothing is listed.
- **Queue advice**: Raise, Lower or Keep with the reason, the 7-day signals in one line, and a pointer to Settings > Scheduling. It suggests only.
- **Ask agent** (PR 4c) sits in the page header before refresh and opens the sheet that shows each suggestion's source (section 8). The suggestions inbox is cut (manager amendment).

### 9.6 Settings section (R21)

Settings opens with Command-comma, from the panel gear and from both menus. Pages, each with the shared header and layout:

- **General**: open at login, a switch over the main app's login item (`SMAppService.mainApp`, through `QueueBackend.loginItem`), with its state in words and, while approval is pending, a button to Login Items settings. Turning it off writes `login-declined` in the state directory before unregistering, and turning it on removes it first; while the marker exists, setup, repair and update runs neither register the login item nor require it. General reads only the login item.
- **Scheduling**: the parallel limit, the scheduling mode in its own card (the same pickers as the Queue header) and the memory and CPU headroom, with every control in one column, whole percents from 5 to 50 in steppers; the store refuses anything else before the backend. The over-headroom notice shows here too. The page is named Scheduling so the sidebar never shows Queue twice.
- **Agents**: the runner registry, one switch per harness with its state as a word (Installed, Not installed) and its instruction path. A switch installs or removes the instructions at once. The 5a page showed a checkbox beside a radio-like status circle.
- **Phone access**: the remote access switch with its state word, the sign-in card with a bordered password field (the 5a grouped form showed no visible input), and the connection steps.
- **About and updates**: the version and the update check.
- **Permissions** (section 9.8).

Every control calls `agent-heavy settings`, `limit`, `scheduling`, `agents` or `agent-remote`, as today.

### 9.7 Menu bar panel (R17, D6)

#112 fixed the cog flash in build 382 and later. The installed build 369 predates that fix. PR 5a still replaces the `NSPopover` and its event machinery (`replayAfterActivation`, the local and global monitors and `menuTrackingDepth`) with a non-activating panel:

- **Window**: an `NSPanel` subclass (`MenuBar/MenuBarPanel.swift`) with `.nonactivatingPanel`, `canBecomeKey` true and `hidesOnDeactivate` false, on a popover material with rounded corners, positioned under the status item.
- **Dismissal**: one global mouse monitor closes it on a click in another app; another window of this app becoming key, Escape and the status item also close it. Another app taking focus does not.
- **Size**: 360 points wide and sized to its content; the job list scrolls past 400 points.
- **Contents**: the status pill, memory and CPU meters, the Resume and drain banners, up to 5 running rows, the waiting count as a row that opens the main window and, while jobs failed in the last hour, "N failed recently" as a row that opens Queue at Finished, both under the scrolling list so a long Running list never hides them; the pill's pressure button opens System, **Open Agent Queue**, the install-update button while one waits, and a gear **button** that opens Settings. It has no SwiftUI `Menu`, so no activation can dismiss one.
- **Status item**: the attention mark also while the floor runs over the headroom or the swap brake holds, and its accessible name says which.

The right-click `NSMenu` with the update items stays. `verifySettingsFirstClick` in `native/tests/MenuBarUITests.swift` is retargeted to the panel's gear.

### 9.8 Permissions (R20)

The app requests nothing at launch. Settings > Permissions explains that macOS may attribute privacy prompts from queued commands to Agent Queue and opens Privacy & Security.

`scripts/build-app.sh` adds usage strings in Rex's pattern, for example: "A command running in Agent Queue wants to access your Documents folder. Agent Queue does not access it itself." They cover Desktop, Documents, removable and network volumes, and Apple Events. Downloads keeps no usage string, because `verify-app` refuses one (the app no longer writes there); macOS still asks with its own wording. The app gets no `com.apple.security.automation.apple-events` entitlement: an ad hoc signed, hardened-runtime probe app without it, launched through Launch Services, spawned `osascript` to query Finder, and macOS showed the consent prompt naming the probe app with its usage string. Whether Allow then lets the command through is an owner walkthrough check. Notifications are not added. The login item state is in Settings > General.

### 9.9 Web dashboard (PR 5c)

`remote/static` mirrors the Mac app's information architecture and copy: the sections **Queue**, **Learning**, **System** and **Settings** as four links in a sticky bar, each with the Mac page's title and one-line subtitle. The address holds the view (`#queue`, `#job/<id>`, `#learning`, `#learning/<id>`, `#system`, `#settings`), so Back and a reload stay in place, and moving closes an open confirmation. A job address without a job number shows **Job not found**, a state the Mac app has no need for. The row model matches section 9.2, dates show an abbreviated date and short time (a group row's last run shows the date only), and `native/tests/fixtures/ui-copy.json` holds the status and outcome words, duration and core formats and the Learning, System and Settings labels that the Swift and dashboard tests both assert. Where the Mac app names its Scheduling page, the dashboard names Settings. The header's **Refresh** reloads the queue and the open section. It uses the layout tokens of section 9.2 as CSS custom properties, keeps text at 4.5:1 or better in light and dark, and confirms in a modal `dialog`.

- **Queue**: the status pill (with "Over headroom" and "Swap brake"), the parallel limit, scheduling mode and drain menus, which apply on choice, memory and CPU meters, the pause, drain and legacy banners with **Resume queue** and **Stop draining**, then Running, Waiting and Finished. A tap anywhere on a row opens the job: its facts, **Run next**, **Move to end**, **Start now** and **Cancel**, the learned group and the log tail. Finished rows have no separate **Open log**, because the row opens it.
- **Learning**: search and the project, tool, confidence and significant filters, applied by the server. `GET /api/profiles` takes `tool`, `confidence` and `significant=true` beside `project` and `query`. A group row shows what the Mac's row shows (section 9.4) and opens the group: the controller's state, the estimate, the runs, parameter findings (read only, with the neutral weight marker), workloads with **Split into its own group**, the name and minimums editor, variants, recent runs, **Reset Measurements…** and **Reload Group**. **Add to merge selection** builds the selection, counted in a bar with **Clear** and **Merge…**; merge asks which selected group to keep and sends a workload once when its own group is merged too. Labels and messages are the Mac app's. There is no drag and drop.
- **System**: read only. Memory and CPU bars split into queue jobs, other apps and free with the headroom mark, the swap brake in plain words, **Scheduler now** with the controller's reason while it is unavailable, the over-headroom notice in numbers, "Using the most" and the queue advice. The notice and the advice link to Settings.
- **Settings**: the Scheduling page's cards: **Parallel jobs**, **Mode** and **Headroom** (whole percents from 5 to 50, checked in the page and on the server, saved with **Save headroom**).

The server adds `GET /api/settings`, `GET /api/advice`, and `POST /api/settings`, `/api/drain` (30, 60, 120 or 240 minutes), `/api/undrain` (keeps a pause) and `/api/resume`, each a fixed controller command. `GET /api/status` now carries `scheduler.hogs` for the System view: the declared hog fields only, and no row whose name holds a path separator. A name is an app or executable name or a category label, never a path or an argument.

Not on the web: assist, **Ask agent**, suggestion apply, significance pins, split-by, the runner registry, phone access settings and the per-workload drill-in. A remote surface that sets or starts a local command would be remote code execution. Every response is validated with the Zod schemas pinned to the golden fixtures (section 11).

The dashboard preview serves the Go golden learning fixtures (`native/tests/fixtures`) in place of its own simulation; merge and split only move groups and workloads enough to show a result.

### 9.10 Source layout

PR 5a moves `native/*.swift` into `native/{Shell,Components,Client,Queue,Learning,System,Settings,MenuBar,Setup,Updates}/` and splits `AgentQueue.swift` along them. The app-level code is in `Shell`, not `App`, because `native/app` holds the entry point and the two names collide on a case-insensitive volume. `build-library.sh` lists those directories explicitly instead of the flat glob. The stores keep `ObservableObject`; moving them to `@Observable` is a separate refactor. User-visible renames from the glossary drift ("profile" to "group", "reservation" to "minimum") land in 5b for native Learning and in 5c for the dashboard.

## 10. In-place updates (R18, R19, D5)

The worker (`agent-heavy execute-attempt`) is already the durable unit:

- It runs in its own process group (`queue_daemon.go:908`).
- It writes output to an append-only log file and publishes its outcome to the queue store.
- It does not watch the lifeline (`cli.go:39`).

The daemon tick already re-verifies running rows with `VerifyGroupIdentity` every 100 ms and settles dead ones (`queue_daemon.go:1023-1056`). The real gaps are the unclean-restart rule that pauses the queue (`queue_daemon.go:261`) and the ADR 0004 idle gate that avoids it. Sparkle and the DMG stay unchanged (R18).

### 10.1 Sequence

1. **Gate.** Sparkle downloads and verifies the update. `shouldPostponeRelaunchForUpdate` calls the gate in `native/AgentUpdates.swift`. Only the user-initiated relaunch takes this path. Install-on-quit takes the paused restart instead: `updater(_:willInstallUpdateOnQuit:immediateInstallationBlock:)` declines Sparkle's immediate-install offer, so there is no drain or prepare and the next daemon comes up paused. The app may stay closed longer than the marker's expiry, so a marker written for an install on quit would be expired or stale by the time a daemon could use it.
2. **Drain.** The gate runs the existing `QueueUpdateDrain.begin()`. This closes intake, and the `update-drain.json` marker binds the drain to this flow.
3. **Prepare.** The gate runs `agent-heavy update-restart prepare --json`, which sends a new `prepare-restart` op to the daemon. The daemon:
   - Stops dispatching new attempts. This is an in-memory flag, not the persisted Paused status.
   - Refuses (`ready: false`) while any row is in phase `starting`, because `recover()` fails `starting` rows with 125. It also refuses until a resumed daemon has finished its own adoption. The CLI waits up to 30 s for it to accept.
   - Writes `state/update-restart.json` with `WritePrivate`: `{version: 1, boot, daemonPid, daemonBirth, build, preparedAt, expiresAt}`. `build` is the daemon's own build number, and `expiresAt` equals the drain expiry.
   - Returns `ready` once no row is starting. The CLI (`update-restart prepare --json`) polls `prepare-restart` every 200 ms for up to 30 s, because the daemon never blocks. If rows are still `starting` after 30 s, the CLI sends `cancel-restart`, which resumes dispatching, and refuses, and the gate retries once a minute. `build` is read from the installed `~/.local/share/agent-heavy/build-info.json`; when it is unknown the daemon reports `adoptable: false` and writes no marker, so the restart takes the paused path.
   - Resumes dispatching and deletes the marker when the gate calls `update-restart cancel`, or by itself after 10 minutes without exiting. This lets the queue continue when Sparkle's install is cancelled or fails (`sessionEnded(failed: true)`) or the app never quits.
4. **Quit.** Sparkle terminates the app. The supervisor sends SIGTERM to the daemon and scheduler as today. The daemon leaves `dirty=1` because jobs are active.
5. **Relaunch.** Sparkle replaces the bundle and relaunches. Setup (`install --app-bundle`) finds no running daemon and completes; PR #116 keeps it from blocking on interrupted-job markers.
6. **Validate the marker.** The new daemon starts with `dirty=1`. It skips the Paused transition only when the marker is valid:
   - it is a private regular file owned by the account;
   - it has the same boot UUID and has not expired;
   - its `daemonPid` and `daemonBirth` are no longer alive, per census;
   - its version is understood;
   - its `build` is within this daemon's adoptable range (section 10.3).

   Otherwise the daemon pauses, as today.
7. **Re-adopt.** Running rows are counted and verified by the existing tick path. The exit code always comes from the store: the worker's published outcome, or 125 with "worker lost during update" when the worker is gone without publishing. D5 also mentioned `kqueue` `NOTE_EXITSTATUS`. It is cut as unnecessary: the tick already notices a dead worker within 100 ms, and the worker's own wait status is not the job's exit code.
8. **Delete the marker.** The daemon deletes it after its first successful tick, logging "Resumed after update: N running jobs re-adopted". A daemon that crashes before that tick finds the marker again on its supervised restart.
9. **Release the drain.** The relaunched app runs the existing `QueueUpdateDrain.release()`, which undrains only its own drain. Queued jobs dispatch and new submissions are accepted.
10. **Censor learning.** The scheduler restarts. Runs that spanned the gap are marked incomplete under the existing censoring rule, so learning stays honest.

### 10.2 What callers experience

- An attached `agent-heavy run` caller sees the existing notice "queue daemon not responding (drain); still waiting for job N". During the drain the outage bound does not start (`queue_outage.go`, `hold`).
- It keeps tailing the job's log file by offset, so output written during the gap arrives.
- It reconnects to the new daemon and exits with the job's own status.
- New submissions during the gap wait (`--on-drain wait`, the default) and enter the queue after undrain.
- The added latency is the relaunch plus setup, typically a few seconds.

### 10.3 Compatibility rules

ADR 0005 records these rules, and review enforces them.

- **Adoptable builds.** The daemon has a constant, `minimumAdoptableBuild`: the first build that writes the marker. It is raised whenever a change breaks the rules below. A marker whose `build` is unknown, older than that constant or newer than the daemon falls back to the paused restart.
- **Queue store schema.** `ensureQueueSchema` rejects any `user_version` other than 1 or 2 (`queue_store.go:44`). An old worker would therefore fail to publish to a bumped store, so queue-store migrations must be additive at the same version. A migration that cannot be additive raises `minimumAdoptableBuild`.
- **Socket operations.** Daemon socket operations stay backward compatible from `minimumAdoptableBuild` onward, because an attached caller is the previous build's client.
- **Replaced bundle.** A running old worker must not execute files from the replaced bundle. PR 2 verifies this with a test that replaces the bundle directory under a running worker. If it fails, PR 2 retains the previous bundle through the existing runtime-generation mechanism (`install_runtime_generations*.go`).

### 10.4 Failure and rollback

- A missing, invalid or unadoptable marker falls back to today's behaviour. The queue comes up paused, and drained callers of queued jobs run their commands directly (`docs/upgrade-recovery.md`).
- A cancelled or failed Sparkle session resumes dispatch through `update-restart cancel` or the 10-minute timeout, and the gate releases its drain.
- A crash-looping new daemon is restarted by the supervisor, while callers stay attached until the drain expires, at most 4 h.
- There is no automatic downgrade. Setup's downgrade refusal is unchanged, and the release page remains the manual path.

### 10.5 Tests

- **Go real-daemon, success path**: a job that prints and sleeps, prepare, SIGTERM the daemon, start a new daemon. The queue is not paused. The job counts against the limit and finishes, and the attached client receives all output and the real exit code. The marker is gone after the first tick.
- **Go, worker lost**: the worker is killed during the gap, so the job reports 125 with the "worker lost" note.
- **Go, invalid markers**: another boot, expired, foreign owner, a symlink, a live old daemon, or a build that is unknown, too old or newer. Each leads to a paused queue.
- **Go, prepare**: it waits out `starting` rows. Cancel and the 10-minute timeout both resume dispatch.
- **Native `UpdateTests`**: the gate drains, prepares and installs without any idle wait. A refused prepare retries. A failed session cancels the marker and releases the drain. The idle-choice alert is gone.
- **Installer test**: setup completes with a live orphan worker and no daemon.
- **Manual evidence on a real Mac**: an update from build N to N+1 through a local appcast while a `sleep 300` job runs, recording the caller's output and exit code.

## 11. Typed wire schema (style gap 1)

`internal/wire/status.go` and `TestStatusContractGolden` are the pattern. PR 1a extends it:

- **Types.** `internal/wire/learning.go` defines the catalog, group detail, member page and regroup preview types.
- **Producers.** The `Object` construction in `profiles_learning.go:108`, `profiles_regroup.go:207` and `learning.go:198` moves to those types. `internal/preview/preview.go` emits them instead of its `map[string]any` fake.
- **Golden test.** `TestLearningContractGolden` writes `native/tests/fixtures/learning-{catalog,detail,members,regroup}.json` and supports `-update`.
- **Characterization.** Before the refactor, the current CLI output is captured as characterization fixtures. The typed output must match them after canonicalisation: both sides are parsed, object keys sorted and numbers normalised, then compared as values. Field order and number formatting may differ; any difference in keys, types or values fails.
- **Swift.** `native/tests/LearningTests.swift` decodes every fixture into the Swift types and asserts that the decoded-and-re-encoded key set equals the fixture's key set.
- **JS.** `remote/static/schema.test.mjs` parses every fixture with `.strict()` Zod schemas.
- **Later PRs.** PR 3a to 3c and 4a to 4c add `system`, `settings`, `advice` and `suggestions` types and fixtures to the same files and tests.
- **Rule.** `AGENTS.md` gains the rule "API shape changes start in `internal/wire` and regenerate the fixtures".

## 12. Cut pass and style adoption (R24, R25, R26)

### 12.1 Procedure

PR 1b implementers read the Teifi sources directly from the local clone the coordinator provides, at `plugins/teifi-dev/agents/cut-pass.md` and `plugins/teifi-dev/rules/teifi.md`, and apply them as written. The clone's path is given in the task brief and is not committed. The repository is private and its text is not vendored here. The only adaptations:

- **Rules files**: "the repo's `CLAUDE.md` and `.claude/rules/`" means this repository's `AGENTS.md`, `CONTRIBUTING.md` and this spec's section 1.
- **Language gates**:
  - Go: `go build ./...`, `go vet ./...` and scoped `go test -p 2 -parallel 2`.
  - Swift: `scripts/test-native.sh`.
  - JS: `npm run lint:web`, `npm run test:web` and `npm run test:browser`.
  - Heavy runs go through `agent-heavy run`.
- **TypeScript checks**: checks written for `as` casts map to unchecked type assertions, ignored errors, `try!` and force unwraps.
- **Order per PR**:
  1. implement;
  2. cut pass;
  3. full gate;
  4. comment strip;
  5. full gate again;
  6. independent Standards and Spec review, with the red-team, happy-path and opposite lenses (unproven findings default to refuted).

  A fix after review re-runs the gate.
- **PR body**: it lists `LoC before -> after` from `git diff --shortstat` and one line per cut.

### 12.2 Scope and exclusions

**PR 1b scope is bounded.** Deletion and inlining of existing code is allowed in:

- `internal/backend/scheduler*.go`, `profiles_*.go`, `learning.go` and `execution.go`;
- `native/tests/`;
- `remote/static/`, `package.json` and `eslint.config.mjs`.

Each cut is backed by a caller grep. Verified cuts:

- the dead `if changed` branch in `SetSchedulingMode` (`scheduler.go:622`);
- the 11 copies of `check(_:_:)` in `native/tests/*.swift`, which become one `TestSupport.swift`;
- the em dash placeholders in `remote/static/app.js:14,301` and `index.html:42`.

Internal renames that remove a collision are allowed. `Drain(path, offset)` in `execution.go:20` becomes `readLogFrom`. User-visible renames wait for PR 5.

**Later PRs cut the code their own change makes obsolete:**

- PR 2: the idle gate and its alert in `AgentUpdates.swift`. `agent-heavy idle` stays, because `drain --wait` shares it.
- PR 3a: the adaptive stash and hold code, `ResourceDecision`, and the `shadow` mode.
- PR 5a: the popover machinery and the four extra windows.

**Never cut:**

- the installer and setup (`install*.go`, preflight, approved repair);
- Sparkle, the DMG and ZIP assets, and `agent-job-queue.json`;
- the launchd plists in `native/LaunchAgents/` that are kept for retirement (the legacy handover finishing code and runtime generations were later retired by ADR 0012);
- ownership and census checks, the lifeline, lifetime locks and private-file checks;
- remote authentication, CSRF and TLS;
- the legacy queue import, and anything a test pins for upgrade compatibility.

### 12.3 Style adoption (R26)

Adopted:

- **Wire schema (gap 1)**: PR 1a.
- **Lint (gap 4, partial)**: lint the web files by glob, and add an em dash check to `queue-tool check-source`. PR 1b.
- **Shared Swift test support (gap 11)**: PR 1b.
- **Glossary (gap 8)**: entries in PR 1a, copy in PR 5a and 5c.
- **`AGENTS.md` (gaps 6 and 13, partial)**: a naming map and "Where code lives", in PR 1a.
- **Swift structure (gaps 5, 10 and 12)**: folders, tokens, shared components and `@Observable` on touched stores, in PR 5a.

Deferred, each as a follow-up issue:

- **Package split and typing (gaps 2 and 3)**: splitting `internal/backend` into packages and typing `Object` everywhere is a multi-PR refactor unrelated to the requested behaviour. Only learning is typed, in PR 1a.
- **Broad tooling (rest of gap 4, gaps 6, 7 and 9)**: golangci-lint, SwiftLint, Prettier, `slog` and `os.Logger`, the error-copy convention and the docs reorganisation. Each touches most files and would bury these PRs.

## 13. PR plan

The stack merges in table order. "Parallel with" means development can start at the same time; a PR still rebases onto its base before review.

| PR | Base | Parallel with | Scope |
|---|---|---|---|
| 1a | `main` | 2, 4b, 5a (shell only) | Typed learning wire schema, glossary entries, `AGENTS.md` rule and map |
| 2 | 1a | 1a | Update re-adopt |
| 1b | 2 | 3a | Bounded cut pass, lint glob, em dash check, Swift test support |
| 3a | 2 | 1b, 3b | Admission: settings, floor, confident extras, headroom, swap brake, retire `shadow` |
| 3b | 3a | 3a | Tags, features, cache state, significance, `host_minutes` |
| 3c | 3b | 4a | Queue advisor |
| 4a | 3c | 3c, 4b | Resource hogs |
| 4b | 1a (rebased into the stack after 4a) | anything after 1a | Runner registry |
| 4c | 4b | 5a | Assist report, consent, harness run, suggestions in the sheet, read CLI |
| 5a | 4c | from 1a onward against fixtures | Shell, tokens, components, Queue section, menu bar panel, permissions |
| 5b | 5a | 5c | Learning, System and Settings sections |
| 5c | 5b | 5b | Web dashboard mirror |

### PR 1a: `refactor(wire): typed learning schema`

- **Areas**: `internal/wire`, `internal/backend/profiles_*.go`, `learning.go`, `internal/preview`, `native/AgentLearning.swift`, `native/tests/LearningTests.swift`, `remote/static/schema.mjs` and its test, `GLOSSARY.md`, `AGENTS.md`.
- **Acceptance**:
  - The canonicalised output matches the characterization fixtures.
  - The golden test fails on drift.
  - The Swift and JS fixture tests pass.
  - The full validation batch passes.
- **Evidence**: the batch log.
- **Risks**: a silent shape change, guarded by the characterization fixtures.

### PR 1b: `refactor: cut pass to the bounded scope`

- **Scope**: section 12.
- **Acceptance**:
  - LoC before and after, with one grep-backed line per cut.
  - An injected em dash fails `check-source`.
  - The full batch passes.
- **Risks**: deleting something reached only by reflection, scripts or tests in another package. The grep covers `scripts/`, `native/`, `remote/` and `cmd/`.

### PR 2: `feat(updates): re-adopt running jobs across an update restart`

- **Scope**: section 10. ADR 0005 is accepted, and ADR 0004 is marked superseded.
- **Areas**:
  - `queue_daemon.go`: the startup marker check, the prepare and cancel ops, and marker deletion after the first tick.
  - New `update_restart.go`.
  - `cli.go`, `native/AgentUpdates.swift`.
  - `docs/updates.md`, `docs/upgrade-recovery.md`.
- **Acceptance**: section 10.5 passes, and the DMG, installer and Sparkle checks are unchanged.
- **Evidence**: test logs and the manual N to N+1 record.
- **Risks**: an old worker or client against new code, and Sparkle replacing the bundle under a running worker.

### PR 3a: `feat(scheduler): headroom admission with a floor and swap brake`

- **Scope**: sections 4, 5 and `agent-heavy settings`. ADR 0006 is accepted. The native and dashboard mode pickers drop "Learn only".
- **Tests**:
  - The decision table, rewritten from `scheduler_test.go`, covering unknown actives and an unknown head job.
  - The brake state machine with timed samples, including restart.
  - Real-daemon tests:
    - the floor runs under pressure and when its jobs alone breach the headroom;
    - a confident job above the limit starts only when its margined peak fits after the active jobs' predicted peaks;
    - more than ten small confident jobs all start above limit 2 within a few controller intervals, and the extras admitted in one interval stop at the headroom;
    - a low-confidence job never starts above the limit and runs in the next floor slot;
    - an unknown head job blocks extras behind it.
- **Evidence**: test logs, plus a 30-minute local run with real builds showing the decisions.
- **Risks**: underestimated peaks above the floor, and the change of the default reserve from 15 to 10 percent.

### PR 3b: `feat(learning): tags and parameter significance`

- **Scope**: sections 3.2 to 3.5.
- **Tests**:
  - Features from real command shapes, including cached and `--no-cache` builds.
  - Significance boundaries: 7 and 8 runs, ratio 1.49 and 1.5, the floor, overlapping quartiles, pins.
  - Borrowing filtered by significant features.
  - Project separation, and an upgrade of an existing store.
- **Risks**: noisy findings, contained by the minimums, the floors, the one-workload guard and pins.

### PR 3c: `feat(scheduler): queue-length advice`

- **Scope**: section 6.
- **Tests**: the advisor rule table and each signal, including pressure from other apps, no data, and both modes.
- **Risks**: thin data on new installs, gated by the minimums.

### PR 4a: `feat(system): resource hogs`

- **Scope**: section 7, including the runner registry's hog path patterns (built-in and user `processPatterns` with validation).
- **Cut or deferred**: the open-System-section trigger and the new views (PR 5b); the headroom setting, floor and swap brake triggers (at the rebase onto PR 3a); `agent-heavy system --json` and hogs in the assist report (PR 4c); hogs in the phone snapshot (PR 5c); CPU history (`ps %cpu` already averages); showing small queue jobs.
- **Tests**: synthetic fixtures per category, and the real sanitised capture.
- **Risks**: path patterns drift as apps change, but the table is data and the "Other" category stays correct.

### PR 4b: `feat(agents): runner registry`

- **Scope**: section 8.7, without the hog patterns and assist command fields.
- **Tests**: an unknown runner round trip, a user registry entry, registry trust and strict-decoding rejections, and Swift decoding of more than two runners.
- **Risks**: existing instruction blocks must keep their markers.

### PR 4c: `feat(assist): consented agent report and suggestions`

- **Scope**: sections 8.1 to 8.6, including the runner registry's assist presets (built-in and user `assistCommand` with validation). ADR 0007 is accepted. Cut by the owner's amendments: the suggestions inbox, `suggestions submit|list`, the terminal `assist run`, phone suggestions and the floor and significance kinds.
- **Tests**:
  - Go (`internal/backend/assist_test.go`, `integration_test.go`): the redaction table; the strict parse (valid answers, the last fenced block, invalid JSON, unknown fields, trailing data, oversized output, every kind's field and range rules); `assistCommand` validation including shell, launcher, control-character, relative-path and length attacks; preset resolution; `assist` usage refusals; the prepare and parse golden fixtures.
  - Swift (`native/tests/AssistTests.swift`): decoding the Go fixtures; the Apply mapping of every kind, and refusal of notes, unknown kinds and ids outside the report; the harness with fake scripts (stdin, empty directory, environment allowlist, no shell, timeout with a child process, oversized output, nonzero exit with stderr, Stop); the store flow (nothing sent before Send, names toggle, revision advance, apply once, invalid answer shown as plain text).
- **Not verified in CI**: a real run of each preset. The presets were read from `claude --help`, `codex exec --help` and `codex features list` only; the probe prompt (ask the harness to create a file, expect an empty directory) is an operator check before release.
- **Risks**: harness flags change, so presets are pinned to the versions above. Prompt injection through report data is limited because the output is data only and each change needs a click.

### PR 5a: `feat(app): single-window shell, Queue and menu bar panel`

- **Scope**: sections 9.1 to 9.3 and 9.7 to 9.10. ADR 0008 is accepted.
- **Not built, as unnecessary for R15 to R17 and R20 to R23**: the command palette, a toolbar search field, a Pause control (Resume stays), Finished filter chips and paging past the status window, and a Dock icon setting.
- **Tests**:
  - Native snapshot tests through `NativeSnapshotRenderer`.
  - Menu bar UI tests on the panel.
  - Activation tests for the policy switch.
  - Bootstrap UI tests, retargeted from the popover to the panel.
- **Acceptance**: the owner walkthrough (section 9.1).
- **Evidence**: before and after screenshots at matching states and sizes (busy and empty queue, panel), in the PR description, not Git.
- **Risks**: size, no Xcode previews, and the macOS 15 SDK ceiling.

### PR 5b: `feat(app): Learning, System and Settings sections`

- **Scope**: sections 9.4 to 9.6. The catalog filters and the `confidence` and `significantFeatures` summary fields come from PR 3b; the advice from 3c; hogs and the brake from 4a; the headroom from 3a.
- **Tests**: the filter options and their combination with search, drag and drop's and the context menu's path into the same combine, its revision and destination checks and the workload de-duplication, pin and clear, settings round trips (headroom read and write, out-of-range refusal, failed save, login item on, off and failed, General reading only the login item), the declined login marker in the app and in setup, chip wrapping and the sidebar's pages.
- **Fixed from the 5a review**: content widths on System and every Settings page (`Theme.contentWidth`); the bare merge checkbox in Learning's list, now a trailing button inside the row; the Agents checkbox beside a radio-like circle, now one switch and a state word; and the Phone access password field, now bordered and labelled.
- **Not built**: the Swift Charts scatter, the swap sparkline, the suggestions inbox and suggestion source display (4c amendment), per-workload drill-in and the single-group share picker.
- **Evidence**: before and after screenshots, light and dark, of Learning (list, filter, selection, merge sheet, inspector with significance), System (normal and under pressure with hogs and advice) and each Settings page, in the PR description, not Git.

### PR 5c: `feat(dashboard): mirror the four sections`

- **Scope**: section 9.9. `GET /api/profiles` gains the `tool`, `confidence` and `significant` query parameters for the catalog filters PR 3b added to the CLI.
- **Cut**: phone suggestion apply, significance pins and split-by (manager amendment); the project and operation drill-down and the per-workload drill-in, as in 5b; the preview's own learning simulation.
- **Tests**: Playwright across the four sections, the filters, merge and split, settings validation, error states, no assist controls, plain-text rendering and contrast; Go tests for the query parameters, the new routes and the hog fields.
- **Evidence**: 390-point screenshots in light and dark, before and after.

## 14. Decisions

Resolved by the manager after the advisor review:

1. **"Learn only" is retired.** Fixed mode records the same shadow decisions, and the UI shows Fixed and Adaptive plus an always-on learning status.
2. **No adaptive ceiling.** The owner overruled the ceiling. Extras have no fixed upper bound. They start only when every check in section 5.6 holds: the job is confident, its margined peak fits the remaining RAM and CPU headroom after the active jobs' predicted peaks, every active job that is not confident is measured, and the swap brake is released. Every extra that fits starts in the same interval, each reserving its whole margined peak before the next is judged.
3. **The floor wins over headroom.** R5 ("keep 10% free at all times") and R11 ("at least the limit in parallel") conflict when the floor jobs alone breach the headroom, or the Mac is under critical pressure. The floor behaves as fixed mode and keeps running. Headroom and the swap brake govern only extras. The status pill, panel and System section show "Running over headroom" and the brake and pressure state, and the advisor recommends a lower limit when queue jobs cause it.
4. **MCP is cut.** The read-only CLI surface (section 8.6) serves every harness that can run a shell.
5. **Materials now, Liquid Glass later**, after a toolchain bump past Xcode 16.4. Update (2026-12-13): the bump to Xcode 26.6 has landed; explicit Liquid Glass styling is still undecided.
6. **The assist report is pseudonymous by default**, covering project names, group labels and workload titles, with one per-run toggle.
7. **Optional cuts are accepted**: no web drag and drop (buttons instead), no drag-to-split-by, no `{promptFile}` argument, no read and write byte columns, and no first-frame cache.
8. **No auto-apply.** The advisor identifies and suggests; the limit changes only by an operator action.

## 15. Open questions

None.
