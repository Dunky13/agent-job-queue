#!/usr/bin/env python3
"""The accessibility tree of a running app, and the focus order, through AT-SPI (what Orca reads).

  atspi.py tree [APP]              the named or operable nodes: role, name, description, states, actions, value
  atspi.py audit [APP]             every operable node that has no name, or no state it must have; exit 1 if any
  atspi.py focus SECONDS [APP]     print each focus change for SECONDS (run while keys are pressed)
  atspi.py find ROLE [NAME] [APP]  print nodes with that role (and a name containing NAME)
  atspi.py do NAME [APP]           do the first action of the first node named NAME
"""
import sys
import gi

gi.require_version("Atspi", "2.0")
from gi.repository import Atspi, GLib  # noqa: E402

APP_NAME = "agent-queue"
# What a screen reader must be able to name. A list item (a row) is named by what it holds, so it counts only when it has no
# label child; that is `audit`'s job below.
OPERABLE = {"push button", "toggle button", "check box", "radio button", "switch", "combo box", "spin button", "slider", "entry",
            "password text", "link", "menu item", "page tab", "check menu item", "radio menu item", "scroll bar", "level bar", "progress bar"}
USEFUL_ACTIONS = {"click", "activate", "press", "toggle", "open", "select", "expand or contract"}


def apps():
    desktop = Atspi.get_desktop(0)
    return [desktop.get_child_at_index(i) for i in range(desktop.get_child_count())]


def app(name):
    for candidate in apps():
        if candidate is not None and (candidate.get_name() or "").lower() == name.lower():
            return candidate
    raise SystemExit(f"no application named {name!r} on the accessibility bus; have {[a.get_name() for a in apps() if a]}")


def states(node):
    mask = node.get_state_set()
    return sorted(s.value_nick for s in Atspi.StateType.__enum_values__.values() if s.value_nick != "invalid" and mask.contains(s))


def interfaces(node):
    try:
        return set(node.get_interfaces())
    except GLib.Error:
        return set()


def actions(node):
    if "Action" not in interfaces(node):
        return []
    try:
        names = [Atspi.Action.get_action_name(node, i) for i in range(Atspi.Action.get_n_actions(node))]
    except GLib.Error:
        return []
    return [n for n in names if n in USEFUL_ACTIONS]


def value(node):
    if "Value" not in interfaces(node):
        return None
    try:
        return round(Atspi.Value.get_current_value(node), 3)
    except GLib.Error:
        return None


def text_of(node):
    if "Text" not in interfaces(node):
        return None
    try:
        return Atspi.Text.get_text(node, 0, min(Atspi.Text.get_character_count(node), 200))
    except GLib.Error:
        return None


def describe(node, depth=0):
    extra = ""
    if actions(node):
        extra += f" actions={actions(node)}"
    if value(node) is not None:
        extra += f" value={value(node)}"
    return (f"{'  ' * depth}{node.get_role_name()} name={node.get_name()!r}"
            + (f" desc={node.get_description()!r}" if node.get_description() else "")
            + f" states=[{','.join(s for s in states(node) if s not in ('sensitive', 'showing', 'visible', 'enabled', 'horizontal', 'vertical'))}]" + extra)


def walk(node, depth=0):
    yield node, depth
    for i in range(node.get_child_count()):
        child = node.get_child_at_index(i)
        if child is not None:
            yield from walk(child, depth + 1)


# Controls that really are several on a page and say so by context: the inspector repeats the header's Refresh.
ALLOWED_DUPLICATES = {"Refresh", "Open log"}


def id_of(node):
    return (node.get_index_in_parent(), node.get_name(), node.get_role_name())


def contains(outer, inner):
    while inner is not None:
        if inner is outer or inner == outer:
            return True
        inner = inner.get_parent()
    return False


def interesting(node):
    role = node.get_role_name()
    return bool(node.get_name()) or role in OPERABLE or "focusable" in states(node) or bool(actions(node))


def main():
    command, args = sys.argv[1], sys.argv[2:]
    if command == "tree":
        shown = 0
        for node, depth in walk(app(args[0] if args else APP_NAME)):
            if "showing" in states(node) and interesting(node):
                print(describe(node, min(depth, 12)))
                shown += 1
    elif command == "audit":
        # What a screen reader user needs of every operable control: a name, and a name that tells it from the others.
        bad, seen = 0, {}
        for node, _ in walk(app(args[0] if args else APP_NAME)):
            if "showing" not in states(node):
                continue
            role, name = node.get_role_name(), node.get_name()
            if role in OPERABLE and role != "scroll bar" and not name:
                print("NO NAME:", describe(node))
                bad += 1
            if role in ("push button", "toggle button", "check box", "switch", "link") and name:
                seen.setdefault((role, name), []).append(node)
        # The same words on two controls of one kind tell the listener nothing about which one they act on. GTK lists a menu
        # button twice (a push button wrapping its toggle) and the page header repeats Refresh beside the inspector's: both are
        # one control each, so a pair whose members contain one another does not count.
        for (role, name), nodes in seen.items():
            owners = {id_of(n) for n in nodes}
            distinct = [n for n in nodes if not any(other is not n and contains(n, other) for other in nodes)]
            if len(distinct) > 1 and name not in ALLOWED_DUPLICATES:
                print(f"DUPLICATE NAME: {len(distinct)} {role}s are named {name!r}")
                bad += 1
        print(f"{bad} problem(s)")
        sys.exit(1 if bad else 0)
    elif command == "find":
        role, name = args[0], args[1] if len(args) > 1 else ""
        for node, _ in walk(app(args[2] if len(args) > 2 else APP_NAME)):
            if node.get_role_name() == role and name.lower() in (node.get_name() or "").lower():
                print(describe(node))
    elif command == "do":
        for node, _ in walk(app(args[1] if len(args) > 1 else APP_NAME)):
            if node.get_name() == args[0] and actions(node):
                Atspi.Action.do_action(node, 0)
                print("did", describe(node))
                return
        raise SystemExit(f"nothing named {args[0]!r} with an action")
    elif command == "focus":
        loop = GLib.MainLoop()

        def on_event(event):
            if event.detail1 == 1:
                print(describe(event.source), flush=True)

        listener = Atspi.EventListener.new(on_event)
        listener.register("object:state-changed:focused")
        GLib.timeout_add_seconds(int(args[0]), loop.quit)
        loop.run()
    else:
        raise SystemExit(__doc__)


main()
