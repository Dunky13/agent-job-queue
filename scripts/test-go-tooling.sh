#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
# The tests of the macOS signing, notarization and build scripts (TestMacOS*, TestAppleSigning*, TestBuildApp*) run on a Mac,
# where the tools those scripts call exist: `test-go-tooling.sh macos`. Every other test runs on Linux, in three shards:
# `test-go-tooling.sh SHARD`. The two sets partition the package's tests, so none goes unrun.
[[ $# == 1 && ( $1 == 1 || $1 == 2 || $1 == 3 || $1 == macos ) ]] || {
  printf 'Usage: test-go-tooling.sh SHARD (1, 2 or 3) | test-go-tooling.sh macos\n' >&2
  exit 1
}
shard=$1
mac_pattern='^Test(MacOS|AppleSigning|BuildApp)'
package=github.com/Dunky13/agent-job-queue/internal/tooling
# Discover every top-level test, example and fuzz seed. Enumeration failures or
# malformed/duplicate records must stop before any partial suite is executed.
inventory=$(go test -p 2 ./internal/tooling -list .)
tests=()
seen=()
summary=false
while IFS= read -r name || [[ -n "$name" ]]; do
  if [[ $name =~ ^(Test|Example|Fuzz|Benchmark)[a-zA-Z0-9_]*$ ]]; then
    [[ $summary == false ]] || { printf 'Test after enumeration summary.\n' >&2; exit 1; }
    for previous in ${seen[@]+"${seen[@]}"}; do
      [[ $previous != "$name" ]] || { printf 'Duplicate Go test: %s\n' "$name" >&2; exit 1; }
    done
    seen+=("$name")
    case "$name" in Benchmark*) ;; *) tests+=("$name");; esac
  else
    read -r status listed detail <<< "$name"
    if [[ $summary != false || $status != ok || $listed != "$package" || -z $detail ]]; then
      printf 'Unexpected Go test inventory record: %s\n' "$name" >&2
      exit 1
    fi
    summary=true
  fi
done <<< "$inventory"
[[ $summary == true && ${#tests[@]} -ge 3 ]] || {
  printf 'Tooling enumeration requires a complete nonempty three-shard suite.\n' >&2
  exit 1
}
mac=()
portable=()
for name in "${tests[@]}"; do
  if [[ $name =~ $mac_pattern ]]; then mac+=("$name"); else portable+=("$name"); fi
done
selected=()
if [[ $shard == macos ]]; then
  selected=(${mac[@]+"${mac[@]}"})
  [[ ${#selected[@]} -gt 0 ]] || { printf 'No tooling test needs macOS.\n' >&2; exit 1; }
  printf 'Tooling on macOS: %s of %s top-level tests\n' "${#selected[@]}" "${#tests[@]}"
else
  sorted=$(printf '%s\n' ${portable[@]+"${portable[@]}"} | LC_ALL=C sort)
  index=0
  while IFS= read -r name; do
    if (( index % 3 + 1 == shard )); then selected+=("$name"); fi
    index=$((index + 1))
  done <<< "$sorted"
  [[ ${#selected[@]} -gt 0 ]] || { printf 'Empty tooling shard.\n' >&2; exit 1; }
  printf 'Tooling shard %s/3: %s of %s top-level tests (%s run on macOS)\n' "$shard" "${#selected[@]}" "${#tests[@]}" "${#mac[@]}"
fi
printf '  %s\n' "${selected[@]}"
pattern=$(IFS='|'; printf '%s' "${selected[*]}")
go test -p 2 -parallel 2 -race -v ./internal/tooling -run "^($pattern)$" -timeout 12m
