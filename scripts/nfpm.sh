#!/bin/bash
# Print the path of the pinned nFPM release binary, downloaded once and checked against its SHA-256. The binary
# needs no Go toolchain, so go.mod's Go version does not limit which nFPM can be used (v2.49.2 builds with Go 1.27.4+).
# Linux x86_64 only, like the packaging jobs. Usage: "$(scripts/nfpm.sh)" package ...
set -euo pipefail
version=2.49.2
sha256=494554fc9105c0bcea5c5e8e6cb9b4ac155ff5b22f27501c9e9e8d8803ca1c15
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
target=${NFPM_CACHE:-$root/build/nfpm}/$version
if [[ ! -x $target/nfpm ]]; then
  [[ $(uname -s)-$(uname -m) == Linux-x86_64 ]] || { echo 'nfpm.sh runs on Linux x86_64 only' >&2; exit 1; }
  mkdir -p "$target"
  archive=$(mktemp "$target/download.XXXXXX")
  trap 'rm -f -- "$archive"' EXIT
  curl --fail --silent --show-error --location --proto '=https' --max-time 300 \
    "https://github.com/goreleaser/nfpm/releases/download/v$version/nfpm_${version}_Linux_x86_64.tar.gz" -o "$archive" >&2
  [[ $(sha256sum "$archive" | cut -d' ' -f1) == "$sha256" ]] || { echo "nFPM $version checksum mismatch" >&2; exit 1; }
  tar -xzf "$archive" -C "$target" nfpm
fi
printf '%s\n' "$target/nfpm"
