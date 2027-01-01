#!/bin/bash
# On the host: the whole manual acceptance for one distribution as ONE finite job for the shared queue (agent-heavy run -- this): build
# and install the app in the container, then stock GNOME (background mode, then the appearance matrix), KDE Plasma and X11, each a
# session that starts, checks, leaves its evidence in CACHE/shots and ends (job.sh). Each session has its own bound; the container
# is stopped at the end of each. Usage: acceptance.sh fedora|ubuntu   (AQ_DESKTOP_CONTAINER, CACHE as in up.sh)
# Ubuntu has no KDE session in its image; its GNOME with the AppIndicator extension is `job.sh ubuntu gnome-appindicator`.
set -uo pipefail
distro=${1:?fedora or ubuntu}
here=$(cd -- "$(dirname -- "$0")" && pwd)
"$here/up.sh" "$distro" || exit 1
status=0
"$here/apptests.sh" "$distro" || status=$?
sessions=(gnome x11)
[[ $distro == fedora ]] && sessions=(gnome kde kde-shots x11)
for session in "${sessions[@]}"; do
  case $session in gnome) bound=2700 ;; *) bound=900 ;; esac
  BOUND=$bound "$here/job.sh" "$distro" "$session" "$distro-$session" || status=$?
done
exit "$status"
