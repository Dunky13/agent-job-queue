# Real desktop sessions for the Linux app

Headless GNOME Shell, KDE Plasma and an X11 window manager in containers, with the app built from source in them and installed through the
package layout (desktop file, icons, metainfo), so the desktop identifies it as it does for a user. Written for the Linux desktop
acceptance (WP16, [handoff](../../docs/handoffs/wp16-linux-desktop-acceptance.md)).

What a session proves, and what it cannot: it is the real compositor, portals, AT-SPI and notification daemon, with input sent through the
compositor's own remote-desktop service; it is not a person at a screen (no GPU, no real pointer feel, no sound, no login screen, no
`gnome-session` or `startplasma`; the session's autostart phase is run with `dex`).

## Use

```sh
scripts/linux-desktop.sh image ubuntu            # once: the image (Dockerfile.ubuntu or Dockerfile.fedora)
scripts/linux-desktop.sh up ubuntu               # the container; builds the app in it and installs it (2 to 8 minutes)
scripts/linux-desktop.sh session ubuntu gnome-appindicator   # or: gnome (stock, no tray), kde, x11
scripts/linux-desktop.sh check ubuntu            # the checks that are the same every time (CI runs them)
scripts/linux-desktop.sh sh ubuntu /opt/aq/session.sh shot /shots/now.png
scripts/linux-desktop.sh down ubuntu

# one finite job for a shared queue (agent-heavy run -- ...): build, the app's tests, then every session of a distribution
AQ_DESKTOP_CONTAINER=aq-desktop-fedora scripts/linux-desktop/acceptance.sh fedora
```

Everything the scripts write (cargo, the target directory, screenshots) goes to `CACHE` (default `~/.cache/aq-desktop`), never into the
checkout. Screenshots are taken from the compositor (`/shots` in the container is `CACHE/shots`). The host architecture is the
session's: on an Apple Silicon Mac the app is built for arm64, which is why the packages (x86_64) are not what is installed.
Docker Desktop's VM needs about 2.5 GB of memory for one session; stop it (`session.sh stop`) before a build.

## The tools inside (`/opt/aq`)

| File | What it does |
|---|---|
| `session.sh` | `start gnome\|gnome-appindicator\|kde\|x11`, `as CMD` (run in the session), `shot FILE` (from the compositor), `keys KEY...` (into the compositor), `fixture ARGS` (the app on a recorded status and a private bus), `stop` |
| `checks.sh` | GNOME identifies the window as the app's desktop file, the tray has the mark and the menu, every control is named and none named like another (the CI job) |
| `checks-background.sh` | stock GNOME: closing the window keeps the app running, a failed job is one notification, activating it opens that job (needs the queue's `agent-heavy`) |
| `checks-kde.sh`, `checks-kde-shots.sh` | Plasma: the host, the tray and its menu over D-Bus, `Activate`, Quit, the AT-SPI audit; the pictures, in a run of their own (KWin ends on a screenshot request, see the handoff) |
| `checks-x11.sh` | Openbox: the window class is the desktop file's `StartupWMClass`, a second launch raises the window, the Permissions page with no tray host |
| `matrix.sh`, `pages.sh` | every page on the Mac's capture fixtures in light, dark, contrast and text 1.5 and 2, photographed from the compositor |
| `apptests.sh` | the app's own tests (unit, desktop file, the GTK harness under Xvfb) on this distribution's toolkit |
| `job.sh`, `acceptance.sh` | one finite, bounded job for the shared queue: a session that starts, checks, leaves its evidence and ends; `acceptance.sh DISTRO` runs build, tests and every session |
| `atspi.py` | `tree`, `audit`, `find`, `do`, `focus`: the accessibility tree and what takes focus |
| `keywalk.py` | presses a key again and again and says which accessible took focus (what Orca would read), or that none did |
| `tray_check.py`, `kde-shot.py` | the StatusNotifierItem and its DBusMenu as a host sees them (`--name`, `--click LABEL`); a KDE picture through KWin's ScreenShot2 service |
| `mutter-input.py` | keys and the pointer through Mutter's RemoteDesktop service (GNOME) |
| `pages.sh` | every page on the Mac's capture fixtures, photographed from the compositor, with a contact sheet |
| `sheet.py` | the contact sheet |
| `stage.sh`, `sync.sh`, `up.sh` | build and install the app in the container; the checkout is copied in (a bind mount shows a file that grew cut off) |

## Things found the hard way

- GNOME Shell needs a system bus, and its dummy login manager (remove `/run/systemd/seats`); without them it dies at startup.
- Portals pick their backend from `XDG_CURRENT_DESKTOP` in the bus's environment, so the session bus starts with the desktop's variables.
- Mutter ends a RemoteDesktop session that has been idle; `mutter-input.py` starts over. A click needs a nudge first, and while a
  session is open GNOME draws its screen-cast indicator in the top bar, which moves the tray icon left (x 1058, not 1120).
- A click held for half a second is a long press (`GtkGestureLongPress`): hold it for 30 ms.
- Orca 46 needs an X display even on Wayland (it runs `xkbcomp` on `DISPLAY`): the shell runs Xwayland and Orca gets `DISPLAY=:0` and
  the shell's `XAUTHORITY`.
