#!/bin/bash
# Inside the container, with an X11 session (session.sh start x11: Xvfb with Openbox) and the app installed: the window class is the
# desktop file's StartupWMClass, a second launch raises the window, and with no tray host and no notification service the
# Permissions page says so.
set -euo pipefail
session=/opt/aq/session.sh
fail() { echo "FAILED: $*" >&2; exit 1; }
until_true() { local what=$1 end=$((SECONDS + $2)); shift 2; until "$@" >/dev/null 2>&1; do ((SECONDS < end)) || fail "gave up after $2 s waiting for $what"; sleep 0.5; done; }
window() { $session as xdotool search --onlyvisible --name "Agent Queue" | head -1; }

echo "== the app starts from its desktop file"
$session as gio launch /usr/share/applications/io.went.AgentQueue.desktop
until_true "the window" 60 bash -c "[[ -n \$($session as xdotool search --onlyvisible --name 'Agent Queue' | head -1) ]]"
id=$(window)
class=$($session as xprop -id "$id" WM_CLASS)
echo "$class"
want=$(sed -n 's/^StartupWMClass=//p' /usr/share/applications/io.went.AgentQueue.desktop)
[[ $class == *"\"$want\""* ]] || fail "WM_CLASS is $class, the desktop file says StartupWMClass=$want"
$session as xprop -id "$id" _GTK_APPLICATION_ID _NET_WM_NAME
$session shot /shots/x11-01-launch.png
echo "== a key closes the window (Ctrl+W, through Openbox); the app keeps running"
$session keys ctrl+w
until_true "the window to go" 20 bash -c "[[ -z \$($session as xdotool search --onlyvisible --name 'Agent Queue' | head -1) ]]"
pgrep -f 'agent-queue$' >/dev/null || fail "the app ended with its window"
echo "== a second launch raises it and gives it focus"
$session as gio launch /usr/share/applications/io.went.AgentQueue.desktop
until_true "the window again" 30 bash -c "[[ -n \$($session as xdotool search --onlyvisible --name 'Agent Queue' | head -1) ]]"
until_true "focus" 15 bash -c "[[ \$($session as xdotool getwindowfocus getwindowname) == 'Agent Queue' ]]"
echo "== no tray host and no notification service: the Permissions page says so"
# The row is found from the window's own position (an X11 window manager places it): the sidebar's last row is 413 px below the
# window's top and 85 px in, in the 960x680 window.
geometry=$($session as xdotool getwindowgeometry --shell "$(window)")
eval "$geometry"
$session as xdotool mousemove $((X + 85)) $((Y + 413)) click 1
sleep 2
$session shot /shots/x11-02-permissions.png
echo ok
