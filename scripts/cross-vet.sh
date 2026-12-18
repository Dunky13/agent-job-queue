#!/bin/bash
# Vet and build every package, tests included, for each supported target without cgo.
# A Unix-only call outside a unix-tagged file fails here before it reaches a Windows build.
set -euo pipefail
cd "$(dirname "$0")/.."
for target in windows/amd64 windows/arm64 linux/amd64 linux/arm64; do
  echo "cross-vet ${target}"
  CGO_ENABLED=0 GOOS=${target%/*} GOARCH=${target#*/} go build -p 2 ./...
  CGO_ENABLED=0 GOOS=${target%/*} GOARCH=${target#*/} go vet -p 2 ./...
done
