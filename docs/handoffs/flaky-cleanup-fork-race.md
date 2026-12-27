# Cleanup fork-race test flake

## Symptom

`TestCleanupLeavesNoForkRaceStraggler` failed once on `macOS tests (macos-15-intel, core-2)` for a PR that does not touch the backend (run 51979461624, job 160712319246):

```
queue_corrupted_unix_test.go:666: cleanup 17: Cannot verify the owned process group; retaining its lock
```

Rounds 1 to 16 passed. The 10.59 seconds for 17 rounds show that no 4 second wait was taken, so the error came from the post-SIGKILL wait (the wait loop is by far the likeliest source; the release check only runs after that loop saw the group gone).

## Root cause: product bug

`Cleanup` verifies the group, SIGKILLs it, then polls `GroupExists` until the group is gone. Darwin answers the zero-signal probe `kill(-pgid, 0)` with EPERM while a group exists but none of its members can be signalled. That holds for zombies and for members still exiting. `groupExistsWith` accepts EPERM as "gone" only when the listing shows nothing but the same zombies (or nothing at all). A group the SIGKILL has just hit, with some members zombie and others still exiting (listed as non-`Z`), matches neither, so it returned the fixed "Cannot verify" error. `Cleanup` returned that error from its wait loop at once and kept the job's lock, although the group was about to disappear. A busy forking job on a slow host can hit this.

Ruled out:

- Pgid reuse: reuse within milliseconds of the kill is implausible. If it happened, the wait still fails closed, or the next step's membership check refuses the group.
- A forked-late member rejected as unknown: the member check lives in `verifyGroupIdentityBoot` and produces a different message ("Process group ownership cannot be verified...").
- A reaped member: the all-zombie and shrinking-zombie cases are already handled by `retainedZombieSubset`.

## Fix

- `groupExistsWith` returns the sentinel `errGroupLivenessUndecided` (same message) for every EPERM verdict it cannot settle, not only the mixed zombie and exiting case: live members of another user, an empty listing whose re-probe is not ESRCH, and an all-zombie listing that changed. Nothing else about the verdict changed: it still never reports the group gone and never lets a caller signal on it.
- `Cleanup`'s post-signal wait moved into `waitGroupDeparture`. An undecided verdict means "still leaving": the existing wait window (4 seconds after SIGKILL) keeps polling. If the window ends undecided, the error is returned and the lock is retained. Any other error still ends the wait at once. Verification before a signal, and the check after a failed signal, are unchanged and strict.

No timeout, sleep or retry count changed. The poll interval and window are the ones that were already there.

Behavior change on every Unix, including Linux: a group that is genuinely foreign or unsignalable (another user's members) now fails after the existing window (`cleanupTermWait` after SIGTERM, 4 seconds after SIGKILL) instead of at once. The outcome is the same error and the same lock retention; the lock is not held during the wait. The optional narrowing (treat EPERM as "leaving" only when every listed member is a zombie or marked exiting) was not added.

## Tests

- `TestGroupLivenessLeavingMembersAreUndecided`: a zombie plus a non-zombie member under EPERM is reported undecided, not gone.
- `TestWaitGroupDepartureOutlastsUndecidedVerdicts`: injected verdicts (undecided, undecided, gone) end without error.
- `TestWaitGroupDepartureFailsClosed`: a group that stays undecided to the deadline returns the error; any other error ends the wait on the first check.
- `TestWaitGroupDepartureLeavesAPresentGroupToTheReleaseCheck`: verdicts undecided and then present to the deadline end the wait without error, and the release check then refuses a live group ("remains; shared slot retained") with its lease still held.

## Not verified

- I could not reproduce the failure locally. On Apple Silicon, 1200 rounds of the flaky test (with and without CPU load) passed before the change.
- The mixed state (zombie members plus members that are exiting but not yet zombie, with no live member, under EPERM) was observed by the independent review's probe on Apple Silicon (Darwin 27): 213 samples in 60 rounds, read through the kernel's process-group listing. It was not observed on macOS 15 Intel, and it is not proven to be the cause of the CI failure; that link rests on the fixed message and the timing.
- Not checked: that `ps` lists an exiting member with a state that does not start with `Z`. It is very likely, since `ps` derives `Z` from the zombie status and shows exiting as a flag.
- Hosted macOS Intel results are listed on the PR.
