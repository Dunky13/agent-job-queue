#!/bin/bash
# Turn the tree scripts/build-linux.sh staged into the .deb and .rpm, with the pinned nFPM.
# Usage: scripts/package-linux.sh [DIST_DIR]
# BUILD_OVERRIDE names another build and writes DIST_DIR/packages-next, the "N+1" the upgrade tests install over N.
# Only DIST_DIR/packages is ever put in a repository.
set -euo pipefail
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
dist=${1:-$root/dist/linux}
nfpm=$(bash "$root/scripts/nfpm.sh")
# shellcheck disable=SC1091
source "$dist/build.env"
build=${BUILD_OVERRIDE:-$BUILD}
# A build that is not publishable (a pull request) is a semver prerelease, which nFPM writes as 0.1.0~ci.N: it sorts
# below every release of the version, so it can never outrank one.
package_version=$VERSION package_release=$build
[[ $PUBLISHABLE == 1 ]] || { package_version=$VERSION-ci.$build; package_release=1; }
out="$dist/packages${BUILD_OVERRIDE:+-next}"
mkdir -p "$out"
stage=$dist
if [[ -n ${BUILD_OVERRIDE:-} ]]; then
  # shortcut: a trailing zero byte makes N+1's binaries differ from N's, as a rebuild does, so the package manager
  # really replaces the files under the running app; rebuild the binaries per build when WP13 needs real build mismatch.
  stage=$dist/next
  rm -rf -- "$stage" && mkdir -p "$stage" && cp -a "$dist/tree" "$dist/licenses" "$stage/"
  for binary in "$stage"/tree/usr/bin/*; do printf '\0' >>"$binary"; done
fi
for format in deb rpm; do
  # nFPM packs a tree it is given by absolute path or by variable with no files, so the config names ./tree and runs in DIST_DIR.
    (cd "$stage" && PACKAGE_ARCH=amd64 PACKAGE_VERSION=$package_version PACKAGE_BUILD=$package_release \
    "$nfpm" package --config "$root/packaging/linux/nfpm.yaml" --packager "$format" --target "$out/")
done
ls -1 "$out"
