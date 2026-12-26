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
- **`ResumeAll` leaves a count of 1 behind.** It is one `ResumeThread` per thread (below), so it leaves the pause's count at 0 for a thread the pause suspended once, which `TestWindowsSuspendNeverSuspendsAThreadTwice` shows it does. `TestWindowsResumeAllResumesWhatItCanReachAndNamesTheRest` covers a resume that cannot reach a process.
- **A thread created between the snapshot and the resume.** The job is fully suspended when `ResumeAll` takes its snapshot, so nothing is being created; and a thread the pause missed would read 0, not 1.
- **The return value of `ResumeThread` is not looped on.** It was, before the follow-up below; it no longer is, on purpose.

## The fix

The fixtures that tests read suspend counts of now run with `GODEBUG=asyncpreemptoff=1` (`withoutAsyncPreemption`, in the backend and the `winproc` tests). The runtime then preempts cooperatively only, never with `SuspendThread`, so every count a test reads is the daemon's or the test's own. The setting reaches the counter grandchild through the worker's environment.

Two tests guard it, so it cannot be dropped quietly: `TestWindowsFixturesDoNotSuspendTheirOwnThreads` (backend) and `TestWindowsCountersDoNotSuspendTheirOwnThreads` (`winproc`) have the counter write the `GODEBUG` it runs with and require `asyncpreemptoff=1`. They fail without the environment setting.

No sleeps, retries or timeouts were added or lengthened. The guard tests do not poll: the counter says what it runs with before it opens its count file, and each test reads the answer once after the counter has counted (the wait the other tests already make).

The setting is scoped to the fixtures whose counts are read: the ticker and its counter in the backend tests (`startFixtureProcessIn`, used by `startTicker`), and the counter processes in the `winproc` tests (`addTo`, whose spawner passes it to its counters). The other fixtures (ctrl-break delivery, supervision, the daemon) run with the production runtime. Production never sets it.

## The semantics, as decided in review

The first version of this change accepted that `ResumeAll` (the resume after a daemon restart) drives every thread's count to zero. The review found that this is a product risk, not a test detail, so it is changed here.

- **`ResumeAll` calls `ResumeThread` once per thread**, which takes back the pause's own count and no more; a thread that someone else also holds suspended stays suspended. It counts a thread as started when the previous count was 1.
- **Why.** The Go runtime preempts a thread with `SuspendThread`, `GetThreadContext`, `SetThreadContext`, `ResumeThread`, and the .NET runtime stops threads for a collection the same way. A pause can freeze that sequence midway, which leaves the target at count 2 (the pause's and the runtime's). Clearing it to 0 can run the target before the runtime's own thread continues, and that thread then writes a stale instruction and stack pointer into a thread that is running: a crash or silent corruption in `agent-heavy execute-attempt` or in any Go or .NET program in the job. This also removes the earlier accepted limit that a resume "starts a thread something else suspended", a process its parent created suspended included.
- **What it relies on, both tested:** the pause suspends each thread once (`TestWindowsSuspendNeverSuspendsAThreadTwice`), and a second pause is refused (`TestWindowsPauseAndResumeAreRefusedOutOfOrder`). The job is fully suspended when `ResumeAll` takes its snapshot, so no thread is created after it.
- **Tests:** `TestWindowsResumeAllTakesBackOnlyThePausesCount` (a thread held by someone else survives it at count 1, every other thread reads 0; it replaces the test that paused twice and needed one resume, which encoded the old behaviour) and, through the daemon, `TestWindowsResumeAfterADaemonRestartLeavesAnOutsideSuspension`.
- **The tradeoff that remains, and how it is bounded.** Repeating `ResumeAll` after a partial failure would take a second count from a thread the first call already resumed, which loses an outside suspension if one is held on it by then. The daemon prevents that: it keeps the ids of the threads a resume has already taken the pause's count from (`group.resumed`, from `ResumeAll`'s `done` map or from the failed exact resume's `Suspension.Resumed`) and a retry skips them (`TestWindowsResumeAllResumesWhatItCanReachAndNamesTheRest`). The ids are kept in the daemon's memory, so a daemon that restarts between a failed resume and its retry loses them; that is the edge left, and persisting the ids in the row's held state would close it, at the cost of more code than a double restart in the middle of a failed resume justifies. A thread id that was reused by a new thread is skipped on the retry, which is harmless: that thread has no pause count to take. A thread that someone else suspends after the pause and before the resume is indistinguishable from the pause's count and loses one.
- The pause never suspends a thread twice (tracked by thread id across rescans), fail-closed Job Object verification and the pinned handles are unchanged, and the exact resume with the held `Suspension` is one `ResumeThread` per `SuspendThread`.

## Not verified

- Nothing here ran on Windows. `GOOS=windows go vet ./internal/... ./cmd/...` is clean and the Windows test binaries cross-compile. The new tests, and the claim that the flake is gone, are verified only by the `windows-2022` and `windows-2025` jobs; a flake this rare is not proved gone by one green run.
- If the failure comes back with `asyncpreemptoff=1` in effect, the cause above is wrong and the next place to look is whatever else suspends a thread in the job (the runner's antivirus, for one).
