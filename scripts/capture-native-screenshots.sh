#!/bin/bash
# Capture actual native views with inert, public sample jobs.
set -euo pipefail
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
temporary=$(mktemp -d)
trap 'rm -rf "$temporary"' EXIT
output="$root/docs/screenshots"
mkdir -p "$output"
# The same entry point as the app, linked against the library flavour with the snapshot hooks.
bash "$root/native/tests/build-test.sh" "$temporary/AgentQueue" "$root/native/app/AgentQueueMain.swift"
# Keep elapsed labels readable: shift the recorded times to now only after the build, which takes minutes, so the running
# job's elapsed time is the recorded 1m 35s and not what the build added to it.
(cd "$root" && go run -p 2 ./cmd/queue-tool shift-fixture --input "$output/native-fixture.json" --output "$temporary/fixture.json")
"$temporary/AgentQueue" --fixture "$temporary/fixture.json" \
  --snapshot "$output/mac-queue.png" --snapshot-menu
# The running job's detail beside the page, light and dark, in the locale and zone the Windows capture runs in (en-US, UTC): its
# job-detail captures pair with these.
for appearance in light dark; do
  TZ=UTC "$temporary/AgentQueue" -AppleLanguages "(en)" -AppleLocale en_US --fixture "$temporary/fixture.json" \
    --snapshot "$output/mac-job-detail-$appearance.png" --snapshot-appearance "$appearance" --snapshot-detail 101
done
"$temporary/AgentQueue" --fixture "$temporary/fixture.json" \
  --snapshot "$temporary/confirmation.png" --snapshot-confirmation start \
  --verify-confirmation-navigation "$temporary/navigation.json"
cp "$temporary/confirmation.png" "$output/mac-start-now.png"
"$temporary/AgentQueue" --fixture "$temporary/fixture.json" \
  --snapshot "$output/agent-integration.png" --snapshot-agent-integration
