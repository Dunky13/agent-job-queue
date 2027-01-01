#!/bin/bash
# Inside the container: build the app from source for this architecture and lay out the tree the packages install
# (scripts/build-linux.sh does the same for x86_64 on a CI runner), then install it into the container's root.
# Mounted: /src (the checkout), /cargo, /target (caches), /heavybin (agent-heavy and agent-remote built for this architecture).
set -euo pipefail
build=${AGENT_QUEUE_BUILD:-900}
export CARGO_HOME=/cargo CARGO_TARGET_DIR=/target RUSTUP_HOME=/cargo/rustup AGENT_QUEUE_BUILD=$build
if command -v rustup >/dev/null; then
  rustup toolchain install "$(sed -En "s/^channel = .(.*)./\1/p" /code/linux/rust-toolchain.toml)" --profile minimal --no-self-update
fi
(cd /code/linux && cargo build -j 2 --release --locked)
tree=/stage/tree
rm -rf "$tree" && install -d "$tree/usr/bin" "$tree/usr/share/applications" "$tree/usr/share/metainfo"
install -m 0755 /target/release/agent-queue "$tree/usr/bin/"
# The command line tools are there when the host built them for this architecture (the fixture checks need only the app).
for tool in agent-heavy agent-remote; do
  [[ ! -x /heavybin/$tool ]] || install -m 0755 "/heavybin/$tool" "$tree/usr/bin/"
done
install -m 0644 /code/linux/data/io.went.AgentQueue.desktop "$tree/usr/share/applications/"
sed -e "s/@VERSION@/$(cat /code/VERSION)/" -e "s/@DATE@/2026-12-31/" /code/packaging/linux/io.went.AgentQueue.metainfo.xml \
  >"$tree/usr/share/metainfo/io.went.AgentQueue.metainfo.xml"
for size in 16 32 64 128 256 512; do
  install -D -m 0644 "/code/packaging/linux/icons/$size.png" "$tree/usr/share/icons/hicolor/${size}x${size}/apps/io.went.AgentQueue.png"
done
# The package manager's file triggers do this on a real install.
cp -a "$tree"/. /
gtk-update-icon-cache -q -f /usr/share/icons/hicolor
# (update-desktop-database only refreshes the MIME cache, which this desktop file does not use.)
printf 'installed %s\n' "$(agent-queue --version 2>/dev/null || echo agent-queue)"
