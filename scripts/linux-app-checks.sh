#!/bin/bash
# The Linux app's checks, run on whatever distribution this is: formatting, lints, then the unit,
# contract and client tests and the GTK tests under a virtual display. Needs the GTK 4 and
# libadwaita development packages, Xvfb and a Rust toolchain; scripts/test-linux-app.sh installs
# them. Cargo runs with two jobs.
set -euo pipefail
cd "$(dirname "$0")/../linux"

printf 'libadwaita %s, GTK %s, %s\n' "$(pkg-config --modversion libadwaita-1)" "$(pkg-config --modversion gtk4)" "$(rustc --version)"
cargo fmt --check
cargo clippy -j 2 --locked --all-targets -- -D warnings
# One session bus per run keeps GTK and the portal lookups from reaching the host's.
# The software renderer needs no GL libraries, which a minimal image may lack, and no accessibility bus.
export GSK_RENDERER=cairo GTK_A11Y=none
xvfb-run -a dbus-run-session -- cargo test -j 2 --locked
