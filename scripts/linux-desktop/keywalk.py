#!/usr/bin/env python3
"""The keyboard-only walk: press one key again and again in the running GNOME session and say, after each press, which accessible
took the focus (what Orca would announce) or that none did.

  keywalk.py [--key Tab] [--max 80] [--app agent-queue] [--then KEY...]

Stops when a node is focused a second time (the cycle is closed). Exit 1 if a press moved the focus nowhere, or a focused node has no
name (besides the ones GTK names by content), or the walk never closed.
"""
import argparse
import sys
import time
import gi

gi.require_version("Atspi", "2.0")
from gi.repository import Atspi, GLib, Gio  # noqa: E402

NAMED = {"Tab": 0xFF09, "ISO_Left_Tab": 0xFE20, "Return": 0xFF0D, "Escape": 0xFF1B, "space": 0x20, "Down": 0xFF54, "Up": 0xFF52,
         "Right": 0xFF53, "Left": 0xFF51, "Home": 0xFF50, "End": 0xFF57, "Shift_L": 0xFFE1, "Control_L": 0xFFE3}

bus = Gio.bus_get_sync(Gio.BusType.SESSION)


def call(path, iface, method, params, reply="()"):
    return bus.call_sync("org.gnome.Mutter.RemoteDesktop", path, iface, method, params, GLib.VariantType(reply), 0, -1, None)


SESSION = "org.gnome.Mutter.RemoteDesktop.Session"


def press(session, chord):
    syms = [NAMED.get({"ctrl": "Control_L", "shift": "Shift_L"}.get(n, n)) or ord(n) for n in chord.split("+")]
    for sym in syms:
        call(session, SESSION, "NotifyKeyboardKeysym", GLib.Variant("(ub)", (sym, True)))
    for sym in reversed(syms):
        call(session, SESSION, "NotifyKeyboardKeysym", GLib.Variant("(ub)", (sym, False)))


def states(node):
    mask = node.get_state_set()
    return [s.value_nick for s in Atspi.StateType.__enum_values__.values()
            if s.value_nick in ("checked", "selected", "expanded", "pressed", "sensitive", "editable", "has-popup", "checkable") and mask.contains(s)]


def first_label(node, depth=0):
    """What Orca reads for a row that has no name of its own: the text of what it holds."""
    if depth > 4:
        return None
    for i in range(node.get_child_count()):
        child = node.get_child_at_index(i)
        if child is None:
            continue
        if child.get_role_name() == "label" and child.get_name():
            return child.get_name()
        found = first_label(child, depth + 1)
        if found:
            return found
    return None


def position(node):
    """Where a node is among its parents: two rows with the same words are still two."""
    path = []
    while node is not None and node.get_role_name() != "application":
        path.append(node.get_index_in_parent())
        node = node.get_parent()
    return tuple(path)


def states_all(node):
    mask = node.get_state_set()
    return {s.value_nick for s in Atspi.StateType.__enum_values__.values() if s.value_nick != "invalid" and mask.contains(s)}


def describe(node):
    parent = node.get_parent()
    name = node.get_name()
    return {"role": node.get_role_name(), "name": name, "desc": node.get_description(), "states": states(node),
            "in": parent.get_name() if parent else None, "held": None if name else first_label(node), "at": position(node)}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--key", default="Tab")
    parser.add_argument("--max", type=int, default=80)
    parser.add_argument("--app", default="agent-queue")
    parser.add_argument("--then", nargs="*", default=[])
    parser.add_argument("--page", type=int, help="select this sidebar row first (0 is Queue), the way a screen reader's 'select' does")
    args = parser.parse_args()

    events = []

    def on_event(event):
        if event.detail1 == 1 and event.source.get_application().get_name() == args.app:
            events.append(event.source)

    listener = Atspi.EventListener.new(on_event)
    listener.register("object:state-changed:focused")
    session = call("/org/gnome/Mutter/RemoteDesktop", "org.gnome.Mutter.RemoteDesktop", "CreateSession", None, "(o)")[0]
    call(session, SESSION, "Start", None)
    context = GLib.MainContext.default()

    def next_focus(key, seconds=2.0):
        events.clear()
        press(session, key)
        end = time.time() + seconds
        while not events and time.time() < end:
            context.iteration(False)
            time.sleep(0.02)
        time.sleep(0.15)  # the last event wins: a press may move focus through a container first
        while context.iteration(False):
            pass
        return describe(events[-1]) if events else None

    def find(node, wanted, depth=0):
        if depth > 40:
            return None
        if wanted(node):
            return node
        for i in range(node.get_child_count()):
            child = node.get_child_at_index(i)
            found = find(child, wanted, depth + 1) if child is not None else None
            if found is not None:
                return found
        return None

    desktop = Atspi.get_desktop(0)
    application = next(desktop.get_child_at_index(i) for i in range(desktop.get_child_count())
                       if desktop.get_child_at_index(i).get_name() == args.app)
    if args.page is not None:
        sidebar = find(application, lambda n: n.get_role_name() == "list" and n.get_child_count() >= 9
                       and n.get_child_at_index(0).get_role_name() == "list item")
        Atspi.Selection.select_child(sidebar, args.page)
        time.sleep(1.0)
    for key in args.then:
        next_focus(key)
    seen, problems = [], 0
    for index in range(args.max):
        found = next_focus(args.key)
        if found is None:
            print(f"{index + 1:3}. {args.key}: NOTHING TOOK THE FOCUS")
            problems += 1
            continue
        key = (found["role"], found["name"], found["held"], found["desc"], found["at"][-4:])
        shown = found["name"] or (f"<{found['held']}>" if found["held"] else "")
        line = f"{index + 1:3}. {found['role']} {shown!r} {found['states']}" + (f" ({found['desc'][:50]!r})" if found["desc"] else "")
        if not found["name"] and not found["held"]:
            line += "   <- NO NAME"
            problems += 1
        print(line)
        if key in seen:
            print("the cycle closed")
            break
        seen.append(key)
    else:
        print("the walk did not close within the limit")
        problems += 1
    time.sleep(0.3)
    call(session, SESSION, "Stop", None)
    sys.exit(1 if problems else 0)


main()
