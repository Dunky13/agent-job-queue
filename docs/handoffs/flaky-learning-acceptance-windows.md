# Flaky TestRealDaemonLearningRunsInEveryModeAndFixedHistoryAdmitsAdaptiveExtras on Windows

Failure: CI run 52066832970, job 160992557966 (Windows tests, windows-2022, shard backend-3) on PR #242, a change that does not touch the scheduler.

## Result

- The assertion was `scheduler_acceptance_test.go` "a finished fixed-mode job did not record a successful run": five fixed-mode jobs recorded `success` as `1,1,0,1,1`. The message was in the log, before the daemon failure dump (which describes hangs and was empty here), but it did not say why a run was not a success.
- Root cause (inferred from the log, not reproduced): a run counts as a success only when the controller saw it without a gap and either sampled it at least twice or it ended within `shortJobSeconds` (one controller interval, 2 s). The test's jobs work for one second and then exit, so how many ticks they meet depends on the speed of the host. On the loaded runner ticks took up to 2.8 s against a 150 ms interval (ticks 28, 29, 30 and 33 took 0.72 s, 1.4 s, 2.8 s and 2.4 s), and a job whose start-to-end took longer than 2 s was seen too few times and was censored. This is the learning rule working as designed (an unobserved run is not evidence), not a product bug, so the product is unchanged.
- Fix, in the test only: every job is held until the controller's record for it (`resource-runs/*.json`) shows `samples >= 2`, then released by its own release file. The command stays byte-identical for every run: the script creates its marker with `mktemp` (a unique token, not the shell pid, which Windows reuses) and waits for `learn.release.<token>`, and the test learns the token from the `learn.started.<token>` marker. The wait also fails at once, with the run records, if a run is already censored, so all runs are one workload variant: the adaptive extra still finds exact-variant history, not a sibling variant's. No timeout was raised and nothing is retried. The test asserts one family and one variant across all rows.
- Reporting: both learning assertions, and the new wait, now print the controller's record of each run (samples, attempts, complete, sampleFailed, latestComplete, duration, peak memory), so a censored run says why.

## Evidence

- History: none of the 14 failed jobs of the 12 failed CI runs checked (main and PR branches, the last 40 runs) failed this test.
- Log timeline: five jobs took 16 s (about 3.2 s per job including launch and polling), and the slowest ticks fall in the second half of the test, where the third job most likely ran. That placement is an estimate.
- macOS: the old test passed 10 of 10; the final test's 20 repeats are in the PR body. macOS cannot show the failure: the worker records peak memory and CPU at exit there, and the runner is not loaded.

## Not verified

- The exact third-job path (too few samples, or a failed sample) is inferred from tick timings, not observed; if the Windows shards still fail, the new message names it.
- Windows behaviour is covered only by CI. Windows workers record no peak memory at exit (`resourceFigures` returns 0), so a Windows job the sampler never sees records no memory and no success. That matches the design and is not changed here.
