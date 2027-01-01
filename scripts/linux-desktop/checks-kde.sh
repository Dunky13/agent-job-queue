#!/bin/bash
# Inside the container, with a KDE Plasma session (session.sh start kde: kwin_wayland --virtual and plasmashell, whose system tray is
# the StatusNotifier host) and the app installed. The app runs on a recorded status. Input into KWin is not available headless, so a
# primary click is the host's own call (Activate, what Plasma sends), not a pointer press, and a menu item is DBusMenu's Event; what
# is seen is photographed by Spectacle. Every check runs and reports, so one failure does not hide the others.
# shellcheck disable=SC2329 # the helpers are called by name, through check and until_true
set -uo pipefail
session=/opt/aq/session.sh
fixtures=${FIXTURES:-/code/native/tests/fixtures}
failed=0
# Which of the session's processes are alive, and whether the bus still has the tray watcher: printed between the steps, so a
# crash shows at the step that caused it.
alive() {
  echo "-- $(pgrep -c plasmashell) plasmashell, $(pgrep -c kwin_wayland) kwin_wayland, $(pgrep -c kded6) kded6, $(pgrep -c -f 'agent-queue --fixture') app;" \
    "watcher $($session as gdbus call --session --dest org.freedesktop.DBus --object-path /org/freedesktop/DBus --method org.freedesktop.DBus.NameHasOwner org.kde.StatusNotifierWatcher 2>&1);" \
    "oom kills $(sed -n 's/^oom_kill //p' /sys/fs/cgroup/memory.events)"
}
picture() { $session shot "$1" 2>&1 | tail -2 || echo "(no picture of $1)"; }
check() { # NAME COMMAND...
  local name=$1
  shift
  if "$@"; then echo "PASS: $name"; else echo "FAIL: $name"; failed=1; fi
}
until_true() { local end=$((SECONDS + $1)); shift; until "$@" >/dev/null 2>&1; do ((SECONDS < end)) || return 1; sleep 0.5; done; }
# The tree lists showing nodes only, and it is read into a string before it is matched (a grep that stops early races its writer).
tree() { $session as python3 -W ignore /opt/aq/atspi.py tree 2>/dev/null; }
shown() { [[ $(tree) == *"frame name='Agent Queue'"* ]]; }
gone() { [[ $(tree) != *"frame name='Agent Queue'"* ]]; }
# The bus name of the app's StatusNotifierItem, and a DBusMenu item's id by its label.
item_name() { $session as python3 /opt/aq/tray_check.py --name; }
menu_event() { $session as python3 /opt/aq/tray_check.py --click "$1"; }

echo "== the host: plasmashell registered as the StatusNotifierHost"
check "a StatusNotifier host is registered" bash -c "[[ \$($session as gdbus call --session --dest org.kde.StatusNotifierWatcher --object-path /StatusNotifierWatcher --method org.freedesktop.DBus.Properties.Get org.kde.StatusNotifierWatcher IsStatusNotifierHostRegistered) == *true* ]]"
echo "== the app starts (a recorded status)"
$session as bash -c "nohup agent-queue --fixture $fixtures/status-linux.json --size 1000x700 >/tmp/app.log 2>&1 &"
check "the app is on the accessibility bus" until_true 90 shown
alive
echo "== the tray: registered, the mark of the state, the menu"
check "the StatusNotifierItem appears" until_true 60 $session as python3 /opt/aq/tray_check.py
check "the icon and the menu are the spec's" $session as python3 /opt/aq/tray_check.py agent-queue-running-symbolic
alive
picture /shots/kde-01-session.png
alive
echo "== closing the window leaves the app running (a tray host is there)"
$session as python3 -W ignore /opt/aq/atspi.py "do" Close >/dev/null
check "the window goes" until_true 20 gone
alive
check "the app is still running" pgrep -f 'agent-queue --fixture'
echo "== a primary click on the icon (Activate, as Plasma sends it) opens the window"
name=$(item_name)
check "Activate opens the window" bash -c "$session as gdbus call --session --dest '$name' --object-path /StatusNotifierItem --method org.kde.StatusNotifierItem.Activate 0 0 >/dev/null && true"
check "the window is shown" until_true 30 shown
picture /shots/kde-02-activated.png
alive
echo "== the menu: Settings… acts, then Quit ends the app"
check "Settings… is clicked" menu_event "Settings…"
sleep 2
picture /shots/kde-03-settings.png
echo "== accessibility: the same audit as on GNOME"
check "AT-SPI audit" $session as python3 -W ignore /opt/aq/atspi.py audit
check "Quit is clicked" menu_event "Quit"
check "the app ends" until_true 30 bash -c "! pgrep -f 'agent-queue --fixture'"
exit "$failed"
