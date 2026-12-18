#!/bin/bash
# The Windows test that steps the system clock, run alone so no other test sees the clock jump. It restores the
# clock itself. The hosted runners are elevated, which setting the clock needs; a skip here fails the step.
set -euo pipefail
cd "$(dirname "$0")/.."

log=$(mktemp)
trap 'rm -f "$log"' EXIT
WINPROC_STEP_CLOCK=1 go test -count=1 -v -run '^TestWindowsAloneBootIdentitySurvivesSteppingTheClock$' ./internal/winproc 2>&1 | tee "$log"
grep -q '^--- PASS: TestWindowsAloneBootIdentitySurvivesSteppingTheClock ' "$log" || { printf 'The clock-step test did not run and pass\n' >&2; exit 1; }
