#!/bin/bash
# Inside the container, with a KDE Plasma session (session.sh start kde: kwin_wayland --virtual and plasmashell, whose system tray is
# the StatusNotifier host) and the app installed. The app runs on a recorded status. Input into KWin is not available headless, so a
# primary click is the host's own call (Activate, what Plasma sends), not a pointer press, and the menu item is DBusMenu's Event;
# what is seen is photographed by Spectacle.
set -euo pipefail
session=/opt/aq/session.sh
fixtures=${FIXTURES:-/code/native/tests/fixtures}
fail() { echo "FAILED: $*" >&2; exit 1; }
until_true() { local what=$1 end=$((SECONDS + $2)); shift 2; until "$@" >/dev/null 2>&1; do ((SECONDS < end)) || fail "gave up after $2 s waiting for $what"; sleep 0.5; done; }
# The tree lists showing nodes only, and it is read into a string before it is matched (a grep that stops early races its writer).
tree() { $session as python3 -W ignore /opt/aq/atspi.py tree 2>/dev/null; }
shown() { [[ $(tree) == *"frame name='Agent Queue'"* ]]; }
gone() { [[ $(tree) != *"frame name='Agent Queue'"* ]]; }

echo "== the host: plasmashell registered as the StatusNotifierHost"
$session as gdbus call --session --dest org.kde.StatusNotifierWatcher --object-path /StatusNotifierWatcher \
  --method org.freedesktop.DBus.Properties.Get org.kde.StatusNotifierWatcher IsStatusNotifierHostRegistered
echo "== the app starts (a recorded status)"
$session as bash -c "nohup agent-queue --fixture $fixtures/status-linux.json --size 1000x700 >/tmp/app.log 2>&1 &"
until_true "the app on the accessibility bus" 90 shown
echo "== the tray: registered, the mark of the state, the menu"
until_true "the StatusNotifierItem" 60 $session as python3 /opt/aq/tray_check.py
$session as python3 /opt/aq/tray_check.py
$session shot /shots/kde-01-session.png
echo "== closing the window leaves the app running (a tray host is there)"
$session as python3 -W ignore /opt/aq/atspi.py "do" Close >/dev/null
until_true "the window to go" 20 gone
pgrep -f 'agent-queue --fixture' >/dev/null || fail "the app ended with its window"
echo "== a primary click on the icon (Activate, as Plasma sends it) opens the window"
item=$($session as python3 - <<'PY'
import gi
gi.require_version("Gio", "2.0")
from gi.repository import Gio, GLib
bus = Gio.bus_get_sync(Gio.BusType.SESSION)
items = bus.call_sync("org.kde.StatusNotifierWatcher", "/StatusNotifierWatcher", "org.freedesktop.DBus.Properties", "Get",
                      GLib.Variant("(ss)", ("org.kde.StatusNotifierWatcher", "RegisteredStatusNotifierItems")), None, 0, 3000, None).unpack()[0]
print([i for i in items if "StatusNotifierItem" in i][0].split("/")[0])
PY
)
$session as gdbus call --session --dest "$item" --object-path /StatusNotifierItem --method org.kde.StatusNotifierItem.Activate 0 0 >/dev/null
until_true "the window" 30 shown
$session shot /shots/kde-02-activated.png
echo "== the menu: Settings… and Quit do what they say"
$session as python3 - "$item" <<'PY'
import sys
import gi
gi.require_version("Gio", "2.0")
from gi.repository import Gio, GLib
bus = Gio.bus_get_sync(Gio.BusType.SESSION)
name = sys.argv[1]
layout = bus.call_sync(name, "/MenuBar", "com.canonical.dbusmenu", "GetLayout", GLib.Variant("(iias)", (0, -1, [])), None, 0, 3000, None).unpack()
ids = {}
def walk(node):
    ident, props, children = node
    if props.get("label"):
        ids[props["label"].replace("_", "")] = ident
    for child in children:
        walk(child)
walk(layout[1])
for label in ("Settings…",):
    bus.call_sync(name, "/MenuBar", "com.canonical.dbusmenu", "Event", GLib.Variant("(isvu)", (ids[label], "clicked", GLib.Variant("i", 0), 0)), None, 0, 3000, None)
    print("clicked", label)
PY
$session shot /shots/kde-03-settings.png
echo "== accessibility: the same audit as on GNOME"
$session as python3 -W ignore /opt/aq/atspi.py audit
echo "== Quit from the menu ends the app"
$session as python3 - "$item" <<'PY'
import sys
import gi
gi.require_version("Gio", "2.0")
from gi.repository import Gio, GLib
bus = Gio.bus_get_sync(Gio.BusType.SESSION)
name = sys.argv[1]
layout = bus.call_sync(name, "/MenuBar", "com.canonical.dbusmenu", "GetLayout", GLib.Variant("(iias)", (0, -1, [])), None, 0, 3000, None).unpack()
quit_id = [c[0] for c in layout[1][2] if c[1].get("label", "").replace("_", "") == "Quit"][0]
bus.call_sync(name, "/MenuBar", "com.canonical.dbusmenu", "Event", GLib.Variant("(isvu)", (quit_id, "clicked", GLib.Variant("i", 0), 0)), None, 0, 3000, None)
PY
until_true "the app to end" 30 bash -c "! pgrep -f 'agent-queue --fixture'"
echo ok
