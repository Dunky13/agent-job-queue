#!/bin/bash
# Print the path of the pinned nFPM release binary. The release archive is downloaded once and its SHA-256 is checked
# on every call, so a tampered cache is never run. The binary needs no Go toolchain, so go.mod's Go version does not limit
# which nFPM can be used (v2.49.2 builds with Go 1.27.4+). Linux x86_64 only, like the packaging jobs.
# Usage: "$(scripts/nfpm.sh)" package ...
set -euo pipefail
version=2.49.2
sha256=494554fc9105c0bcea5c5e8e6cb9b4ac155ff5b22f27501c9e9e8d8803ca1c15
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
target=${NFPM_CACHE:-$root/build/nfpm}/$version
archive=$target/nfpm.tar.gz
verified() { [[ -f $1 && $(sha256sum "$1" | cut -d' ' -f1) == "$sha256" ]]; }
[[ $(uname -s)-$(uname -m) == Linux-x86_64 ]] || { echo 'nfpm.sh runs on Linux x86_64 only' >&2; exit 1; }
mkdir -p "$target"
if ! verified "$archive"; then
  download=$(mktemp "$target/download.XXXXXX")
  trap 'rm -f -- "$download"' EXIT
  curl --fail --silent --show-error --location --proto '=https' --max-time 300 \
    "https://github.com/goreleaser/nfpm/releases/download/v$version/nfpm_${version}_Linux_x86_64.tar.gz" -o "$download" >&2
  verified "$download" || { echo "nFPM $version checksum mismatch" >&2; exit 1; }
  mv -f -- "$download" "$archive"
fi
# Extracted from the verified archive each time, into a temporary file moved into place whole.
extract=$(mktemp -d "$target/extract.XXXXXX")
trap 'rm -rf -- "$extract"' EXIT
tar -xzf "$archive" -C "$extract" nfpm
mv -f -- "$extract/nfpm" "$target/nfpm"
printf '%s\n' "$target/nfpm"
