#!/bin/bash
# Run the Go runtime partitions on another Linux distribution, as an unprivileged user,
# with the host's Go toolchain. Usage: test-go-linux-container.sh IMAGE SCOPE
# IMAGE must match the pinned reference in .github/workflows/ci.yml. CI pulls it beforehand with a
# bounded retry; locally docker run pulls it on first use.
set -euo pipefail
cd "$(dirname "$0")/.."

if [[ $# -ne 2 ]]; then
  printf 'Usage: %s debian:13@sha256:...|fedora:45@sha256:... core-1|core-2|core-3|https\n' "$0" >&2
  exit 1
fi
image=$1
scope=$2
case "$image" in debian:13@sha256:*|fedora:45@sha256:*) ;; *) printf 'Unsupported image: %s\n' "$image" >&2; exit 1 ;; esac
case "$scope" in core-1|core-2|core-3|https) ;; *) printf 'Unsupported scope: %s\n' "$scope" >&2; exit 1 ;; esac

mkdir -p "$(go env GOMODCACHE)" "$(go env GOCACHE)"

# --init keeps the test process off PID 1, whose process-group identity the daemon refuses.
# The container installs gcc for the race detector, git and procps (ps, pgrep) for the tests, then
# drops to the checkout's owner. A package manager needs root, the tests must not run as root.
docker run --rm --init \
  -v "$PWD":/src \
  -v "$(go env GOROOT)":/goroot:ro \
  -v "$(go env GOMODCACHE)":/gomod \
  -v "$(go env GOCACHE)":/gocache \
  -e HOST_UID="$(id -u)" -e HOST_GID="$(id -g)" -e SCOPE="$scope" \
  -w /src "$image" bash -euo pipefail -c '
    if command -v apt-get >/dev/null; then
      apt-get update -qq
      DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends gcc libc6-dev git procps ca-certificates
    else
      dnf install -y -q gcc glibc-devel git procps-ng util-linux shadow-utils
    fi
    groupadd -g "$HOST_GID" runner
    useradd -u "$HOST_UID" -g "$HOST_GID" -m -d /home/runner runner
    exec setpriv --reuid="$HOST_UID" --regid="$HOST_GID" --init-groups env \
      HOME=/home/runner PATH=/goroot/bin:/usr/local/bin:/usr/bin:/bin GOROOT=/goroot \
      GOMODCACHE=/gomod GOCACHE=/gocache GOFLAGS=-buildvcs=false GOTOOLCHAIN=local \
      bash scripts/test-go-runtime.sh "$SCOPE"
  '
