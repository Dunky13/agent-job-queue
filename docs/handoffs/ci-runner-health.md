# macos-26-intel runner freezes

## Result
- `Native tests (macos-26-intel)` hung seven times between 2026-12-18 and 2026-12-24 (435 jobs on that label in the window, about 1.6%). The only other repeats were `ubuntu-24.04` (6 of about 9,200) and one each on `macos-15` and `windows-2025`. `macos-15-intel` (2,446 jobs) and `macos-26` (1,350 jobs) had none.
- Each macOS hang ended at 1500 s (one at 1396 s): the 20 minute job limit plus 5 minutes in which the runner never acknowledged the cancel. A runner that is merely slow acknowledges it at the limit (the 30 minute Linux jobs end near 1815 s). The step timeout and the in-script watchdog, both of which run on the VM, did not fire in run 51574028109. The VM or its agent stopped responding.
- Two hangs were inside `actions/setup-go`, before any test ran, so the tests are not the cause. Healthy macos-26-intel native steps take 305 to 640 s.
- Runs: 51456860531 (setup-go), 51464985044, 51562446146 and 51574028109 (Native regression tests).

## Decision
- `native-tests` runs on `macos-26` and `macos-15-intel` (Xcode 26.3, as `native-ui` does) and feeds `ci-required`.
- `native-tests-macos-26-intel` ("Native tests (macos-26-intel, informational)") runs the same job and is not in `ci-required`, so a freeze shows as a red check without blocking a merge. Remove it once the image stops freezing.

## Diagnostics kept on every entry
- Step limits (setup-go 3, cache restore 5, Xcode 3, tests 15 minutes) so a stall inside the job ends with a log.
- `scripts/test-native.sh` prints a resource line every 30 s (processes, load, swap, free memory), records each phase as it starts and ends, and after 780 s dumps process names, the process group and stack samples. The dump stops nothing. Phases, resource lines and the dump upload as `Native-diagnostics-<label>-<attempt>`.
- `internal/tooling/workflow_test.go` pins the limits, the `always()` upload and which native entries are required.
