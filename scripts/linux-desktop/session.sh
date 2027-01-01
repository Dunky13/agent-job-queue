#!/bin/bash
# Inside the container, as root. Starts one headless desktop session for the unprivileged user `tester` and leaves it running;
# every later step is `session.sh as COMMAND...` (runs inside that session) or one of the helpers below.
#   session.sh start gnome|gnome-appindicator|kde|x11    start the session (one at a time: the VM is small)
#   session.sh as CMD...                                 run CMD as tester in the session (D-Bus, Wayland or X11 display set)
#   session.sh shot FILE                                 a screenshot taken from the compositor
#   session.sh keys KEY...                               keys into the compositor (X keysym names; ctrl+question)
#   session.sh stop                                      end the session
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
# The session user: the image's own uid 1000 (Ubuntu has `ubuntu`), else `tester`.
uid=1000
user=$(getent passwd $uid | cut -d: -f1 || true)
user=${user:-tester}
home=/home/$user
run=/run/user/$uid
env_file=$run/session.env

as_user() { runuser -u "$user" -- env HOME="$home" XDG_RUNTIME_DIR="$run" "$@"; }
in_session() { as_user bash -c "set -a; . $env_file; set +a; exec \"\$@\"" _ "$@"; }

# GNOME Shell and the portals want a system bus (accounts, upower, polkit); a container has none until it is started. Nothing on
# it is provided: the shell copes with services that are missing, not with a bus that is.
start_system_bus() {
  pgrep -x dbus-daemon -u 0 >/dev/null 2>&1 && return
  install -d /run/dbus && rm -f /run/dbus/pid
  dbus-daemon --system --fork
}

prepare() {
  # Xwayland (GNOME Shell starts it for X clients, and Orca needs one) makes its socket here, as any X server does: the directory is
  # the sticky, world-writable one a login creates, and a fresh container does not have it so (the runners' did not).
  install -d -m 1777 /tmp/.X11-unix
  start_system_bus
  id "$user" >/dev/null 2>&1 || useradd -m -u $uid -s /bin/bash "$user"
  install -d -o "$user" "$home"
  install -d -m 0700 -o "$user" "$run"
  : >"$env_file" && chown "$user" "$env_file"
}
export_env() { printf '%s=%q\n' "$1" "$2" >>"$env_file"; }

# The bus starts with the desktop's variables in its environment, as a login session's does: the services it activates (the portals
# above all, which pick their backend by XDG_CURRENT_DESKTOP) inherit them, and the shell is not the only one that knows where it runs.
start_bus() {
  in_session dbus-daemon --session --fork --print-address --address="unix:path=$run/bus" >/dev/null
  export_env DBUS_SESSION_BUS_ADDRESS "unix:path=$run/bus"
  # The accessibility bus: GTK tells it about every widget once it is there and switched on (what the desktop's setting does).
  in_session gdbus call --session --dest org.a11y.Bus --object-path /org/a11y/bus \
    --method org.freedesktop.DBus.Properties.Set org.a11y.Status IsEnabled '<true>' >/dev/null
  # Newer at-spi2-core has no such property (a screen reader switches itself on): only older ones take it.
  in_session gdbus call --session --dest org.a11y.Bus --object-path /org/a11y/bus \
    --method org.freedesktop.DBus.Properties.Set org.a11y.Status ScreenReaderEnabled '<true>' >/dev/null 2>&1 || true
}

wait_for() { # WHAT SECONDS CMD...
  local what=$1 end=$((SECONDS + $2))
  shift 2
  until "$@" >/dev/null 2>&1; do
    ((SECONDS < end)) || {
      echo "gave up waiting for $what" >&2
      # What the compositor said, so a failure on a machine nobody can log in to says why.
      for log in /tmp/gnome-shell.log /tmp/kwin.log /tmp/plasmashell.log /tmp/xvfb.log; do
        [[ ! -s $log ]] || { echo "--- $log" >&2; tail -n 40 "$log" >&2; }
      done
      return 1
    }
    sleep 0.5
  done
}

case ${1:-} in
  start)
    prepare
    case $2 in
      gnome | gnome-appindicator) export_env XDG_CURRENT_DESKTOP GNOME; export_env XDG_SESSION_TYPE wayland; export_env WAYLAND_DISPLAY wayland-0 ;;
      kde) export_env XDG_CURRENT_DESKTOP KDE; export_env XDG_SESSION_TYPE wayland; export_env KDE_FULL_SESSION true; export_env WAYLAND_DISPLAY wayland-0 ;;
      x11) export_env XDG_CURRENT_DESKTOP openbox; export_env XDG_SESSION_TYPE x11; export_env DISPLAY :99 ;;
    esac
    export_env XDG_RUNTIME_DIR "$run"
    export_env LANG en_US.UTF-8
    start_bus
    case $2 in
      gnome | gnome-appindicator)
        # No logind in a container: GNOME Shell picks its dummy login manager when /run/systemd/seats is missing, and dies on the
        # real one when there is no system bus to reach it (the image's packages create the directory).
        rmdir /run/systemd/seats 2>/dev/null || true
        if [[ $2 == gnome-appindicator ]]; then
          # Ubuntu's session enables this extension; a vanilla shell has to be told.
          extension=$(basename -a /usr/share/gnome-shell/extensions/*appindicator* | head -1)
          in_session gsettings set org.gnome.shell enabled-extensions "['$extension']"
        else
          # Stock GNOME: no tray host (the setting outlives a session, so an earlier one's choice is cleared).
          in_session gsettings set org.gnome.shell enabled-extensions "[]"
        fi
        in_session bash -c 'nohup gnome-shell --headless --wayland --unsafe-mode --virtual-monitor 1280x800 >/tmp/gnome-shell.log 2>&1 &'
        wait_for 'GNOME Shell on the bus' 60 in_session gdbus call --session --dest org.gnome.Shell --object-path /org/gnome/Shell \
          --method org.freedesktop.DBus.Peer.Ping
        # A fresh shell opens the overview when it has finished starting: wait for that, and leave it, so the first window is not
        # photographed behind it.
        shell_is() { [[ $(in_session gdbus call --session --dest org.gnome.Shell --object-path /org/gnome/Shell \
          --method org.gnome.Shell.Eval "$1" 2>/dev/null) == *"'$2'"* ]]; }
        wait_for 'the shell to finish starting' 60 shell_is 'Main.layoutManager._startingUp' false
        for _ in 1 2 3 4 5 6 7 8; do
          sleep 1
          shell_is 'Main.overview.visible' true && { in_session python3 "$here/mutter-input.py" key Escape; break; }
        done
        ;;
      kde)
        # KWin carries file capabilities (cap_sys_nice) that a container's bounding set does not have, so it will not even exec; it
        # runs without them (no real-time priority, which a virtual output does not need).
        # The QPainter compositor (KWIN_COMPOSE=Q): on the virtual output the GL one died the moment Spectacle asked for a screenshot.
        setcap -r "$(command -v kwin_wayland)" 2>/dev/null || true
        # Spectacle's screenshot took the virtual KWin down, and it has no Wayland capture protocol for grim: kde-shot.py asks KWin's
        # ScreenShot2 service itself, which needs its permission checks off.
        in_session bash -c 'nohup env KWIN_COMPOSE=Q KWIN_SCREENSHOT_NO_PERMISSION_CHECKS=1 kwin_wayland --virtual --width 1280 --height 800 --socket wayland-0 --no-lockscreen --no-global-shortcuts >/tmp/kwin.log 2>&1 &'
        wait_for 'the Wayland socket' 60 test -S "$run/wayland-0"
        in_session bash -c 'nohup kded6 >/tmp/kded.log 2>&1 &'
        in_session bash -c 'nohup plasmashell >/tmp/plasmashell.log 2>&1 &'
        wait_for 'the StatusNotifierWatcher' 60 in_session gdbus call --session --dest org.kde.StatusNotifierWatcher \
          --object-path /StatusNotifierWatcher --method org.freedesktop.DBus.Properties.Get org.kde.StatusNotifierWatcher IsStatusNotifierHostRegistered
        ;;
      x11)
        in_session bash -c 'nohup Xvfb :99 -screen 0 1280x800x24 -nolisten tcp -ac >/tmp/xvfb.log 2>&1 &'
        wait_for 'the X server' 30 in_session xdpyinfo
        in_session bash -c 'nohup openbox >/tmp/openbox.log 2>&1 &'
        ;;
    esac
    # What gnome-session and startplasma do once the compositor is up: the services the bus starts later (the portals, which
    # choose their backend by the desktop and need the display) get the session's environment.
    in_session dbus-update-activation-environment WAYLAND_DISPLAY DISPLAY XDG_CURRENT_DESKTOP XDG_SESSION_TYPE LANG
    echo "session $2 is up"
    ;;
  as) shift; in_session "$@" ;;
  shot)
    case $(in_session printenv XDG_CURRENT_DESKTOP) in
      GNOME) in_session gdbus call --session --dest org.gnome.Shell.Screenshot --object-path /org/gnome/Shell/Screenshot \
               --method org.gnome.Shell.Screenshot.Screenshot false false "$2" ;;
      KDE) in_session python3 /opt/aq/kde-shot.py "$2" ;;
      *) in_session import -window root "$2" ;;
    esac
    ;;
  keys)
    shift
    case $(in_session printenv XDG_CURRENT_DESKTOP) in
      GNOME) in_session python3 "$here/mutter-input.py" key "$@" ;;
      *) for key in "$@"; do in_session xdotool key "$key"; sleep 0.25; done ;;
    esac
    ;;
  stop)
    # The session's processes, by their ids (nothing is matched by name).
    # shellcheck disable=SC2046 # the ids are numbers, one word each
    kill $(ps -u "$user" -o pid= 2>/dev/null) 2>/dev/null || true
    sleep 1
    rm -rf "${run:?}"/* "$home/.config/autostart" 2>/dev/null || true ;;
  # A recorded status on a private bus (the accessibility bus and the compositor socket live in the runtime directory, which a
  # second bus would take over from the session, so it gets its own).
  fixture)
    shift
    # shellcheck disable=SC2016 # the variables are the session's, expanded by the bash it starts
    in_session bash -c 'private=$(mktemp -d); chmod 700 "$private"; echo $$ >"$XDG_RUNTIME_DIR/fixture.pid"; export WAYLAND_DISPLAY=$XDG_RUNTIME_DIR/$WAYLAND_DISPLAY XDG_RUNTIME_DIR=$private
      exec dbus-run-session -- agent-queue "$@"' _ "$@" ;;
  *) sed -n '2,9p' "$0"; exit 2 ;;
esac
