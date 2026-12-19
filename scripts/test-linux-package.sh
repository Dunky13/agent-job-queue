#!/bin/bash
# Install, launch, upgrade and remove smoke test of the Linux packages in one distribution's container (ADR 0016,
# WP11). Usage: scripts/test-linux-package.sh IMAGE [DIST_DIR]
#   IMAGE     ubuntu:*, debian:*, fedora:*, almalinux:* or archlinux:*, each pinned by digest in CI.
#   DIST_DIR  the output of scripts/build-linux.sh and scripts/package-linux.sh for builds N and N+1 (default dist/linux).
# Ubuntu and Debian take the .deb, Fedora and EL the .rpm, Arch the PKGBUILD scripts/linux-aur.sh generates.
# Needs docker; the app itself is built on a native runner beforehand, not here.
set -euo pipefail
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
[[ $# -ge 1 && $# -le 2 ]] || { echo 'Usage: test-linux-package.sh IMAGE [DIST_DIR]' >&2; exit 2; }
image=$1
dist=$(cd -- "${2:-$root/dist/linux}" && pwd)
case ${image%%@*} in
  ubuntu:*|debian:*) kind=deb ;;
  fedora:*|almalinux:*) kind=rpm ;;
  archlinux:*) kind=arch ;;
  *) printf 'Unsupported image: %s\n' "$image" >&2; exit 2 ;;
esac
mkdir -p "$dist/aur"
# --init keeps the test off PID 1. A systemd-less container has no login session: the script creates what one provides.
docker run --rm --init -v "$root":/src:ro -v "$dist":/dist:ro -v "$dist/aur":/out \
  "$image" bash -euo pipefail /src/scripts/test-linux-package-inner.sh "$kind"
