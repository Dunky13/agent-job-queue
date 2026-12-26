# Windows: a suspend count left after a resume (a flaky test)

Follows [WP4c](wp4c-windows-pause-hogs.md), which added pause and resume of a running job on Windows.

## The failure

`TestWindowsResumeAfterADaemonRestartStartsTheJob` failed once on windows-2022 in an unrelated PR (run 51885381392, job 160414802161):

```text
worker_pause_windows_test.go:216: after the resume: thread 4524 has suspend count 1, want suspended=false
```

The test pauses a running job, makes the daemon forget its held threads (a simulated restart), resumes, and requires every thread of the worker and its counter to be running. One thread read 1.

## Root cause

Not a double suspension in the daemon, and not a thread the resume misses. The count the test read was the Go runtime's own.

The worker and the counter in the test are Go processes. On Windows the Go runtime preempts a goroutine by suspending the thread it runs on: `preemptM` in `runtime/os_windows.go` calls `SuspendThread`, `GetThreadContext`, maybe `SetThreadContext`, then `ResumeThread`. It does so when `sysmon` finds a goroutine that has run more than 10 ms (a goroutine that was running when the pause stopped its thread looks, once the pause ends, as if it had run for the whole pause, because `sysmon` was stopped too and measures from before it), and when a garbage collection stops the world. For the few microseconds between that `SuspendThread` and `ResumeThread` the thread's suspend count is 1. The test reads counts by suspending each thread once more and reading the previous count, and it reads right after the resume, so it can land in that window.

Why this test, and rarely: it holds the pause for longer than the others (after the pause it reads every thread's count, which suspends and resumes each one), which makes the "ran for over 10 ms" case likely when a goroutine was mid-run, and a window of microseconds makes a failure rare.

This is an inference from the failure and the runtime source. It was not reproduced, and could not be: there is no Windows machine here.

### Candidates ruled out in the code

- **The pause suspends a thread more than once.** A pass skips the threads the `Suspension` already holds, by thread id (`s.seen`), and the thread handle it holds keeps the id from being reused. A thread that refused or had ended is never recorded, so it is never counted twice. `TestWindowsSuspendNeverSuspendsAThreadTwice` now counts `SuspendThread` calls per thread over a pause that runs several passes (a process joins during the first) and requires one call per thread; it also requires one `Resume` to leave no count.
- **`ResumeAll` leaves a count of 1 behind.** It calls `ResumeThread` until the previous count is 1 or less, up to 128 times, which brings any count to zero. `TestWindowsResumeAllEndsEverySuspendCount` already pauses twice and needs one `ResumeAll`; `TestWindowsResumeAllResumesWhatItCanReachAndNamesTheRest` covers a resume that cannot reach a process.
- **A thread created between the snapshot and the resume.** The job is fully suspended when `ResumeAll` takes its snapshot, so nothing is being created; and a thread the pause missed would read 0, not 1.
- **The return value of `ResumeThread` is not looped on.** It is (`previous > 1` continues).

## The fix

The fixtures that tests read suspend counts of now run with `GODEBUG=asyncpreemptoff=1` (`ownThreadsOnlyEnvironment` in the backend tests, `environment` in the `winproc` tests). The runtime then preempts cooperatively only, never with `SuspendThread`, so every count a test reads is the daemon's or the test's own. The setting reaches the counter grandchild through the worker's environment.

Two tests guard it, so it cannot be dropped quietly: `TestWindowsFixturesDoNotSuspendTheirOwnThreads` (backend) and `TestWindowsCountersDoNotSuspendTheirOwnThreads` (`winproc`) have the counter write the `GODEBUG` it runs with and require `asyncpreemptoff=1`. They fail without the environment setting.

No sleeps, retries or timeouts were added or lengthened.

## The semantics, as decided

- After a daemon restart the daemon owns every suspension in the Job Object it verified, so `ResumeAll` drives each thread to zero (a loop on the previous count, bounded at 128). Unchanged.
- The pause never suspends a thread twice (tracked by thread id across rescans). Unchanged, now tested.
- The exact resume, with the held `Suspension`, has no double count: one `ResumeThread` per `SuspendThread` it made, in `Suspension.Resume`. It is covered by the new `Resume` check above and by `TestWindowsResumeStartsOnlyWhatThePauseStopped`.
- Fail-closed Job Object verification and pinned process handles are untouched.

## Known limit this exposed

A real worker is a Go process too (`agent-heavy execute-attempt`), and the same preemption can be in flight when a pause freezes it: its thread is between `SuspendThread` and `ResumeThread` with a count of 1, and the pause makes it 2. An exact resume is right (it takes the pause's one, and the runtime's own `ResumeThread` takes the other). A `ResumeAll` after a daemon restart takes both, so the runtime then calls `SetThreadContext` on a thread that is running again. The window is the time between two calls in the runtime, the pause has to land in it, and only the restart path is affected, so it is left as it is; it is why the exact path is preferred and why `ResumeAll` is described as the fallback.

## Not verified

- Nothing here ran on Windows. `GOOS=windows go vet ./internal/... ./cmd/...` is clean and the Windows test binaries cross-compile. The new tests, and the claim that the flake is gone, are verified only by the `windows-2022` and `windows-2025` jobs; a flake this rare is not proved gone by one green run.
- If the failure comes back with `asyncpreemptoff=1` in effect, the cause above is wrong and the next place to look is whatever else suspends a thread in the job (the runner's antivirus, for one).
