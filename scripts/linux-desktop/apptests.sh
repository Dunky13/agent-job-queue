#!/bin/bash
# On the host: the app's own tests (the unit tests, the desktop file test and the GTK harness, which is the CI way: Xvfb, the cairo
# renderer, a private bus) on this distribution's toolkit, in the session container up.sh made. Usage: apptests.sh fedora|ubuntu
set -uo pipefail
distro=${1:?fedora or ubuntu}
name=${AQ_DESKTOP_CONTAINER:-aq-desktop-session-$distro}
docker start "$name" >/dev/null
trap 'docker stop -t 5 "$name" >/dev/null 2>&1 || true' EXIT
docker exec -e CARGO_HOME=/cargo -e CARGO_TARGET_DIR=/target -e RUSTUP_HOME=/cargo/rustup "$name" bash -c '
  cd /code/linux && cargo fmt --check && cargo test -j 2 --locked --lib --test desktop_file --test gtk --no-run' || exit 1
status=0
docker exec -u "$(docker exec "$name" id -nu 1000 2>/dev/null || echo tester)" "$name" bash -c '
  cd /code/linux
  export GSK_RENDERER=cairo
  for bin in $(find /target/debug -maxdepth 6 -type f -perm -u+x \( -name "agent_queue-*" -o -name "desktop_file-*" \) ! -name "*.d" -printf "%T@ %p\n" | sort -n | cut -d" " -f2); do
    echo "== $bin"; "$bin" 2>&1 | tail -4
  done
  gtk=$(find /target/debug -maxdepth 6 -type f -perm -u+x -name "gtk-*" ! -name "*.d" -printf "%T@ %p\n" | sort -n | tail -1 | cut -d" " -f2)
  echo "== $gtk"
  xvfb-run -a -s "-screen 0 1920x1200x24 -nolisten tcp -ac -extension RANDR" dbus-run-session -- timeout 900 "$gtk" 2>&1 | grep -v "^$\|portal\|dbus-daemon\|xkb\|Warning:\|Glycin\|warning counted" | tail -12' || status=$?
exit "$status"
