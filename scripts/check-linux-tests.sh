#!/bin/bash
# Fail when a Linux-only test listed in scripts/linux-required-tests.txt is not compiled in.
# Run on Linux; the shard jobs then run every listed test.
set -euo pipefail
cd "$(dirname "$0")/.."
status=0
while read -r package; do
  # Captured first: grep -q would close the pipe early and pipefail would report a failure.
  listed=$(go test -p 2 -list '^Test' "$package")
  while IFS=$'\t' read -r wanted name; do
    [[ "$wanted" == "$package" ]] || continue
    if grep -qx "$name" <<< "$listed"; then
      printf 'Linux test present: %s %s\n' "$package" "$name"
    else
      printf 'Linux test missing: %s %s\n' "$package" "$name" >&2
      status=1
    fi
  done < <(grep -v '^#' scripts/linux-required-tests.txt)
done < <(grep -v '^#' scripts/linux-required-tests.txt | cut -f1 | sort -u)
exit "$status"
