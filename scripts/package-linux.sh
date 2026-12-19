#!/bin/bash
# Turn the tree scripts/build-linux.sh staged into the .deb and .rpm, with the pinned nFPM.
# Usage: scripts/package-linux.sh [DIST_DIR]
# BUILD_OVERRIDE names another build and writes DIST_DIR/packages-next, the "N+1" the upgrade tests install over N.
# Only DIST_DIR/packages is ever put in a repository.
set -euo pipefail
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
dist=${1:-$root/dist/linux}
nfpm_version=v2.49.2
# shellcheck disable=SC1091
source "$dist/build.env"
build=${BUILD_OVERRIDE:-$BUILD}
out="$dist/packages${BUILD_OVERRIDE:+-next}"
mkdir -p "$out"
for format in deb rpm; do
  # nFPM packs a tree it is given by absolute path or by variable with no files, so the config names ./tree and runs in DIST_DIR.
  # `go run PACKAGE@VERSION` is verified against the Go checksum database and ignores this repository's module.
  (cd "$dist" && PACKAGE_ARCH=amd64 PACKAGE_VERSION=$VERSION PACKAGE_BUILD=$build \
    go run "github.com/goreleaser/nfpm/v2/cmd/nfpm@$nfpm_version" package --config "$root/packaging/linux/nfpm.yaml" --packager "$format" --target "$out/")
done
ls -1 "$out"
