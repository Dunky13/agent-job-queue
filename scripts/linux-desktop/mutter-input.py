#!/usr/bin/env python3
"""Keys and the pointer into a headless GNOME Shell through Mutter's RemoteDesktop service (the compositor's own input).

  mutter-input.py key Tab Return ctrl+question   key names are X keysym names; modifiers join with +
  mutter-input.py moveto X Y | move DX DY | click [left|right]
"""
import os
import sys
import time
import gi

gi.require_version("Gio", "2.0")
from gi.repository import Gio, GLib  # noqa: E402

bus = Gio.bus_get_sync(Gio.BusType.SESSION)


def call(path, iface, method, params, reply="()"):
    return bus.call_sync("org.gnome.Mutter.RemoteDesktop", path, iface, method, params, GLib.VariantType(reply), 0, -1, None)


path = ""


def start():
    global path
    path = call("/org/gnome/Mutter/RemoteDesktop", "org.gnome.Mutter.RemoteDesktop", "CreateSession", None, "(o)")[0]
    call(path, "org.gnome.Mutter.RemoteDesktop.Session", "Start", None)


NAMED = {"Tab": 0xFF09, "Return": 0xFF0D, "Escape": 0xFF1B, "space": 0x20, "Up": 0xFF52, "Down": 0xFF54, "Left": 0xFF51, "Right": 0xFF53,
         "Home": 0xFF50, "End": 0xFF57, "Page_Down": 0xFF56, "Page_Up": 0xFF55, "BackSpace": 0xFF08, "Delete": 0xFFFF, "Menu": 0xFF67,
         "F10": 0xFFC7, "F6": 0xFFC3, "Shift_L": 0xFFE1, "Control_L": 0xFFE3, "Alt_L": 0xFFE9, "Super_L": 0xFFEB,
         "question": 0x3F, "comma": 0x2C, "plus": 0x2B, "minus": 0x2D, "equal": 0x3D}


def keysym(name):
    if name in NAMED:
        return NAMED[name]
    if len(name) == 1:
        return ord(name)  # Latin-1 keysyms are their code points
    raise SystemExit(f"unknown key {name}")


def key(chord):
    names = chord.split("+")
    syms = [keysym({"ctrl": "Control_L", "shift": "Shift_L", "alt": "Alt_L", "super": "Super_L"}.get(n.lower(), n)) for n in names]
    for sym in syms:
        call(path, "org.gnome.Mutter.RemoteDesktop.Session", "NotifyKeyboardKeysym", GLib.Variant("(ub)", (sym, True)))
    for sym in reversed(syms):
        call(path, "org.gnome.Mutter.RemoteDesktop.Session", "NotifyKeyboardKeysym", GLib.Variant("(ub)", (sym, False)))
    time.sleep(0.25)




def run():
    cmd, args = sys.argv[1], sys.argv[2:]
    if cmd == "key":
        for chord in args:
            key(chord)
    elif cmd == "moveto":
        # Absolute motion needs a screencast stream; the pointer clamps at the screen's corner, so go to the bottom right one (the top
        # left is GNOME's hot corner) and count back from it. The screen is the 1280x800 virtual monitor session.sh makes.
        for dx, dy in ((4000.0, 4000.0), (float(args[0]) - 1279, float(args[1]) - 799)):
            call(path, "org.gnome.Mutter.RemoteDesktop.Session", "NotifyPointerMotionRelative", GLib.Variant("(dd)", (dx, dy)))
            time.sleep(0.2)
    elif cmd == "move":
        call(path, "org.gnome.Mutter.RemoteDesktop.Session", "NotifyPointerMotionRelative", GLib.Variant("(dd)", (float(args[0]), float(args[1]))))
    elif cmd == "click":
        button = {"left": 0x110, "right": 0x111}[args[0] if args else "left"]
        # A nudge first: the client has to have seen the pointer enter and move before it takes a press.
        for dx in (1.0, -1.0):
            call(path, "org.gnome.Mutter.RemoteDesktop.Session", "NotifyPointerMotionRelative", GLib.Variant("(dd)", (dx, 0.0)))
            time.sleep(0.2)
        for state in (True, False):
            call(path, "org.gnome.Mutter.RemoteDesktop.Session", "NotifyPointerButton", GLib.Variant("(ib)", (button, state)))
            time.sleep(float(os.environ.get("CLICK_HOLD", "0.03")))  # a long press is 500 ms: a click is not one
    time.sleep(0.3)  # events still in flight are dropped with the session
    call(path, "org.gnome.Mutter.RemoteDesktop.Session", "Stop", None)


# Mutter ends a session that has been idle a while; when one is gone mid-command, the command starts over in a new session.
for attempt in range(3):
    try:
        start()
        run()
        break
    except GLib.Error as error:
        if attempt == 2 or "Object does not exist" not in error.message:
            raise
