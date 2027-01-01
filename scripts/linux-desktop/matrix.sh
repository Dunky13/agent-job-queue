#!/bin/bash
# Inside the container, with a GNOME session running: every page on the Mac's capture fixtures, for the settings a desktop changes
# under the app, each a contact sheet (pages.sh): light, dark, high contrast, and text scaled 1.5 and 2. Where the session has a
# Settings portal the app follows the system; where it does not (Ubuntu 24.04's portal 1.18 in a container) ADW_DEBUG_COLOR_SCHEME and
# ADW_DEBUG_HIGH_CONTRAST stand in, which is said in the handoff.
set -euo pipefail
tag=${1:?a tag for the file names}
session=/opt/aq/session.sh
gs() { $session as gsettings set "$@"; }
reset() {
  gs org.gnome.desktop.interface color-scheme default
  gs org.gnome.desktop.interface text-scaling-factor 1.0
  gs org.gnome.desktop.a11y.interface high-contrast false
}
run() { echo "== $1"; /opt/aq/pages.sh "$tag-$1" 1100; }
trap reset EXIT
reset
# Nothing of an earlier check is left open over the windows (a notification list, the overview).
$session keys Escape Escape
# MATRIX picks the runs (default all): "scale15 scale20" repeats only those.
wanted() { [[ " ${MATRIX:-light dark contrast scale15 scale20} " == *" $1 "* ]]; }
wanted light && run light
wanted dark && { gs org.gnome.desktop.interface color-scheme prefer-dark; run dark; reset; }
wanted contrast && { gs org.gnome.desktop.a11y.interface high-contrast true; run contrast; reset; }
wanted scale15 && { gs org.gnome.desktop.interface text-scaling-factor 1.5; run scale15; reset; }
wanted scale20 && { gs org.gnome.desktop.interface text-scaling-factor 2.0; run scale20; reset; }
pgrep -x gnome-shell >/dev/null || { echo "GNOME Shell died during the matrix" >&2; exit 1; }
