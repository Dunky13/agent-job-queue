#!/bin/bash
# Build and test the Linux app on one distribution. Usage:
#   test-linux-app.sh native                 on this machine, which already has the packages
#   test-linux-app.sh debian:13|fedora:latest|archlinux:latest
# A container installs its own GTK 4, libadwaita, Xvfb and Rust, then runs the checks as the
# checkout's owner, not as root.
set -euo pipefail
cd "$(dirname "$0")/.."

if [[ $# -ne 1 ]]; then
  printf 'Usage: %s native|debian:13|fedora:latest|archlinux:latest\n' "$0" >&2
  exit 1
fi
image=$1
if [[ $image == native ]]; then
  exec bash scripts/linux-app-checks.sh
fi
case "$image" in debian:13|fedora:latest|archlinux:latest) ;; *) printf 'Unsupported image: %s\n' "$image" >&2; exit 1 ;; esac

cache=${LINUX_APP_CACHE:-$PWD/.linux-app-cache}
mkdir -p "$cache/cargo" "$cache/target-${image//[:\/]/-}"

# --init keeps the checks off PID 1. Package managers need root, so they run first; cargo and the
# GTK tests drop to the checkout's owner.
docker run --rm --init \
  -v "$PWD":/src \
  -v "$cache/cargo":/cargo \
  -v "$cache/target-${image//[:\/]/-}":/target \
  -e HOST_UID="$(id -u)" -e HOST_GID="$(id -g)" \
  -w /src "$image" bash -euo pipefail -c '
    if command -v apt-get >/dev/null; then
      apt-get update -qq
      DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends \
        build-essential pkg-config libgtk-4-dev libadwaita-1-dev xvfb xauth dbus cargo rustc rustfmt rust-clippy ca-certificates util-linux
    elif command -v dnf >/dev/null; then
      dnf install -y -q gcc pkgconf-pkg-config gtk4-devel libadwaita-devel xorg-x11-server-Xvfb xauth dbus-daemon cargo rust rustfmt clippy ca-certificates util-linux shadow-utils
    else
      pacman -Syu --noconfirm --needed base-devel gtk4 libadwaita xorg-server-xvfb xorg-xauth dbus rust util-linux shadow
    fi
    groupadd -g "$HOST_GID" runner 2>/dev/null || true
    useradd -u "$HOST_UID" -g "$HOST_GID" -m -d /home/runner runner 2>/dev/null || true
    mkdir -p /target/tmp
    chown -R "$HOST_UID:$HOST_GID" /cargo /target
    exec setpriv --reuid="$HOST_UID" --regid="$HOST_GID" --init-groups env \
      HOME=/home/runner TMPDIR=/target/tmp CARGO_HOME=/cargo CARGO_TARGET_DIR=/target CARGO_INCREMENTAL=0 \
      PATH=/usr/local/bin:/usr/bin:/bin bash scripts/linux-app-checks.sh
  '
