#!/bin/bash
# Go tests on Windows without the race detector (it needs cgo and a C toolchain there).
# Tests that need the Windows process model are listed in scripts/windows-skipped-tests.txt.
set -euo pipefail
cd "$(dirname "$0")/.."

if [[ $# -ne 1 ]]; then
  printf 'Usage: %s [backend|other]\n' "$0" >&2
  exit 1
fi
module=github.com/Dunky13/agent-job-queue
skipped=$(grep -v '^#' scripts/windows-skipped-tests.txt | cut -f1 | grep . | paste -sd '|' - || true)
skip=(-skip '^$')
if [[ -n "$skipped" ]]; then skip=(-skip "^($skipped)\$"); fi
case "$1" in
  backend) go test -p 2 -parallel 2 "${skip[@]}" "$module/internal/backend" -timeout 15m ;;
  other)
    # Tooling tests cover the macOS signing and release scripts, which have no Windows form.
    packages=$(go list -p 2 ./cmd/... ./internal/... ./remote/static | grep -v -e "^$module/internal/backend\$" -e "^$module/internal/tooling\$")
    # shellcheck disable=SC2086
    go test -p 2 -parallel 2 "${skip[@]}" $packages -timeout 15m
    ;;
  *) printf 'Usage: %s [backend|other]\n' "$0" >&2; exit 1 ;;
esac
