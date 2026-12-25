#!/bin/bash
set -euo pipefail
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"
bash scripts/lint.sh
go run -p 2 ./cmd/queue-tool tokens --check
go run -p 2 golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./cmd/agent-heavy ./cmd/agent-remote ./cmd/queue-tool
# Run the partitions hosted CI requires. -timeout applies per package, so one go test over
# internal/backend and internal/tooling cannot fit in 12 minutes. The drivers keep -race, two
# workers and that budget per partition, and together cover every Go package exactly once.
bash scripts/test-go-runtime.sh core-1
bash scripts/test-go-runtime.sh core-2
bash scripts/test-go-runtime.sh core-3
bash scripts/test-go-runtime.sh https
bash scripts/test-go-tooling.sh 1
bash scripts/test-go-tooling.sh 2
bash scripts/test-go-tooling.sh 3
bash scripts/test-go-tooling.sh macos
bash scripts/build-go.sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -p 2 -trimpath -o build/queue-preview-linux ./cmd/queue-preview
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -p 2 -trimpath -o build/queue-tool-linux ./cmd/queue-tool
bash scripts/cross-vet.sh
npm run test:web
npm run test:browser
bash scripts/test-native.sh
# The Windows app's portable core: contract, CLI client and mark tests. The WinUI app builds in hosted CI only.
# The repository's global.json pins one SDK without roll forward, so another SDK cannot build it.
pinned_sdk=$(sed -n 's/.*"version": *"\([^"]*\)".*/\1/p' global.json)
installed_sdks=
if command -v dotnet >/dev/null 2>&1; then installed_sdks=$(dotnet --list-sdks); fi
if grep -q "^${pinned_sdk} " <<<"$installed_sdks"; then
  dotnet test windows/AgentQueue.Core.Tests
else
  echo "The .NET SDK ${pinned_sdk} (global.json) is not installed: the Windows app tests run in hosted CI only (windows-app-tests)."
fi
scripts/build-app.sh
scripts/test-installer.sh "dist/Agent-Queue-$(cat VERSION)-universal.zip"
bash scripts/test-dmg.sh "dist/Agent-Queue-$(cat VERSION)-universal.dmg" --finder-layout
