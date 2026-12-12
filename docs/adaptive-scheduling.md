# Resource learning and adaptive admission

## Contract

The queue measures the machine and each owned process group, learns conservative CPU and memory envelopes for recurring jobs in every mode, and in Adaptive mode starts jobs above the parallel limit when it is confident they fit. The operator sets the parallel limit, which is a floor, and the headroom Adaptive keeps free. Fixed scheduling remains the default and runs the limit with no resource checks. Adaptive is Fixed plus whatever fits in the remaining headroom. Changing mode never terminates an active job. The former Learn only mode was retired because every mode now learns; a saved Learn only setting reads as Fixed.

## Workload identity

- A workload family consists of the shared Git repository identity, logical command and repository-relative package or target. Linked worktree paths, branch names and commit hashes do not define the family. Unrelated repositories with the same basename stay separate. Separate clones are not automatically merged by remote URL.
- Variants include meaningful arguments, resource-affecting worker flags, bounded script/configuration and dependency fingerprints, toolchain metadata, source revision and environment provenance. Related variants borrow conservative family evidence instead of losing all learning after a source change. Unknown argument semantics are preserved.
- Optional AGENT_HEAVY_PROFILE names deliberately relate opaque or non-Git workloads. Their contents are hashed and never displayed by the resource API. Cache context is recorded separately; duration predictions remain conservative across observed contexts.

These identities are statistical grouping keys, not reproducible-build or whole-source content hashes. A bounded scan does not read every source file or dependency tree. The controller recomputes neither source nor command content while a job runs. Existing queued jobs without identities migrate from their private acknowledged payloads before admission; unidentified active jobs block new adaptive overlap conservatively.

## Observation and learning

The resource controller is a separate process (agent-heavy scheduler) that the menu bar app starts and supervises, always restarting it when it exits. The Go queue daemon, also supervised by the app, owns jobs independently of the caller. Native Darwin counters provide host CPU intervals, available memory, pressure, swap rates and disk space. Each job's verified process group is sampled for simultaneous physical footprint and observed cumulative CPU and I/O counters. PID birth identities and repeated membership checks prevent attributing a reused process group to an older job. No new privileged service or Python runtime dependency is needed.

CPU-seconds describe total observed computation, while CPU core demand and peak memory inform overlap. Summing simultaneous worker footprints avoids adding unrelated lifetime peaks. Workers born and exited entirely between samples, or peaks entirely between samples, remain invisible; observed totals are lower bounds. Completeness means the required sampled intervals were available, not kernel-enforced lifetime accounting. A sample is complete when it read every process that lasted through it, so workers starting or exiting mid-sample are normal work rather than missing evidence. Native CPU counters are converted from Mach ticks to nanoseconds, because Apple Silicon reports about 41.67 ns per tick and Intel reports 1 ns.

Execution start time is published with the ownership lease. A controller that first observes a job late, lacks its execution start, misses a sampling interval, or crosses sleep/clock discontinuities marks its learning history incomplete. A sample that fails for any other reason counts only if the controller samples the job again, since the final sample of nearly every job races the job's own exit. A failed sample never advances the last observation, so an earlier gap still fails finalization's check against the worker's end. Once the queue reports a job finished, samples only track what still holds its capacity and add nothing to its evidence. Finalization checks the last observation against the worker's recorded execution end, including jobs that finish during an outage, and preserves actual execution duration. Healthy current intervals can recover admission readiness without turning the earlier unobserved work into complete training evidence.

Private SQLite history retains bounded numeric run records and opaque workload identities. Predictions prefer the exact variant, then related family evidence, then a conservative prior. Exact variants need five comparable successful observations within 30 days before lowering the cold-start or family envelope. Family transfers use an extra margin. Underestimates and peaks from failed or incomplete runs raise retained upper evidence without refreshing successful evidence. Old evidence gradually loses confidence. A collector restart, observation gap, cancellation or nonzero exit cannot establish that a job is cheap, and old observation timestamps are preserved across restarts.

Admission decisions are also retained in bounded private SQLite audit history, including numeric predictions and fixed explanation text. Fixed mode records the decision Adaptive would have made (stored as a shadow decision), and Adaptive records its own. Unchanged decisions are coalesced without rewriting their original timestamp. These records support later comparison with measured outcomes without retaining command contents.

The controller adjusts learned resource envelopes within fixed operator constraints. It never changes the parallel limit, the operator's headroom, test-worker counts or commands. Adaptive starts jobs above the limit only under the rules below, and the limit itself changes only by an operator action. Pair-specific interference models, phase forecasts, energy prices and monetary billing are outside this version; measured resource envelopes determine overlap.

## Admission and ownership

**The floor.** Up to the parallel limit, the queue daemon dispatches waiting jobs itself, exactly as in Fixed mode: any queued job, known or unknown, starts when a slot is free, and the controller checks nothing. The floor runs even when its jobs alone leave less than the headroom free and under critical memory pressure. The status then reports `floorOverHeadroom`, and the swap brake and memory pressure state stay visible, so a lower limit can be chosen.

**Extras.** Above the limit, the controller may start a waiting job through an expiring grant tied to the job token, boot and scheduling generation. It does so only when all of these hold:

- The job is confident. An exact estimate is confident at medium or high confidence (at least five successful runs of that exact setup in 30 days, the latest successful). A family estimate is confident when it borrows from at least five successful sibling runs in 30 days and the job's latest run did not fail.
- The head waiting job that shares the limit is confident. An unfamiliar head job holds back every extra behind it, so it starts in the next free floor slot.
- The host sample is fresh and complete, memory pressure is normal and recovered, and the swap brake is released.
- Every running job is measured completely, and a running job that is not confident has at least three samples.
- The job's predicted peak, with the usual margin (1.25 for an exact estimate, 1.5 otherwise), fits the memory and CPU left after reserving the predicted peak of every running job, every pending grant and every held lease, while keeping the operator's headroom free.

At most one extra starts per controller interval (about two seconds), so the next decision sees the started job in a fresh sample. This is pacing, not a ceiling: Adaptive has no fixed upper bound on extras. An older waiting job still reserves the next opportunity after a bounded wait, and higher-priority jobs keep precedence.

**Headroom.** `agent-heavy settings set headroom.memory|headroom.cpu PERCENT` keeps 5 to 50 percent of memory (never less than 1 GiB) and of CPU free, 10 percent each by default. The settings live in the private file `state/resource-settings.json` and apply to the next decision. Swapping never counts as free memory.

**Swap brake.** Swap acts on extras through a separate brake with hysteresis, judged from the controller's host samples. It engages on a swap-out rate above 1 MiB/s in one sample, a swap-in rate above 4 MiB/s in two consecutive samples, or swap used growing 256 MiB over 60 seconds. It releases after 30 seconds in which every sample has a swap-out rate of at most 256 KiB/s and a swap-in rate of at most 1 MiB/s, and swap used grew by at most 64 MiB over the trailing 60 seconds. The level of swap used alone is never a trigger, because macOS keeps stale swap long after pressure ends. After the controller starts, restarts or misses samples, the brake is engaged until it has observed one full 60 second window: missing history never reads as calm. The brake never holds the floor.

The worker rechecks its grant under the existing private ownership lease lock before executing a command: below the limit it passes by the fixed rule, and above it only an unexpired automatic grant whose extra-job rule still holds against the latest status and the current headroom setting. Pending starts reserve capacity until their lease is acquired or the grant expires. Newly acquired but unsampled leases block further starts. Pressure, the brake, stale observations and controller failures revoke or invalidate pending automatic admission. Manual Start now records an explicit override.

Held leases keep their lane reservations, which reduce headroom for every later extra. A queued lease that reserves resources is still admitted by the controller, one per pass, and holds the next slot after it has waited a bounded time.

## Recovery and operator controls

Missing or stale resource telemetry stops extras, and Adaptive behaves as Fixed: the floor keeps running. The UI preserves monitoring failure separately from queue connectivity. Jobs an older build left waiting for adaptive admission are returned to ordinary queue scheduling by the daemon. An intentionally paused queue stays paused. Existing force-start, cancellation, legacy-owner exclusion and daemon crash ownership rules remain in force. Suspending a process would not reclaim its memory, so adaptive admission does not use suspension as recovery.

The app ships the resource modules and a separate bundled resource-controller helper without replacing or restarting a running queue daemon. Local development can run the controller against a deliberately isolated queue with agent-heavy scheduler; in production the app starts it independently of the daemon. Do not point test controllers at the operator's real queue.

## Validation

Focused tests cover worktree identity and variants, sampled counter resets and process churn, censored learning, conservative estimates, bounded private storage, the admission decision table, the swap brake with timed samples and restart, stale grants, generation changes, pressure recovery, concurrent lease observations, fairness, controller restart and mode transitions. Real-daemon acceptance uses private Go daemon instances and simulated resource demand to exercise the floor under pressure, extras that fit and extras that do not, more than ten small known jobs starting above the limit, an unfamiliar head job, headroom settings, learning corrections, controller loss and learning in every mode. Native, browser, schema, API and installer regressions cover the visible controls and packaging. macOS CI runs on Intel and Apple Silicon.
