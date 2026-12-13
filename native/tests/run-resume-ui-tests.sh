#!/bin/bash
# Only injected controllers and public jobs are used; no live queue or setup runs.
set -euo pipefail
root=$(cd -- "$(dirname -- "$0")/../.." && pwd)
[[ $# == 1 ]] || { printf 'Usage: %s OUTPUT_DIRECTORY\n' "$0" >&2; exit 1; }
mkdir -p "$1"
output=$(cd -- "$1" && pwd)
temporary=$(mktemp -d)
trap 'rm -rf -- "$temporary"' EXIT

bash "$root/native/tests/build-test.sh" "$temporary/after-tests" "$root/native/tests/ResumeUITests.swift" "$root/native/tests/IconServicesWarmup.swift"
"$temporary/after-tests" --fixture "$root/native/tests/fixtures/queue.json" \
  --input "$root/native/tests/fixtures/queue.json" --output "$output/after"
[[ "$(plutil -extract passed raw -o - "$output/after/verification.json")" == true ]]
