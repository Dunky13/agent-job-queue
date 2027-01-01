#!/bin/bash
# Inside the container, in a running session: every page of the app on a recorded status (the Mac's capture fixtures), drawn by the
# compositor and photographed from it, for the settings the desktop changes under the app (color scheme, text scaling, contrast).
# Usage: pages.sh TAG [WIDE_WIDTH]     files: /shots/TAG-<page>-<wide|narrow>.png and one contact sheet per size
# The scenarios are the ones scripts/linux-app-checks.sh draws itself; the checkout's fixtures are /code/native/tests/fixtures.
set -euo pipefail
tag=$1 wide=${2:-1100}
fx=/code/native/tests/fixtures
status=$fx/status-linux.json
session=/opt/aq/session.sh
list() { # NAME ARGS...
  printf '%s\n' "$@"
}
scenarios=(
  "queue|--select 101"
  "queue-plain|"
  "learning|--page Learning --learning-catalog $fx/learning-catalog.json --learning-detail $fx/learning-detail.json"
  "system|--page System"
  "general|--page General --login on"
  "scheduling|--page Scheduling --settings $fx/learning-settings.json"
  "agents|--page Agents --agents $fx/agents-status-linux.json"
  "phone|--page Phone\ access --phone $fx/remote-status-ready-linux.json"
  "updates|--page About\ and\ updates --updates $fx/update-check-available-linux.json"
  "permissions|--page Permissions --permissions gnome-no-tray"
  "assist|--page System --assist-prepared $fx/assist-prepared.json --assist-answer $fx/assist-result.json"
  "setup|--setup --setup-answer $fx/setup-next-linux-record.json"
)
capture() { # NAME SIZE ARGS
  local name=$1 size=$2 args=$3
  # shellcheck disable=SC2086
  eval "$session fixture --fixture $status --size $size $args" >/tmp/page.log 2>&1 &
  local pid=$!
  # The window is up when the shell has a window of the app; a bound, not a guess.
  local end=$((SECONDS + 30))
  until [[ $($session as gdbus call --session --dest org.gnome.Shell --object-path /org/gnome/Shell --method org.gnome.Shell.Eval \
      "global.get_window_actors().some(a=>a.meta_window.get_gtk_application_id()=='io.went.AgentQueue' && a.meta_window.get_title()!='')" 2>/dev/null) == *"'true'"* ]]; do
    ((SECONDS < end)) || { echo "no window for $name" >&2; break; }
    sleep 0.5
  done
  sleep 2 # the first layout and the page's own reads
  $session shot "/shots/$tag-$name-${size%%x*}.png" >/dev/null
  # The fixture's own id (session.sh fixture wrote it): its private bus ends with it, and the app with the bus.
  kill "$(cat /run/user/1000/fixture.pid)" 2>/dev/null || true
  wait "$pid" 2>/dev/null || true
  sleep 1
}
for entry in "${scenarios[@]}"; do
  name=${entry%%|*} args=${entry#*|}
  capture "$name" "${wide}x700" "$args"
  capture "$name" "500x700" "$args"
done
for size in $wide 500; do
  files=()
  for entry in "${scenarios[@]}"; do files+=("/shots/$tag-${entry%%|*}-$size.png"); done
  # The sheet is for reading; a picture that will not load (Fedora's loader, where it cannot sandbox itself) must not stop the rest.
  $session as python3 /opt/aq/sheet.py "/shots/$tag-sheet-$size.png" 4 480 "${files[@]}" || echo "(no contact sheet for $tag at $size)" >&2
done
