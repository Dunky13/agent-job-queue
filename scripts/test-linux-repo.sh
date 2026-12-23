#!/bin/bash
# The repository key tests (ADR 0016): apt and dnf each refuse repository metadata with a bad or missing
# signature and a package with a bad or missing signature, and install from the good repository, which proves the
# refusals are the signatures' doing. Throwaway keys are generated here, the real key is never used.
# Usage: scripts/test-linux-repo.sh IMAGE   (IMAGE must be pinned by digest in CI; apt for Debian and Ubuntu, dnf for the rest)
# Runs on an Ubuntu host with docker, curl, apt-utils, createrepo-c, rpm, gnupg and python3.
set -euo pipefail
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
[[ $# -eq 1 ]] || { echo 'Usage: test-linux-repo.sh IMAGE' >&2; exit 2; }
image=$1
case ${image%%@*} in
  ubuntu:*|debian:*) client=apt format=deb ;;
  fedora:*|almalinux:*) client=dnf format=rpm ;;
  *) printf 'Unsupported image: %s\n' "$image" >&2; exit 2 ;;
esac
work=$(mktemp -d)
server=
cleanup() { [[ -z $server ]] || kill "$server" 2>/dev/null || true; rm -rf -- "$work"; }
trap cleanup EXIT
repo=$root/scripts/linux-repo.sh
site=$work/site
mkdir -p "$work/keys" "$work/tree/usr/share/agent-queue-keytest" "$site"
for key in good other; do bash "$repo" test-key "$work/keys/$key"; done
# The clients trust the good key only.
gpg --dearmor <"$work/keys/good/public.asc" >"$work/keys/good.gpg"
cp "$work/keys/good/public.asc" "$work/keys/good.asc"

# A tiny package with no dependencies stands for the real ones: what is tested is the signatures.
echo marker >"$work/tree/usr/share/agent-queue-keytest/marker"
cat >"$work/nfpm.yaml" <<'YAML'
name: agent-queue-keytest
arch: amd64
version: 1.0.0
release: "1"
maintainer: Agent Queue <noreply@invalid>
description: Repository key test package
contents:
  - src: ./tree
    dst: /
    type: tree
YAML
mkdir -p "$work/packages"
(cd "$work" && "$(bash "$root/scripts/nfpm.sh")" package --config nfpm.yaml --packager "$format" --target packages/)

sign() { SIGNING_KEY_FILE=$work/keys/$1/private.asc bash "$repo" "${2/dnf/rpm}" "$work/packages" "$work/build-$1"; }
sign good "$client"; sign other "$client"
# Every scenario is a complete repository under $site/NAME, a copy of the good one or of the other key's, then broken one way.
copy() { mkdir -p "$site/$1" && cp -R "$work/build-$2/${client/dnf/rpm}" "$site/$1/"; }
resign() { # the good key signs the repository metadata again, so only the package is at fault
  gpg_home=$work/gnupg; mkdir -p "$gpg_home"; chmod 0700 "$gpg_home"; GNUPGHOME=$gpg_home gpg --batch --quiet --import "$work/keys/good/private.asc"
  GNUPGHOME=$gpg_home gpg --batch --quiet --yes --armor --detach-sign --output "$1/repodata/repomd.xml.asc" "$1/repodata/repomd.xml"
}
copy good good
if [[ $client == apt ]]; then
  dist=apt/dists/stable
  copy bad-metadata good
  sed -i 's/^Suite: stable/Suite: stablf/' "$site/bad-metadata/$dist/InRelease" "$site/bad-metadata/$dist/Release"
  copy unsigned-metadata good
  rm "$site/unsigned-metadata/$dist/InRelease" "$site/unsigned-metadata/$dist/Release.gpg"
  copy wrong-key-metadata other
  copy bad-package good
  # One byte changes in place after the metadata was signed, as on a compromised mirror: the size stays the
  # same, so only the signed SHA-256 can tell.
  python3 - "$(ls "$site"/bad-package/apt/pool/main/*.deb)" <<'PY'
import sys
path = sys.argv[1]
data = bytearray(open(path, "rb").read())
data[len(data) - 8] ^= 0xFF
open(path, "wb").write(data)
PY
else
  copy bad-metadata good
  sed -i 's/<revision>/<revision>9/' "$site/bad-metadata/rpm/repodata/repomd.xml"
  copy unsigned-metadata good
  rm "$site/unsigned-metadata/rpm/repodata/repomd.xml.asc"
  copy wrong-key-metadata other
  # Packages signed by the other key, unsigned, and altered after signing, under metadata the good key signs.
  copy wrong-key-package good
  cp "$work/build-other/rpm/"*.rpm "$site/wrong-key-package/rpm/"
  copy unsigned-package good
  cp "$work/packages/"*.rpm "$site/unsigned-package/rpm/"
  copy bad-package good
  python3 - "$(ls "$site"/bad-package/rpm/*.rpm)" <<'PY'
import sys
path = sys.argv[1]
data = bytearray(open(path, "rb").read())
data[len(data) - 8] ^= 0xFF
open(path, "wb").write(data)
PY
  for scenario in wrong-key-package unsigned-package bad-package; do
    rm -rf "$site/$scenario/rpm/repodata"
    createrepo_c --quiet "$site/$scenario/rpm"
    resign "$site/$scenario/rpm"
  done
fi

# The good repository first, then the broken ones in a fixed order, so the first failure line names the real problem.
scenarios=$({ echo good; find "$site" -mindepth 1 -maxdepth 1 -type d -printf '%f\n' | grep -vx good | sort; } | tr '\n' ' ')
python3 -u -m http.server 0 --bind 127.0.0.1 --directory "$site" >"$work/server.log" 2>&1 &
server=$!
# The port is read back from the server's own first line, so no fixed port can collide.
port=
for _ in $(seq 1 50); do
  port=$(sed -n 's/.*port \([0-9]*\).*/\1/p' "$work/server.log" | head -n 1)
  [[ -z $port ]] || break
  kill -0 "$server" || { cat "$work/server.log" >&2; exit 1; }
  sleep 0.1
done
[[ -n $port ]] || { echo 'the repository server did not start' >&2; exit 1; }

# --init keeps the checks off PID 1. The container reaches the server through the host network.
docker run --rm --init --network host \
  -v "$work/keys:/keys:ro" -v "$root/scripts/test-linux-repo-client.sh:/client.sh:ro" \
  -e PORT="$port" -e SCENARIOS="$scenarios" "$image" bash -euo pipefail /client.sh "$client"
