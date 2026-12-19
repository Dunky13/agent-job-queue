#!/bin/bash
# Go tests on Windows without the race detector, which needs cgo and a C toolchain there.
# Tests that cannot run on Windows yet are listed in scripts/windows-skipped-tests.txt.
# The backend tests run in three shards, balanced by the Windows test durations in scripts/windows-backend-test-weights.tsv.
# The log is verbose, ends with a summary, and fails if a TestWindows* test did not run.
set -euo pipefail
cd "$(dirname "$0")/.."

if [[ $# -ne 1 ]]; then
  printf 'Usage: %s [backend-1|backend-2|backend-3|other]\n' "$0" >&2
  exit 1
fi
module=github.com/Dunky13/agent-job-queue
# Tooling tests cover the macOS signing and release scripts, which have no Windows form.
all=$(go list -p 2 ./cmd/... ./internal/... ./remote/static | grep -v -e "^$module/internal/tooling\$")
case "$1" in
  backend-[1-3]) packages="$module/internal/backend"; shard=${1#backend-} ;;
  other) packages=$(grep -v -x "$module/internal/backend" <<< "$all") ;;
  *) printf 'Usage: %s [backend-1|backend-2|backend-3|other]\n' "$0" >&2; exit 1 ;;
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

# Shards balance measured durations rather than alternate names, so one slow or newly added test cannot move half the
# suite. A test without a measurement counts one second. Only tests the skip list leaves in play are shared out.
select=()
if [[ -n ${shard-} ]]; then
  weights=${AGENT_QUEUE_BACKEND_WEIGHTS:-scripts/windows-backend-test-weights.tsv}
  inventory=$(go test -p 2 ./internal/backend -list '^(Test|Example|Fuzz)' | grep -E '^(Test|Example|Fuzz)[a-zA-Z0-9_]*$')
  inventory=$(grep -v -x -F -f <(printf '%s\n' "$names" "") <<< "$inventory" || true)
  [[ $(grep -c . <<< "$inventory") -ge 3 ]] || { printf 'Backend inventory is too small to shard.\n' >&2; exit 1; }
  chosen=$(printf '%s\n' "$inventory" | LC_ALL=C awk -v weights="$weights" '
    BEGIN {
      FS = "\t"
      while ((status = (getline line < weights)) > 0) {
        if (line == "" || line ~ /^#/) continue
        if (split(line, field, "\t") != 2 || field[2] !~ /^[1-9][0-9]*$/ || field[1] in weight) { print "Invalid backend weight record: " line > "/dev/stderr"; exit 2 }
        weight[field[1]] = field[2]
      }
    }
    { print ($0 in weight ? weight[$0] : 1000) "\t" $0 }' |
    LC_ALL=C sort -t "$(printf '\t')" -k1,1nr -k2,2 |
    LC_ALL=C awk -F '\t' -v want="$shard" '{ part = 1; for (i = 2; i <= 3; i++) if (sum[i] < sum[part]) part = i; sum[part] += $1; if (part == want) print $2 } END { printf "Backend shard weights: %d ms, %d ms and %d ms\n", sum[1], sum[2], sum[3] > "/dev/stderr" }')
  [[ -n $chosen ]] || { printf 'Empty backend shard.\n' >&2; exit 1; }
  while IFS= read -r name; do select+=("$name"); done <<< "$chosen"
  printf 'Backend shard %s/3: %s of %s tests\n' "$shard" "${#select[@]}" "$(grep -c . <<< "$inventory")"
  run=(-run "^($(printf '%s\n' "${select[@]}" | LC_ALL=C sort | paste -sd '|' -))\$")
else
  run=()
fi

log=$(mktemp)
trap 'rm -f "$log"' EXIT
status=0
# shellcheck disable=SC2086
go test -p 2 -parallel 2 -v "${skip[@]}" ${run[@]+"${run[@]}"} $packages -timeout 18m 2>&1 | tee "$log" || status=${PIPESTATUS[0]}

passed=$(grep -c '^--- PASS: ' "$log" || true)
skipped=$(grep -c '^--- SKIP: ' "$log" || true)
failed=$(grep -c '^--- FAIL: ' "$log" || true)
printf 'Windows %s summary: %s passed, %s skipped inside tests, %s failed, %s excluded by name\n' "$1" "$passed" "$skipped" "$failed" "$(grep -c . <<< "$names" || true)"
# shellcheck disable=SC2086
# TestWindowsAlone* tests change the machine (the clock) and run in their own step, scripts/test-go-windows-clock.sh.
required=$(go test -p 2 -list '^TestWindows' $packages | grep '^TestWindows' | grep -v '^TestWindowsAlone' || true)
if [[ -n ${shard-} ]]; then
  # A backend shard owes only the TestWindows tests it was given.
  required=$(grep -x -F -f <(printf '%s\n' "${select[@]}") <<< "$required" || true)
fi
for name in $required; do
  if grep -q "^--- PASS: $name " "$log"; then
    printf 'Windows test ran and passed: %s\n' "$name"
  else
    printf 'Windows test did not run and pass: %s\n' "$name" >&2
    status=1
  fi
done
exit "$status"
