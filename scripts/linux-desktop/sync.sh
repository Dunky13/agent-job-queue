#!/bin/bash
# On the host: copy what the app's build needs into the container as /code. A bind mount of the checkout shows a file that grew
# since the container started cut off at its old length (Docker Desktop's file sharing), so the sources are copied, not mounted.
# Usage: sync.sh CONTAINER
set -euo pipefail
root=$(cd -- "$(dirname -- "$0")/../.." && pwd)
# macOS's tar carries extended attributes the container's tar warns about for every file; GNU tar has no such option to give.
xattrs=()
if [[ $(tar --version 2>/dev/null) == *bsdtar* ]]; then xattrs=(--no-xattrs --no-mac-metadata); fi
docker exec "$1" mkdir -p /code
COPYFILE_DISABLE=1 tar "${xattrs[@]}" -C "$root" --exclude='linux/target' -cf - linux design native/tests/fixtures native/Setup packaging/linux docs/screenshots VERSION scripts/linux-desktop \
  | docker exec -i "$1" tar --warning=no-unknown-keyword -C /code -xf -
