---
status: proposed
---

# Adaptive admission keeps operator headroom, brakes on swap and never runs fewer jobs than the limit

Adaptive scheduling used a fixed reserve (15 percent of memory, at least 1 GiB, and an 80 percent CPU budget) that nobody could change. It treated the parallel limit as a ceiling, so under pressure it could run fewer jobs than fixed scheduling. Only the swap-out rate gated admission. The owner asked for a headroom percentage he sets, for swap to count in a defined way, and for adaptive to run at least the limit (R4 to R6, R11).

The decision:

- **Headroom.** The operator sets a percentage of memory and of CPU that admission keeps free. Both default to 10 percent, and memory never drops below 1 GiB. Swap is never counted as free memory.
- **Swap brake (D1).** Swap is a separate brake. It engages on a swap-out rate above 1 MiB/s, a sustained swap-in rate above 4 MiB/s, or swap growth of 256 MiB within a minute. It releases after 30 calm seconds, and it starts engaged until the controller has observed a full minute.
- **Floor.** The parallel limit is a floor. Below it the daemon dispatches exactly as in fixed mode, and adaptive no longer stashes queued jobs.
- **Extra capacity.** Above the floor, the controller starts one more job per tick, up to an adaptive ceiling. The ceiling defaults to `min(8, limit + 2)`.
  - The job must be a known workload, and every active job must be fully measured with at least 3 samples.
  - An unknown job at the head of the queue blocks extra starts behind it, so it takes the next floor slot.
  - The host sample must be fresh, pressure normal and the brake released.
  - The job's predicted peak, with today's 1.25 or 1.5 margin, must leave the headroom free.
- **Learning in every mode.** Fixed mode records the decisions adaptive would have made, and the separate "Learn only" mode is retired.

The thresholds and pseudocode are in the [spec](../specs/learning-adaptive-redesign.md#5-admission-r4-r5-r6-r11-d1).

## Consequences

- Adaptive scheduling never runs fewer jobs than fixed scheduling at the same limit. When the controller is down, adaptive degrades to fixed instead of holding everything.
- Adaptive may now raise concurrency above the operator's limit, up to the ceiling. This reverses the old contract in `docs/adaptive-scheduling.md` that the controller "does not autonomously raise concurrency limits".
- The default memory reserve drops from 15 to 10 percent and the CPU budget rises from 80 to 90 percent, matching the owner's example. Operators who want the old margins set them.
- The floor runs even under critical memory pressure. The app shows the brake and pressure state, and queue advice recommends a lower limit when queue jobs cause it. Queue advice only suggests; it never changes the limit itself.
- New settings live in `state/resource-settings.json`. `scheduling.json` keeps its two keys so an older worker can still read it.
- A `scheduling.json` written as `shadow` reads as `fixed`.

## Considered options

- **Count swap as available memory, or subtract swap used from headroom.** macOS keeps stale swap for hours, so the level says little about current pressure, while rates and growth do.
- **Keep the limit as a hard ceiling and only hold jobs back.** This contradicts R11 and gives no way to use spare capacity, which R4 asks for.
- **Apply headroom and the brake to every job, including the floor.** This is safer under pressure, but adaptive could then run fewer jobs than fixed, which the owner ruled out.
