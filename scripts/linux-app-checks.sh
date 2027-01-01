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
# screenshots ask for (1400 wide): a window is clamped to its monitor, and the distributions' `xvfb-run` scripts and Xvfb
# builds differ. So the server is started here, with the same arguments everywhere, and Xvfb itself picks a free display
# number and reports it on a pipe. RandR is off for the reason given at `screen_log`.
xvfb() {
  local fifo number status=0
  fifo=$(mktemp -u) && mkfifo "$fifo"
  Xvfb -screen 0 1920x1200x24 -nolisten tcp -ac -extension RANDR -displayfd 3 3>"$fifo" &
  xvfb_pid=$!
  # An interrupted run must not leave the server behind.
  trap 'kill "$xvfb_pid" 2>/dev/null || true' EXIT
  read -r number <"$fifo"
  rm -f "$fifo"
  screen_log ":$number"
  DISPLAY=:$number "$@" || status=$?
  kill "$xvfb_pid" 2>/dev/null || true
  wait "$xvfb_pid" 2>/dev/null || true
  trap - EXIT
  return "$status"
}

# GDK takes its monitor from RandR, not from the X screen, and a current Xvfb (Arch's, xorg-server 26) exposes one RandR
# output with one fixed 1280x1024 mode whatever `-screen` says; no mode can be added to it, and GTK clamps a window to its
# monitor. With the RANDR extension off GDK's X11 backend falls back to one monitor the size of the screen, the same on
# every distribution. The screen and what RandR says are logged so a run shows which it got.
screen_log() {
  local display=$1 info query
  # Each tool's output is captured before it is matched, so a match that stops early cannot kill the tool with SIGPIPE.
  info=$(DISPLAY=$display xdpyinfo 2>&1 || true)
  echo "Xvfb $display: $(grep dimensions <<<"$info" || echo 'no dimensions line')"
  query=$(DISPLAY=$display xrandr --query 2>&1 || true)
  echo "xrandr: $query"
}
xvfb dbus-run-session -- cargo test -j 2 --locked

# Acceptance with the real app: the Go chain check accepts the real app, supervise and helper as the lock
# holder, and killing the app ends every helper while a queue job runs on. The app is the GTK binary cargo
# just built, run under the same virtual display.
export AGENT_QUEUE_APP_BIN="${CARGO_TARGET_DIR:-$PWD/target}/debug/agent-queue"
cd "$root/internal/backend"
xvfb dbus-run-session -- "$AGENT_QUEUE_TEST_BIN/backend.test" -test.v -test.timeout 5m \
  -test.run '^(TestLinuxAppExecutableIsTheCrateName|TestLinuxAppOwnsHolderRefusesAProcessOutsideThePackagedChain|TestLinuxAppOwnsHolderAcceptsTheRealChain|TestLinuxChainAcceptsTheRealApp|TestLinuxChainSurvivesAnUpgradeThatReplacedTheApp|TestKillingTheRealAppEndsEveryHelperWhileJobsKeepRunning)$'

# Parity evidence (WP10): the Queue page and a job's detail, the System, Scheduling, General, Agents, About and updates, Phone access and Permissions pages and System > Ask agent, light and dark, from the Mac's capture fixture shifted to
# now. The wide size (the inspector beside the page) is the layout the Mac shows; the narrow one is the Linux overlay.
# Only when a destination is named; CI uploads the PNGs.
if [[ -n ${AGENT_QUEUE_SCREENSHOTS:-} ]]; then
  # Dates and times are pinned to en-US and UTC, so the pairs compare whatever the machine's locale is.
  export AGENT_QUEUE_LOCALE=en-US TZ=UTC
  mkdir -p "$AGENT_QUEUE_SCREENSHOTS"
  capture() { # NAME SIZE APPEARANCE [extra options]
    local name=$1 size=$2 appearance=$3
    shift 3
    xvfb dbus-run-session -- "$AGENT_QUEUE_APP_BIN" --fixture "$AGENT_QUEUE_TEST_BIN/fixture.json" \
      --appearance "$appearance" --size "$size" "$@" --screenshot "$AGENT_QUEUE_SCREENSHOTS/linux-$name-$appearance.png"
  }
  for appearance in light dark; do
    capture queue-wide 1400x800 "$appearance"
    capture queue-narrow 500x700 "$appearance"
    capture job-detail-wide 1400x800 "$appearance" --select 101
    capture job-detail-narrow 700x500 "$appearance" --select 101
    # Several waiting jobs picked: the bar below the lists, wide and at the least width.
    capture queue-picked-wide 1400x800 "$appearance" --pick 102,103
    capture queue-picked-narrow 360x700 "$appearance" --pick 102,103
    # The crash prompt, from a recorded entry (the window takes it as it offers it).
    mkdir -p "$AGENT_QUEUE_TEST_BIN/crash"
    printf '{"at":%s,"version":"0.1.0","build":7,"location":"src/ui.rs:100:5","functions":["agent_queue::ui::Shell::render_at","<agent_queue::ui::Shell>::refresh::{{closure}}"]}' \
      "$(date +%s)" >"$AGENT_QUEUE_TEST_BIN/crash/crash.json"
    capture crash-prompt 1000x700 "$appearance" --crash "$AGENT_QUEUE_TEST_BIN/crash"
  done
  # The System row group (WP10): the System page, and the Queue page with its controls and the host meters, from Go's status of a
  # Linux host, light and dark, wide and narrow. The advice is the Mac's own recorded reading.
  linux_status=$AGENT_QUEUE_TEST_BIN/fixture-linux.json
  advice=$root/native/tests/fixtures/learning-advice.json
  for appearance in light dark; do
    capture system-wide 1400x800 "$appearance" --fixture "$linux_status" --advice "$advice" --page System
    capture system-narrow 500x700 "$appearance" --fixture "$linux_status" --advice "$advice" --page System
    capture queue-controls-wide 1400x800 "$appearance" --fixture "$linux_status"
    capture queue-controls-narrow 500x700 "$appearance" --fixture "$linux_status"
  done
  # The Scheduling row group (WP10): Settings > Scheduling with Go's headroom and range, and Settings > General with the login
  # item on (a recorded one: the capture never touches the real autostart file), light and dark, wide and narrow.
  settings=$root/native/tests/fixtures/learning-settings.json
  for appearance in light dark; do
    capture scheduling-wide 1400x800 "$appearance" --fixture "$linux_status" --settings "$settings" --page Scheduling
    capture scheduling-narrow 500x700 "$appearance" --fixture "$linux_status" --settings "$settings" --page Scheduling
    capture general-wide 1400x800 "$appearance" --fixture "$linux_status" --login on --page General
    capture general-narrow 500x700 "$appearance" --fixture "$linux_status" --login on --page General
  done
  # The Agents row group (WP10): Settings > Agents from Go's own answer for an account where Codex is installed, Claude Code's file
  # is refused (others can write it) and a harness is listed in the registry; and the same page when the registry cannot be
  # loaded (Go's error row). Both are recorded answers (`--agents`): the capture never touches the machine's instruction files.
  agents=$root/native/tests/fixtures/agents-status-linux.json
  agents_error=$root/native/tests/fixtures/agents-status-registry-error-linux.json
  for appearance in light dark; do
    capture agents-wide 1400x800 "$appearance" --fixture "$linux_status" --agents "$agents" --page Agents
    capture agents-narrow 500x700 "$appearance" --fixture "$linux_status" --agents "$agents" --page Agents
    capture agents-registry-error-wide 1400x800 "$appearance" --fixture "$linux_status" --agents "$agents_error" --page Agents
    # The "before" of the same page: the placeholder the scaffold showed for Agents, from the same builder.
    capture agents-before-wide 1400x800 "$appearance" --fixture "$linux_status" --page Agents --debug-placeholder yes
    capture agents-before-narrow 500x700 "$appearance" --fixture "$linux_status" --page Agents --debug-placeholder yes
  done
  # The About and updates row group (WP10): Settings > About and updates from Go's own answers (`update-check`, recorded as `--updates`:
  # the capture never reaches the network), a newer build available, this build current, an untracked build, and the version alone
  # before any check, light and dark, wide and narrow. The "before" is the placeholder the scaffold showed for the page.
  fixtures=$root/native/tests/fixtures
  for appearance in light dark; do
    capture updates-available-wide 1400x800 "$appearance" --fixture "$linux_status" --updates "$fixtures/update-check-available-linux.json" --page "About and updates"
    capture updates-available-narrow 500x700 "$appearance" --fixture "$linux_status" --updates "$fixtures/update-check-available-linux.json" --page "About and updates"
    capture updates-current-wide 1400x800 "$appearance" --fixture "$linux_status" --updates "$fixtures/update-check-current-linux.json" --page "About and updates"
    capture updates-installed-wide 1400x800 "$appearance" --fixture "$linux_status" --updates "$fixtures/update-check-installed-linux.json" --page "About and updates"
    capture updates-untracked-wide 1400x800 "$appearance" --fixture "$linux_status" --updates "$fixtures/update-check-untracked-linux.json" --page "About and updates"
    capture updates-untracked-build-wide 1400x800 "$appearance" --fixture "$linux_status" --updates "$fixtures/update-check-untracked-build-linux.json" --page "About and updates"
    capture updates-before-wide 1400x800 "$appearance" --fixture "$linux_status" --page "About and updates" --debug-placeholder yes
    capture updates-before-narrow 500x700 "$appearance" --fixture "$linux_status" --page "About and updates" --debug-placeholder yes
  done
  # The Phone access and Permissions row groups (WP10): Settings > Phone access from Go's own `agent-remote status` answers (recorded as
  # `--phone`: the capture never touches the service, the firewall or a certificate), access on and serving with a host firewall to
  # open, a password saved with access off, nothing set up, and the service not running; and Settings > Permissions for the sessions the
  # page tells apart (`--permissions`: the capture never asks this machine's bus), stock GNOME with no tray, GNOME with the extension,
  # no notification service, and KDE; light and dark, wide and narrow. The "before" is the placeholder the scaffold showed for each page.
  for appearance in light dark; do
    capture phone-ready-wide 1400x1200 "$appearance" --fixture "$linux_status" --phone "$fixtures/remote-status-ready-linux.json" --page "Phone access"
    capture phone-ready-narrow 500x1200 "$appearance" --fixture "$linux_status" --phone "$fixtures/remote-status-ready-linux.json" --page "Phone access"
    capture phone-saved-wide 1400x1200 "$appearance" --fixture "$linux_status" --phone "$fixtures/remote-status-saved-linux.json" --page "Phone access"
    capture phone-off-wide 1400x1200 "$appearance" --fixture "$linux_status" --phone "$fixtures/remote-status-off-linux.json" --page "Phone access"
    capture phone-attention-wide 1400x1200 "$appearance" --fixture "$linux_status" --phone "$fixtures/remote-status-attention-linux.json" --page "Phone access"
    capture phone-before-wide 1400x800 "$appearance" --fixture "$linux_status" --page "Phone access" --debug-placeholder yes
    capture phone-before-narrow 500x700 "$appearance" --fixture "$linux_status" --page "Phone access" --debug-placeholder yes
    capture permissions-gnome-wide 1400x900 "$appearance" --fixture "$linux_status" --permissions gnome-no-tray --page Permissions
    capture permissions-gnome-narrow 500x1100 "$appearance" --fixture "$linux_status" --permissions gnome-no-tray --page Permissions
    capture permissions-gnome-tray-wide 1400x900 "$appearance" --fixture "$linux_status" --permissions gnome-tray --page Permissions
    capture permissions-no-notifications-wide 1400x900 "$appearance" --fixture "$linux_status" --permissions gnome-no-notifications --page Permissions
    capture permissions-kde-wide 1400x900 "$appearance" --fixture "$linux_status" --permissions kde --page Permissions
    capture permissions-before-wide 1400x800 "$appearance" --fixture "$linux_status" --page Permissions --debug-placeholder yes
    capture permissions-before-narrow 500x700 "$appearance" --fixture "$linux_status" --page Permissions --debug-placeholder yes
  done
  # The Assist row (WP10): System > Ask agent from Go's own answers (`assist prepare` and `assist parse`, recorded as
  # `--assist-prepared` and `--assist-answer`: the capture runs no harness and applies nothing), the consent before anything is sent
  # and the suggestions after Send, light and dark, wide and narrow. The "before" is the same window as the consent capture (the same
  # fixture, page and size) with no recorded answers, so it has no Ask agent button and no dialog.
  for appearance in light dark; do
    capture assist-consent-wide 1400x900 "$appearance" --fixture "$linux_status" --page System --assist-prepared "$fixtures/assist-prepared.json"
    capture assist-consent-narrow 500x900 "$appearance" --fixture "$linux_status" --page System --assist-prepared "$fixtures/assist-prepared.json"
    capture assist-answer-wide 1400x1100 "$appearance" --fixture "$linux_status" --page System --assist-prepared "$fixtures/assist-prepared.json" --assist-answer "$fixtures/assist-result.json"
    capture assist-answer-narrow 500x1100 "$appearance" --fixture "$linux_status" --page System --assist-prepared "$fixtures/assist-prepared.json" --assist-answer "$fixtures/assist-result.json"
    capture assist-before-wide 1400x900 "$appearance" --fixture "$linux_status" --page System
    capture assist-before-narrow 500x900 "$appearance" --fixture "$linux_status" --page System
  done
  # The setup row group (WP10): the setup window (`--setup`) from Go's own answers (`setup next`, recorded as `--setup-answer`: the capture
  # asks no controller and changes no file), a requirement with a file and its recovery, a process that holds the queue's lock, and a
  # sound installation, light and dark, wide and narrow (360 px is the narrowest the window allows). The "before" is the main window,
  # which is what `--setup` showed until this page existed.
  for appearance in light dark; do
    capture setup-record-wide 900x700 "$appearance" --fixture "$linux_status" --setup --setup-answer "$fixtures/setup-next-linux-record.json"
    capture setup-record-narrow 360x700 "$appearance" --fixture "$linux_status" --setup --setup-answer "$fixtures/setup-next-linux-record.json"
    capture setup-holder-wide 900x700 "$appearance" --fixture "$linux_status" --setup --setup-answer "$fixtures/setup-next-linux-holder.json"
    capture setup-holder-narrow 360x700 "$appearance" --fixture "$linux_status" --setup --setup-answer "$fixtures/setup-next-linux-holder.json"
    capture setup-ready-wide 900x700 "$appearance" --fixture "$linux_status" --setup --setup-answer "$fixtures/setup-next-linux-none.json"
    capture setup-ready-narrow 360x700 "$appearance" --fixture "$linux_status" --setup --setup-answer "$fixtures/setup-next-linux-none.json"
    capture setup-before-wide 1400x800 "$appearance" --fixture "$linux_status"
  done
  # The Learning row (WP10): the page from Go's own answers (`profiles list` and `profiles show`, recorded as `--learning-catalog` and
  # `--learning-detail`: the capture asks Go for nothing and changes nothing), the list with the first group beside it, a group opened
  # over the narrow list, the parameters of a group (a recorded group with a pin and two measured differences), and the empty list,
  # light and dark. The "before" is the placeholder the scaffold showed for the page.
  catalog=$fixtures/learning-catalog.json
  group=$fixtures/learning-detail.json
  parameters=$fixtures/learning-significance.json
  for appearance in light dark; do
    capture learning-wide 1400x900 "$appearance" --fixture "$linux_status" --page Learning --learning-catalog "$catalog" --learning-detail "$group"
    capture learning-narrow 500x900 "$appearance" --fixture "$linux_status" --page Learning --learning-catalog "$catalog" --learning-detail "$group"
    capture learning-detail-narrow 500x1200 "$appearance" --fixture "$linux_status" --page Learning --learning-catalog "$catalog" --learning-detail "$group" --select-group 48b8b25f3d96f52714c87fd024928622e2c741d69eeabaa76091717335a86d29
    capture learning-parameters-wide 1400x1300 "$appearance" --fixture "$linux_status" --page Learning --learning-catalog "$catalog" --learning-detail "$parameters" --select-group 11186adb5849555f168b8fe74f688d3e276c592f2943f2d51f90b897d4c87c38
    capture learning-empty-wide 1400x700 "$appearance" --fixture "$linux_status" --page Learning --learning-catalog "$fixtures/learning-empty-catalog.json" --learning-detail "$group"
    capture learning-before-wide 1400x900 "$appearance" --fixture "$linux_status" --page Learning --debug-placeholder yes
    capture learning-before-narrow 500x900 "$appearance" --fixture "$linux_status" --page Learning --debug-placeholder yes
  done
  # The states the happy captures do not show: the advice hint beside the Parallel picker (the limit at 2, as the advice is
  # about), a refused headroom (text typed past Go's range, with Go's sentence), and a login item that is turned off elsewhere,
  # broken, or that this copy cannot write.
  for appearance in light dark; do
    capture queue-hint-wide 1400x800 "$appearance" --fixture "$AGENT_QUEUE_TEST_BIN/fixture-linux-limit2.json" --advice "$advice"
    capture queue-hint-narrow 500x700 "$appearance" --fixture "$AGENT_QUEUE_TEST_BIN/fixture-linux-limit2.json" --advice "$advice"
    capture scheduling-refused-wide 1400x800 "$appearance" --fixture "$linux_status" --settings "$settings" --typed-headroom memory=99 --page Scheduling
    capture scheduling-refused-narrow 500x1000 "$appearance" --fixture "$linux_status" --settings "$settings" --typed-headroom memory=99 --page Scheduling
    for login in unavailable turned-off broken; do
      capture "general-$login-wide" 1400x800 "$appearance" --fixture "$linux_status" --login "$login" --page General
    done
  done
  # The notifications row (WP10): a failure's notification opens the Queue page with that job's detail, so that window is the capture
  # (the notification itself is drawn by the desktop and cannot be captured here).
  for appearance in light dark; do
    capture failed-job-detail-wide 1400x800 "$appearance" --fixture "$linux_status" --select 3
    capture failed-job-detail-narrow 700x500 "$appearance" --fixture "$linux_status" --select 3
  done
  # The keyboard shortcuts window (WP10): the commands with their keys, light and dark. It is the window itself, not the main one.
  for appearance in light dark; do
    capture shortcuts 1400x800 "$appearance" --fixture "$linux_status" --debug-shortcuts
  done
  # The bundled icons drawn by themselves: a theme that has none of the names leaves only the app's own (the other icons show
  # as missing here, which is the point of the capture).
  capture bundled-icons 1400x800 light --icon-theme agent-queue-without-icons
  # The narrow detail with the Queue page hidden: what is left is the inspector's own, which shows whether anything at its foot
  # is the page behind it.
  capture job-detail-narrow-page-hidden 700x500 light --select 101 --debug-hide-page yes
  # The same with the inspector's opaque widget painted magenta: anything drawn over it is above the inspector, and where the
  # magenta stops is where the inspector's own paint stops.
  capture job-detail-narrow-probe 700x500 light --select 101 --debug-probe yes
fi
