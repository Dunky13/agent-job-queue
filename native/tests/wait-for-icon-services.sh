#!/bin/bash
# Prove the IconServices agent answers before graphical tests need it (see IconServicesWarmup.swift).
# A hosted runner's cold agent can leave an NSAlert blocking the main thread for minutes.
set -euo pipefail
root=$(cd -- "$(dirname -- "$0")/../.." && pwd)
seconds=${1:-300}
temporary=$(mktemp -d)
trap 'rm -rf -- "$temporary"' EXIT
diagnostics() {
  printf 'iconservicesagent processes: %s\n' "$(pgrep -lx iconservicesagent 2>&1 || echo none)"
  launchctl print "gui/$(id -u)/com.apple.iconservices.iconservicesagent" 2>&1 | sed -n '1,12p' || true
}
diagnostics
xcrun swiftc -warnings-as-errors -swift-version 6 -parse-as-library -Onone -target "$(uname -m)-apple-macos15.0" -framework AppKit \
  "$root/native/tests/IconServicesWarmup.swift" "$root/native/tests/IconServicesReadiness.swift" -o "$temporary/IconServicesReadiness"
if ! bash "$root/native/tests/run-with-deadline.sh" 'IconServices readiness' "$((seconds + 30))" "$temporary/IconServicesReadiness" "$seconds"; then
  diagnostics
  exit 1
fi
echo 'Note: each later graphical process may still pay this latency on its first icon lookup (its fixture waits for readiness).'
