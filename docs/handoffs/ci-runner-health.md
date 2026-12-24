# macos-26-intel runner freezes

## Result
- `Native tests (macos-26-intel)` hung seven times in the window 2026-12-14 to 2026-12-24 (435 jobs on that label, about 1.6%; the hangs fell between 2026-12-18 and 2026-12-24). The only other repeats were `ubuntu-24.04` (6 of about 9,200) and one each on `macos-15` and `windows-2025`. `macos-15-intel` (2,446 jobs) and `macos-26` (1,350 jobs) had none.
- Each macOS hang ended at 1500 s (one at 1396 s): the 20 minute job limit plus 5 minutes in which the runner never acknowledged the cancel. A runner that is merely slow acknowledges it at the limit (the 30 minute Linux jobs end near 1815 s). The step timeout and the in-script watchdog, both of which run on the VM, did not fire in run 51574028109. The VM or its agent stopped responding.
- Two hangs were inside `actions/setup-go`, before any test ran, so the tests are not the cause. Healthy macos-26-intel native steps take 305 to 640 s.
- Runs: 50342654317 (setup-go), 50557763632, 50563208217 (1396 s), 51456860531 (setup-go), 51464985044, 51562446146 and 51574028109 (Native regression tests). The upstream report draft covers them.

## Decision
- `native-tests` runs on `macos-26` and `macos-15-intel` (Xcode 26.3, as `native-ui` does) and feeds `ci-required`.
- `.github/workflows/native-tests-intel.yml` ("Native tests (macos-26-intel, informational)") runs the same job on `macos-26-intel` with the same triggers. It is a separate workflow, not a job of `ci.yml`: a failed job would make the CI run's conclusion `failure`, and Distribution and the Linux repositories build only from a successful CI run. As a separate workflow, a freeze is a red check that blocks neither a merge nor a release.
- Exit criterion: delete that workflow when 30 days pass with no 1500 s job on `macos-26-intel`, or when the upstream `actions/runner-images` issue (once filed) is closed as fixed.

## Diagnostics kept on every entry
- Step limits (setup-go 3, cache restore 5, Xcode 3, tests 15 minutes) so a stall inside the job ends with a log.
- `scripts/test-native.sh` leads its own process group, so a child launchd adopted is listed and counted as left behind. It prints a resource line every 30 s (processes, load, swap, free memory) for whoever watches the live log; whether those lines survive a frozen runner is unconfirmed, because the one frozen job examined lost its log. Check the first freeze of the informational workflow and record the answer here. It also records each phase as it starts and ends, and after 780 s dumps process names, the process group and stack samples. The dump stops nothing. Phases, resource lines and the dump upload as `Native-diagnostics-<label>-<attempt>`.
- `internal/tooling/workflow_test.go` pins the limits, the `always()` upload and which native entries are required.
