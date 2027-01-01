#!/bin/bash
# Inside the container, with a STOCK GNOME session (session.sh start gnome: no tray host) and the app and agent-heavy installed:
# closing the window keeps the app running, a failed job sends a notification, and clicking it opens the job's detail, focused.
# Needs the real queue (agent-heavy), so it is a script to run by hand, not a CI check.
set -euo pipefail
session=/opt/aq/session.sh
fail() { echo "FAILED: $*" >&2; exit 1; }
until_true() { local what=$1 end=$((SECONDS + $2)); shift 2; until "$@" >/dev/null 2>&1; do ((SECONDS < end)) || fail "gave up after waiting for $what"; sleep 0.5; done; }
shell() { $session as gdbus call --session --dest org.gnome.Shell --object-path /org/gnome/Shell --method org.gnome.Shell.Eval "$1"; }
windows() { shell "global.get_window_actors().map(a=>[a.meta_window.title,a.meta_window.has_focus()])"; }

$session keys Escape
echo "== the app starts from its desktop file, through the shell"
shell "imports.gi.Shell.AppSystem.get_default().lookup_app('io.went.AgentQueue.desktop').activate()" >/dev/null
until_true "the window" 60 bash -c "[[ \$($session as gdbus call --session --dest org.gnome.Shell --object-path /org/gnome/Shell --method org.gnome.Shell.Eval \"global.get_window_actors().length\") == *\"'1'\"* ]]"
echo "== no tray host: the watcher is not on the bus"
if $session as gdbus call --session --dest org.kde.StatusNotifierWatcher --object-path /StatusNotifierWatcher --method org.freedesktop.DBus.Peer.Ping >/dev/null 2>&1; then
  fail "a StatusNotifierWatcher is running: this is not stock GNOME"
fi
echo "== closing the window keeps the app and its helpers running"
until_true "the close button" 30 $session as python3 -W ignore /opt/aq/atspi.py find "push button" Close
$session as python3 -W ignore /opt/aq/atspi.py "do" Close >/dev/null
until_true "no window" 15 bash -c "[[ \$($session as gdbus call --session --dest org.gnome.Shell --object-path /org/gnome/Shell --method org.gnome.Shell.Eval \"global.get_window_actors().length\") == *\"'0'\"* ]]"
pgrep -f 'agent-queue$' >/dev/null || fail "the app ended with its window"
pgrep -f 'agent-heavy supervise' >/dev/null || fail "the helpers ended with the window"
# The pointer waits where the banner will be: the banner stays a few seconds, less than it takes to move and click from elsewhere.
$session as python3 /opt/aq/mutter-input.py moveto 640 100
echo "== a job fails with no window: one notification, from Agent Queue, with the job's title and Go's words"
$session as bash -c 'agent-heavy run --label "nightly build" -- sh -c "exit 7"' >/dev/null 2>&1 || true
notices() { shell "Main.messageTray.getSources().map(s=>s.title+': '+s.notifications.map(n=>n.title+' | '+n.body))"; }
# The output is read into a string first: a grep that stops at its first match makes the writer's exit status a race under pipefail.
notified() { [[ $(notices) == *'nightly build | Failed (exit 7)'* ]]; }
until_true "the notification" 60 notified
echo "== clicking it opens the app on that job, and the window has focus"
# The banner stays a few seconds: click it first and photograph after. The pointer goes to the top middle, where banners are; a click
# needs a nudge first (mutter-input.py).
$session as python3 /opt/aq/mutter-input.py click left
focused() { [[ $(windows) == *'[["Agent Queue",true]]'* ]]; }
until_true "the window, focused" 30 focused
windows
until_true "the job's detail" 30 $session as python3 -W ignore /opt/aq/atspi.py find "push button" Done
$session shot /shots/background-click.png
$session keys Escape
echo ok
