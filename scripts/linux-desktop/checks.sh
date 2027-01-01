#!/bin/bash
# Inside the container, with a GNOME session running (session.sh start gnome-appindicator) and the app installed: the checks that
# are the same every time, each waiting for its condition with a bound and failing with what it saw. The app runs on a recorded
# status (the Mac's capture fixture), so no queue is needed. Used by CI (.github/workflows/ci.yml, linux-desktop) and by hand.
set -euo pipefail
session=/opt/aq/session.sh
fixtures=${FIXTURES:-/code/native/tests/fixtures}
fail() { echo "FAILED: $*" >&2; exit 1; }
until_true() { # WHAT SECONDS CMD...
  local what=$1 end=$((SECONDS + $2))
  shift 2
  until "$@" >/dev/null 2>&1; do
    ((SECONDS < end)) || fail "gave up after $2 s waiting for $what"
    sleep 0.5
  done
}
shell() { $session as gdbus call --session --dest org.gnome.Shell --object-path /org/gnome/Shell --method org.gnome.Shell.Eval "$1"; }

echo "== the session is up, and Escape leaves the overview it starts in"
$session keys Escape
echo "== the app starts (a recorded status, on the session's bus, so it is the session's accessibility tree that shows it)"
$session as bash -c "nohup agent-queue --fixture $fixtures/status-linux.json --size 1000x700 >/tmp/app.log 2>&1 &"
until_true "the app's window" 60 bash -c "$session as gdbus call --session --dest org.gnome.Shell --object-path /org/gnome/Shell --method org.gnome.Shell.Eval \"global.get_window_actors().some(a=>a.meta_window.get_gtk_application_id()=='io.went.AgentQueue')\" | grep -q \"'true'\""

echo "== GNOME knows the window as the app of its desktop file: name, id and icon"
identity=$(shell "let w=global.get_window_actors().map(a=>a.meta_window).find(w=>w.get_gtk_application_id()=='io.went.AgentQueue'); let app=Shell.WindowTracker.get_default().get_window_app(w); [app.get_name(), app.get_id(), app.get_icon().to_string()].join('|')")
echo "$identity"
[[ $identity == *'Agent Queue|io.went.AgentQueue.desktop|io.went.AgentQueue'* ]] || fail "GNOME shows the window as $identity"

echo "== the tray: registered with a host, the mark of the state, and the menu the spec lists"
until_true "the StatusNotifierItem" 30 $session as python3 /opt/aq/tray_check.py
$session as python3 /opt/aq/tray_check.py

echo "== accessibility: every operable control is named, and no two are named alike (AT-SPI, what Orca reads)"
until_true "the app on the accessibility bus" 30 $session as python3 -W ignore /opt/aq/atspi.py find "push button" Refresh
$session as python3 -W ignore /opt/aq/atspi.py audit
echo "ok"
