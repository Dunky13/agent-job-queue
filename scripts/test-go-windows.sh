#!/bin/bash
# Go tests on Windows without the race detector, which needs cgo and a C toolchain there.
# Tests that cannot run on Windows yet are listed in scripts/windows-skipped-tests.txt.
# The log is verbose, ends with a summary, and fails if a TestWindows* test did not run.
set -euo pipefail
cd "$(dirname "$0")/.."

if [[ $# -ne 1 ]]; then
  printf 'Usage: %s [backend|other]\n' "$0" >&2
  exit 1
fi
module=github.com/Dunky13/agent-job-queue
# Tooling tests cover the macOS signing and release scripts, which have no Windows form.
all=$(go list -p 2 ./cmd/... ./internal/... ./remote/static | grep -v -e "^$module/internal/tooling\$")
case "$1" in
  backend) packages="$module/internal/backend" ;;
  other) packages=$(grep -v -x "$module/internal/backend" <<< "$all") ;;
  *) printf 'Usage: %s [backend|other]\n' "$0" >&2; exit 1 ;;
esac

names=$(grep -v '^#' scripts/windows-skipped-tests.txt | cut -f1 | grep . || true)
# A skipped name that no longer exists would hide nothing, so it must be removed.
# shellcheck disable=SC2086
listed=$(go test -p 2 -list '^Test' $all | grep '^Test')
for name in $names; do
  grep -qx "$name" <<< "$listed" || { printf 'Skip list names a test that does not exist: %s\n' "$name" >&2; exit 1; }
done
skip=(-skip '^$')
if [[ -n "$names" ]]; then skip=(-skip "^($(paste -sd '|' - <<< "$names"))\$"); fi

log=$(mktemp)
trap 'rm -f "$log"' EXIT
status=0
# shellcheck disable=SC2086
go test -p 2 -parallel 2 -v "${skip[@]}" $packages -timeout 15m 2>&1 | tee "$log" || status=${PIPESTATUS[0]}

passed=$(grep -c '^--- PASS: ' "$log" || true)
skipped=$(grep -c '^--- SKIP: ' "$log" || true)
failed=$(grep -c '^--- FAIL: ' "$log" || true)
printf 'Windows %s summary: %s passed, %s skipped inside tests, %s failed, %s excluded by name\n' "$1" "$passed" "$skipped" "$failed" "$(grep -c . <<< "$names" || true)"
# shellcheck disable=SC2086
# TestWindowsAlone* tests change the machine (the clock) and run in their own step, scripts/test-go-windows-clock.sh.
required=$(go test -p 2 -list '^TestWindows' $packages | grep '^TestWindows' | grep -v '^TestWindowsAlone' || true)
for name in $required; do
  if grep -q "^--- PASS: $name " "$log"; then
    printf 'Windows test ran and passed: %s\n' "$name"
  else
    printf 'Windows test did not run and pass: %s\n' "$name" >&2
    status=1
  fi
done
exit "$status"
