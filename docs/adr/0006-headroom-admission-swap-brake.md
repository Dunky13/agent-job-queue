---
status: accepted
---

# Adaptive admission keeps operator headroom, brakes on swap and never runs fewer jobs than the limit

Adaptive scheduling used a fixed reserve (15 percent of memory, at least 1 GiB, and an 80 percent CPU budget) that nobody could change. It treated the parallel limit as a ceiling, so under pressure it could run fewer jobs than fixed scheduling. Only the swap-out rate gated admission. The owner asked for a headroom percentage he sets, for swap to count in a defined way, and for adaptive to run at least the limit (R4 to R6, R11).

The decision:

- **Headroom.** The operator sets a percentage of memory and of CPU that admission keeps free. Both default to 10 percent, and memory never drops below 1 GiB. Swap is never counted as free memory.
- **Swap brake (D1).** Swap is a separate brake. It engages on a swap-out rate above 1 MiB/s, a sustained swap-in rate above 4 MiB/s, or swap growth of 256 MiB within a minute. It releases after 30 calm seconds, and it starts engaged until the controller has observed a full minute.
- **Floor.** The parallel limit is a floor. Below it the daemon dispatches exactly as in fixed mode, and adaptive no longer stashes queued jobs.
- **Leases.** A lease whose lane shares the limit is part of the floor: the daemon grants it as in fixed mode, with no controller, no reservation check and no pressure check. Leases in lanes outside the limit keep the controller's reservation check, and held reservations reduce the headroom of later extras.
- **Extras.** Above the floor, adaptive runs extra jobs only when it is confident the Mac can handle them. It is fixed mode plus whatever fits in the remaining headroom, with no count cap. An extra starts only when all of these hold:
  - The job is confident: an exact estimate at medium or high confidence, or a family estimate backed by at least 5 recent successful runs of the same workload across its variants, counting only parameter-matched runs. Matched means sharing the job's value for every parameter that significantly changes resource use in its group (spec section 3.4). Runs of other workloads in the group size the estimate but never make it confident.
  - Its predicted peak, with today's 1.25 or 1.5 margin, fits the remaining RAM and CPU headroom after reserving the predicted peaks of all active jobs.
  - Every active job is measured, and any active job that is not confident has at least 3 samples.
  - The swap brake is released, memory pressure is normal and the host sample is fresh.
  - The head waiting job is confident. An unconfident head job blocks extras, so it takes the next floor slot.
- **Pacing.** Superseded: every confident extra that fits starts in the same controller interval, each reserving its whole margined predicted peak before the next is judged, so the batch stops at the headroom. The owner asked that twenty small jobs that fit all run. Originally at most one extra started per interval.
- **Unknown jobs.** Unknown and low-confidence jobs run only within the floor, exactly as in fixed mode.
- **Learning in every mode.** Fixed mode records the decisions adaptive would have made, and the separate "Learn only" mode is retired.

The thresholds and pseudocode are in the [spec](../specs/learning-adaptive-redesign.md#5-admission-r4-r5-r6-r11-d1).

## Consequences

- Adaptive scheduling never runs fewer jobs than fixed scheduling at the same limit. When the controller is down, adaptive degrades to fixed instead of holding everything.
- Adaptive may now run more jobs than the operator's limit, with no fixed upper bound; only confidence and measured headroom limit extras. This reverses the old contract in `docs/adaptive-scheduling.md` that the controller "does not autonomously raise concurrency limits".
- The default memory reserve drops from 15 to 10 percent and the CPU budget rises from 80 to 90 percent, matching the owner's example. Operators who want the old margins set them.
- R5 (keep the headroom free at all times) and R11 (run at least the limit) conflict when the floor's jobs alone breach the headroom. The floor wins and behaves as fixed mode, and the app shows when the floor is running over headroom. The floor also runs under critical memory pressure. The app shows the brake and pressure state, and queue advice recommends a lower limit when queue jobs cause it. Queue advice only suggests; it never changes the limit itself.
- New settings live in `state/resource-settings.json`. `scheduling.json` keeps its two keys so an older worker can still read it.
- A `scheduling.json` written as `shadow` reads as `fixed`.
- Amendment (fan-out flake), the brake's time. The brake measures time on the sampler's steady clock, with the wall clock only deciding whether history is missing. "Missing history" is a sample more than 10 s after the previous one on the steady clock, or a wall clock that ran ahead of the steady one by more than a second. Go's steady clock stops while the machine sleeps on macOS and Linux, so there a sleep of any length is missing history, and a forward step of the wall clock reads the same. On Windows the steady clock counts sleep, so a sleep of under 10 s is not noticed (it was not on the wall clock either); one of 10 s or more still restarts the brake. A wall clock step backwards observed the host throughout and no longer restarts it.
- Amendment (fan-out flake), the brake's samples. The host is sampled, and the brake fed, on the sampler's own schedule (`RunHostSampler`, every `controllerInterval`), not at the start of an admission tick. A tick decides by the latest sample, so nothing an admission tick waits for (coordination locks, daemon requests, the history database) can leave a gap between the brake's samples; the missing-history rule then measures outages of the sampler, which is what a restart means. A tick reads the brake once, and a brake whose last sample is older than the freshness limit reads as engaged (observing): admission fails closed for that tick, the floor is unaffected. `scheduler --once` and tests have no sampler goroutine; the tick takes its own sample.
- Amendment (fan-out flake), the controller's tick. A tick's work is bounded. Every running job's group is sampled together (two process listings per tick, not two per job). A tick waits at most one second for each coordination lock it needs (marker validation, `scheduling.lock`, `lease.lock`). If a lock stays busy for that long the tick skips admission: it grants and starts nothing (fail closed), publishes no status, and logs the skip (at most once a minute per lock); grants already published keep their own 10 s expiry, and the next tick starts on schedule. `scheduler --once` exits non-zero after a skipped tick. A tick also stops issuing starts five seconds after it began; the extras still waiting lose their grants when those expire and are decided again by the next tick. A slow tick logs where its time went (queue view, marker validation, group sampling, profile collection, each lock, the queue snapshot, start requests, history writes).
- Amendment (fan-out flake), workers and locks. Workers no longer hold `lease.lock` while they ask the daemon for the queue: they read it first and run the whole permit check again under the lock. The slot members, which only change under that lock, are counted exactly. What the controller starts while it holds the lock (a held lease counts against the limit through the snapshot) is covered by a lease generation (`lease-generation.json`) that the controller bumps after every start request, under the lock: the worker uses a snapshot only when the generation it read under the lock before the read is the generation it finds under the lock after it, which means no start was made in between. Otherwise it reads again, at most three times per call, and is not admitted this time. The snapshot's other contents (the limit, pauses, submissions) are as old as a daemon round trip, as they always were, because those operations never took the lock. Waiting for a held lock backs off from 1 ms to 20 ms instead of polling every 50 ms. `scheduling.lock` stays held across a submission request: installers and queue changes treat it as "a queue change is running".
- Amendment (fan-out flake), wording. While the brake only watches after a restart, jobs are told so ("Waiting for the swap brake to finish observing") and not that the Mac is swapping.

## Considered options

- **Count swap as available memory, or subtract swap used from headroom.** macOS keeps stale swap for hours, so the level says little about current pressure, while rates and growth do.
- **Keep the limit as a hard ceiling and only hold jobs back.** This contradicts R11 and gives no way to use spare capacity, which R4 asks for.
- **Cap extras with an adaptive ceiling, such as `min(8, limit + 2)`.** The owner rejected it: a count cap turns away small known jobs that clearly fit, and confidence plus measured headroom already bound the risk.
- **Apply headroom and the brake to every job, including the floor.** This is safer under pressure, but adaptive could then run fewer jobs than fixed, which the owner ruled out.
