#!/usr/bin/env python3
"""The tray as a host sees it: the app's StatusNotifierItem is registered, carries the mark for its state, and its menu (DBusMenu)
has the items the spec lists. Exit 1 with what was seen otherwise.  tray_check.py [EXPECTED_ICON_NAME]"""
import sys
import gi

gi.require_version("Gio", "2.0")
from gi.repository import Gio, GLib  # noqa: E402

bus = Gio.bus_get_sync(Gio.BusType.SESSION)


def get(name, path, iface, prop):
    reply = bus.call_sync(name, path, "org.freedesktop.DBus.Properties", "Get", GLib.Variant("(ss)", (iface, prop)), None, 0, 3000, None)
    return reply.unpack()[0]


def labels(node, out):
    # (id, properties, children)
    _, props, children = node[0], node[1], node[2]
    if props.get("label"):
        out.append((props["label"].replace("_", ""), props.get("enabled", True), props.get("type", "standard")))
    for child in children:
        labels(child, out)


NAME_ONLY = "--name" in sys.argv
CLICK = sys.argv[sys.argv.index("--click") + 1] if "--click" in sys.argv else None
if NAME_ONLY or CLICK:
    sys.argv = [a for a in sys.argv if a not in ("--name", "--click", CLICK)]
items = get("org.kde.StatusNotifierWatcher", "/StatusNotifierWatcher", "org.kde.StatusNotifierWatcher", "RegisteredStatusNotifierItems")
mine = [i for i in items if "StatusNotifierItem" in i]
if not mine:
    sys.exit(f"no StatusNotifierItem is registered: {items}")
name = mine[0].split("/")[0]
icon = get(name, "/StatusNotifierItem", "org.kde.StatusNotifierItem", "IconName")
if len(sys.argv) > 1 and icon != sys.argv[1]:
    sys.exit(f"the tray icon is {icon!r}, expected {sys.argv[1]!r}")
if NAME_ONLY:
    print(name)
    sys.exit(0)
menu_path = get(name, "/StatusNotifierItem", "org.kde.StatusNotifierItem", "Menu")
layout = bus.call_sync(name, menu_path, "com.canonical.dbusmenu", "GetLayout", GLib.Variant("(iias)", (0, -1, [])), None, 0, 3000, None).unpack()
seen = []
labels((layout[1][0], layout[1][1], [c for c in layout[1][2]]), seen)
# children come as variants
flat = []


def walk(node):
    _id, props, children = node
    if props.get("label"):
        flat.append(props["label"].replace("_", ""))
    for child in children:
        walk(child)


walk(layout[1])
if CLICK:
    ids = {}

    def find(node):
        _id, props, children = node
        if props.get("label"):
            ids[props["label"].replace("_", "")] = _id
        for child in children:
            find(child)

    find(layout[1])
    if CLICK not in ids:
        sys.exit(f"the tray menu has no {CLICK!r}: {flat}")
    bus.call_sync(name, menu_path, "com.canonical.dbusmenu", "Event", GLib.Variant("(isvu)", (ids[CLICK], "clicked", GLib.Variant("i", 0), 0)), None, 0, 3000, None)
    print("clicked", CLICK)
    sys.exit(0)
for want in ("Open window", "Settings…", "Quit"):
    if want not in flat:
        sys.exit(f"the tray menu has no {want!r}: {flat}")
print(f"tray: icon {icon}, menu {flat}")
