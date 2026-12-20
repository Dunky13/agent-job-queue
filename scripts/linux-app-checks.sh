#!/bin/bash
# The Linux app's checks, run on whatever distribution this is: formatting, lints, then the unit,
# contract and client tests and the GTK tests under a virtual display. Needs the GTK 4 and
# libadwaita development packages, Xvfb and a Rust toolchain; scripts/test-linux-app.sh installs
# them. Cargo runs with two jobs.
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root/linux"
# The Go backend test binary built from this checkout (see test-linux-app.sh).
: "${AGENT_QUEUE_TEST_BIN:?the directory with the built backend.test}"

printf 'libadwaita %s, GTK %s, %s\n' "$(pkg-config --modversion libadwaita-1)" "$(pkg-config --modversion gtk4)" "$(rustc --version)"
cargo fmt --check
# Warnings fail the build only on the pinned toolchain (AGENT_QUEUE_DENY_WARNINGS=1); elsewhere they are shown.
cargo clippy -j 2 --locked --all-targets ${AGENT_QUEUE_DENY_WARNINGS:+-- -D warnings}
# One session bus per run keeps GTK and the portal lookups from reaching the host's.
# The software renderer needs no GL libraries, which a minimal image may lack, and no accessibility bus.
export GSK_RENDERER=cairo GTK_A11Y=none
# One virtual screen for every command and every distribution, large enough for the largest window the tests and the
# screenshots ask for (1400 wide): a window is clamped to its screen, and the distributions' `xvfb-run` scripts differ in
# defaults and in how they take options (Arch's gave 1280x1024 whatever `-s` said). So the server is started here, with the
# same arguments everywhere, and Xvfb itself picks a free display number and reports it on a pipe.
xvfb() {
  local fifo pid number status=0
  fifo=$(mktemp -u) && mkfifo "$fifo"
  Xvfb -screen 0 1920x1200x24 -nolisten tcp -ac -displayfd 3 3>"$fifo" &
  pid=$!
  read -r number <"$fifo"
  rm -f "$fifo"
  DISPLAY=:$number "$@" || status=$?
  kill "$pid" 2>/dev/null || true
  wait "$pid" 2>/dev/null || true
  return "$status"
}
xvfb dbus-run-session -- cargo test -j 2 --locked

# Acceptance with the real app: the Go chain check accepts the real app, supervise and helper as the lock
# holder, and killing the app ends every helper while a queue job runs on. The app is the GTK binary cargo
# just built, run under the same virtual display.
export AGENT_QUEUE_APP_BIN="${CARGO_TARGET_DIR:-$PWD/target}/debug/agent-queue"
cd "$root/internal/backend"
xvfb dbus-run-session -- "$AGENT_QUEUE_TEST_BIN/backend.test" -test.v -test.timeout 5m \
  -test.run '^(TestLinuxAppExecutableIsTheCrateName|TestLinuxAppOwnsHolderRefusesAProcessOutsideThePackagedChain|TestLinuxAppOwnsHolderAcceptsTheRealChain|TestLinuxChainAcceptsTheRealApp|TestLinuxChainSurvivesAnUpgradeThatReplacedTheApp|TestKillingTheRealAppEndsEveryHelperWhileJobsKeepRunning)$'

# Parity evidence (WP10): the Queue page and a job's detail, light and dark, from the Mac's capture fixture shifted to
# now (the fixture the committed Mac screenshot shows). Only when a destination is named; CI uploads the PNGs.
if [[ -n ${AGENT_QUEUE_SCREENSHOTS:-} ]]; then
  # Dates and times are pinned to en-US and UTC, so the pairs compare whatever the machine's locale is.
  export AGENT_QUEUE_LOCALE=en-US TZ=UTC
  mkdir -p "$AGENT_QUEUE_SCREENSHOTS"
  for appearance in light dark; do
    xvfb dbus-run-session -- "$AGENT_QUEUE_APP_BIN" --fixture "$AGENT_QUEUE_TEST_BIN/fixture.json" \
      --appearance "$appearance" --screenshot "$AGENT_QUEUE_SCREENSHOTS/linux-queue-$appearance.png"
    xvfb dbus-run-session -- "$AGENT_QUEUE_APP_BIN" --fixture "$AGENT_QUEUE_TEST_BIN/fixture.json" \
      --appearance "$appearance" --select 101 --screenshot "$AGENT_QUEUE_SCREENSHOTS/linux-job-detail-$appearance.png"
  done
fi
