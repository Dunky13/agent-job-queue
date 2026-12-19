#!/bin/bash
# Generate the `agent-queue-bin` PKGBUILD for the AUR from a release tarball (ADR 0016). Nothing is pushed: the
# AUR update is a release step with its own SSH key, which the owner sets up (docs/handoffs/wp11-linux-packaging.md).
# Usage: scripts/linux-aur.sh TARBALL OUT_DIR
#   TARBALL   agent-queue-VERSION-BUILD-linux-x86_64.tar.gz from scripts/build-linux.sh; the name carries the version.
#   SOURCE_URL  where makepkg downloads it; default the GitHub release asset of TAG (default build-BUILD-SHA7 of HEAD).
# CI validates the result with makepkg --printsrcinfo and namcap in an Arch container (scripts/test-linux-package.sh).
set -euo pipefail
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
[[ $# -eq 2 ]] || { echo 'Usage: linux-aur.sh TARBALL OUT_DIR' >&2; exit 2; }
name=$(basename -- "$1")
[[ $name =~ ^agent-queue-([0-9]+\.[0-9]+\.[0-9]+)-([1-9][0-9]*)-linux-x86_64\.tar\.gz$ ]] || { printf 'Unexpected tarball name: %s\n' "$name" >&2; exit 1; }
version=${BASH_REMATCH[1]}
build=${BASH_REMATCH[2]}
tag=${TAG:-build-$build-$(git -C "$root" rev-parse --short=7 HEAD)}
url=${SOURCE_URL:-https://github.com/Dunky13/agent-job-queue/releases/download/$tag/$name}
sha256=$(sha256sum "$1" | cut -d' ' -f1)
mkdir -p "$2"
sed -e "s|@VERSION@|$version|" -e "s|@BUILD@|$build|" -e "s|@SOURCE_URL@|$url|" -e "s|@SHA256@|$sha256|" \
  "$root/packaging/linux/PKGBUILD.in" >"$2/PKGBUILD"
printf 'Wrote %s/PKGBUILD for %s-%s\n' "$2" "$version" "$build"
