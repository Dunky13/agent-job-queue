#!/bin/bash
# On the host: start (or reuse) the session container for one distribution, with the caches mounted, copy the sources in, and build
# and install the app there. Usage: up.sh ubuntu|fedora   (AQ_DESKTOP_CONTAINER names the container)
# CACHE (default ~/.cache/aq-desktop) holds cargo, the target directories, the Go binaries built for this architecture (bin/) and the
# screenshots (shots/); none of it is in the checkout.
set -euo pipefail
distro=$1
here=$(cd -- "$(dirname -- "$0")" && pwd)
cache=${CACHE:-$HOME/.cache/aq-desktop}
name=${AQ_DESKTOP_CONTAINER:-aq-desktop-session-$distro}
mkdir -p "$cache"/{cargo,target-"$distro",bin,shots}
if ! docker inspect "$name" >/dev/null 2>&1; then
  docker run -d --init --name "$name" --shm-size=256m \
    -v "$cache/cargo":/cargo -v "$cache/target-$distro":/target -v "$cache/bin":/heavybin:ro -v "$cache/shots":/shots \
    "aq-desktop-$distro" sleep infinity >/dev/null
fi
docker start "$name" >/dev/null
"$here/sync.sh" "$name"
# Mesa for the software renderer; the images are minimal.
if [[ $distro == ubuntu ]]; then
  docker exec "$name" bash -c 'dpkg -s libgl1-mesa-dri >/dev/null 2>&1 || { apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends libgl1-mesa-dri libegl-mesa0 libglx-mesa0 libgbm1 xdg-utils >/dev/null; }'
fi
docker exec "$name" /code/scripts/linux-desktop/stage.sh
docker exec "$name" mkdir -p /opt/aq && docker exec "$name" cp -a /code/scripts/linux-desktop/. /opt/aq/
