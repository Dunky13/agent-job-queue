#!/bin/bash
# Real desktop sessions for the Linux app, headless, in containers on this machine's architecture (no emulation): the app is built
# from source in the container and installed through the package layout, and a compositor runs beside it. Documented in
# scripts/linux-desktop/README.md. Usage:
#   scripts/linux-desktop.sh image ubuntu|fedora      build the session image (Dockerfile.DISTRO)
#   scripts/linux-desktop.sh up ubuntu|fedora         start its container, build the app in it and install it
#   scripts/linux-desktop.sh session ubuntu|fedora gnome-appindicator|gnome|kde|x11
#   scripts/linux-desktop.sh check ubuntu|fedora      the checks that are the same every time (scripts/linux-desktop/checks.sh)
#   scripts/linux-desktop.sh sh ubuntu|fedora CMD...  a command in the container, as root (session.sh is /opt/aq/session.sh)
#   scripts/linux-desktop.sh down ubuntu|fedora       remove the container
#   scripts/linux-desktop.sh ci                       what CI runs: Ubuntu 24.04, GNOME with AppIndicator, the checks
# CACHE (default ~/.cache/aq-desktop) holds cargo, target, the screenshots (shots/) and, if you built them, agent-heavy and
# agent-remote for this architecture (bin/). BASE overrides the image's base (CI pins it by digest).
set -euo pipefail
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
here=$root/scripts/linux-desktop
command=${1:-}
distro=${2:-ubuntu}
name=${AQ_DESKTOP_CONTAINER:-aq-desktop-session-$distro}
export AQ_DESKTOP_CONTAINER=$name CACHE=${CACHE:-$HOME/.cache/aq-desktop}
case $command in
  image)
    docker build ${BASE:+--build-arg BASE="$BASE"} -t "aq-desktop-$distro" -f "$here/Dockerfile.$distro" "$here" ;;
  up) "$here/up.sh" "$distro" ;;
  session) docker exec "$name" /opt/aq/session.sh start "${3:-gnome-appindicator}" ;;
  check) docker exec "$name" /opt/aq/checks.sh ;;
  sh) shift 2; docker exec "$name" "$@" ;;
  down) docker rm -f "$name" ;;
  ci)
    trap 'docker rm -f "$name" >/dev/null 2>&1 || true' EXIT
    export BASE=${BASE:-} distro=ubuntu
    "$0" image ubuntu
    "$0" up ubuntu
    "$0" session ubuntu gnome-appindicator
    status=0
    "$0" check ubuntu || status=$?
    # The pictures of what the compositor drew, for a person reading a failure (CI uploads the folder; never committed).
    docker exec "$name" /opt/aq/session.sh shot /shots/session.png || true
    exit "$status" ;;
  *) sed -n '2,14p' "$0"; exit 2 ;;
esac
