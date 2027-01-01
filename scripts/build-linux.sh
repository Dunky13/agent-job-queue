#!/bin/bash
# Build the Linux release payload on a native Linux x86_64 runner: agent-heavy and agent-remote with cgo, so
# the passwd home lookup reaches SSSD, LDAP and systemd-homed (ADR 0016), and the Rust app in release mode.
# Lay them out as the tree every package installs, and archive it for the AUR package.
# Usage: scripts/build-linux.sh [DIST_DIR]    (BUILD hand-numbers a build, which is then not published)
# Writes DIST_DIR/tree, DIST_DIR/agent-queue-VERSION-BUILD-linux-x86_64.tar.gz and DIST_DIR/build.env.
# Needs Go, a C compiler, Rust, and the GTK 4 and libadwaita development packages (libadwaita 1.5 is the floor).
set -euo pipefail
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
dist=${1:-$root/dist/linux}
[[ $(uname -s) == Linux && $(uname -m) == x86_64 ]] || { echo 'build-linux.sh runs on native Linux x86_64 only' >&2; exit 1; }
version=${VERSION:-$(cat "$root/VERSION")}
# Published only when queue-build-info numbers the build as a release (the Mac's rule). A pull request build has no release
# build number (0): number it by the CI run and mark it not publishable. A build numbered by hand with BUILD is not published
# either. package-linux.sh gives such a build a prerelease version that sorts below every release, the repositories workflow
# refuses it, and the app reports it untracked for updates (it never compares its number with the feed's).
publishable=0
if [[ -n ${BUILD:-} ]]; then
  build=$BUILD
else
  build=$(cd "$root" && go run -p 2 ./cmd/queue-build-info --version "$version" --field build)
  if [[ $build == 0 ]]; then build=${GITHUB_RUN_NUMBER:-0}; else publishable=1; fi
fi
[[ $build =~ ^[1-9][0-9]*$ ]] || { printf 'Invalid build number: %s\n' "$build" >&2; exit 1; }
date=$(git -C "$root" log -1 --format=%cs 2>/dev/null) || date=$(date -u +%F)
tree="$dist/tree"
licenses="$dist/licenses"
rm -rf -- "$tree" "$licenses" && mkdir -p "$tree/usr/bin" "$tree/usr/share/applications" "$tree/usr/share/metainfo" "$licenses/usr/share/licenses/agent-queue"
# Position-independent with full RELRO: the Rust toolchain does this by default, Go needs external linking for it.
hardened() {
  local ok=1
  grep -q 'Type:.*DYN' < <(readelf -h "$1") || ok=0
  grep -q GNU_RELRO < <(readelf -lW "$1") || ok=0
  grep -q -E 'BIND_NOW|FLAGS.*NOW' < <(readelf -dW "$1") || ok=0
  [[ $ok == 1 ]] || { printf '%s is not PIE with full RELRO\n' "$1" >&2; exit 1; }
}

for command in agent-heavy agent-remote; do
  (cd "$root" && CGO_ENABLED=1 GOOS=linux GOARCH=amd64 go build -p 2 -trimpath -buildmode=pie \
    -ldflags="-s -w -X github.com/Dunky13/agent-job-queue/internal/buildinfo.build=$build -X github.com/Dunky13/agent-job-queue/internal/buildinfo.version=$version -X github.com/Dunky13/agent-job-queue/internal/buildinfo.published=$publishable -linkmode=external -extldflags=-Wl,-z,relro,-z,now" \
    -o "$tree/usr/bin/$command" "./cmd/$command")
  # A pure-Go build would look the home directory up in /etc/passwd only.
  grep -q 'CGO_ENABLED=1' < <(go version -m "$tree/usr/bin/$command") || { echo "$command was not built with cgo" >&2; exit 1; }
done
(cd "$root/linux" && AGENT_QUEUE_BUILD=$build AGENT_QUEUE_VERSION=$version cargo build -j 2 --release --locked)
install -m 0755 "$root/linux/target/release/agent-queue" "$tree/usr/bin/agent-queue"
# A crash report names the app's functions from these symbols (linux/src/report.rs): stripping them fails here.
grep -q 'agent_queue' < <(nm "$tree/usr/bin/agent-queue") || { echo "agent-queue has no symbol names: a crash report would name no function" >&2; exit 1; }
for binary in "$tree"/usr/bin/*; do hardened "$binary"; done

install -m 0644 "$root/linux/data/io.went.AgentQueue.desktop" "$tree/usr/share/applications/"
sed -e "s/@VERSION@/$version/" -e "s/@DATE@/$date/" "$root/packaging/linux/io.went.AgentQueue.metainfo.xml" \
  >"$tree/usr/share/metainfo/io.went.AgentQueue.metainfo.xml"
chmod 0644 "$tree/usr/share/metainfo/io.went.AgentQueue.metainfo.xml"
for size in 16 32 64 128 256 512; do
  install -D -m 0644 "$root/packaging/linux/icons/$size.png" "$tree/usr/share/icons/hicolor/${size}x${size}/apps/io.went.AgentQueue.png"
done
# The licenses are staged beside the tree: nFPM places them per format (deb copyright, rpm %license), the tarball carries both.
install -m 0644 "$root/LICENSE" "$root/THIRD-PARTY-NOTICES.md" "$licenses/usr/share/licenses/agent-queue/"

find "$tree" "$licenses" -type d -exec chmod 0755 {} +
# A reproducible archive: sorted names, no owners, the commit date for every timestamp.
tar --sort=name --owner=0 --group=0 --numeric-owner --mtime="$date" -czf "$dist/agent-queue-$version-$build-linux-x86_64.tar.gz" -C "$tree" . -C "$licenses" usr
printf 'VERSION=%s\nBUILD=%s\nPUBLISHABLE=%s\n' "$version" "$build" "$publishable" >"$dist/build.env"
printf 'Built %s build %s in %s\n' "$version" "$build" "$dist"
