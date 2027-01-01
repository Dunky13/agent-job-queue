#!/bin/bash
# On the host: ONE finite step for the shared queue (agent-heavy run -- scripts/linux-desktop/job.sh DISTRO SESSION [TAG]): start the
# container, start the session, run that session's checks as a script, leave the evidence in CACHE/shots, stop the container. A bound
# ends it whatever happens; nothing stays open in between.
#   SESSION: gnome-appindicator (checks.sh), gnome (checks-background.sh, then the appearance matrix), kde (checks-kde.sh), kde-shots (its
#   pictures, a run of their own), x11 (checks-x11.sh)
set -euo pipefail
distro=$1 session=$2 tag=${3:-$2}
export CACHE=${CACHE:-$HOME/.cache/aq-desktop}
name=${AQ_DESKTOP_CONTAINER:-aq-desktop-session-$distro}
bound=${BOUND:-1500}
trap 'docker stop -t 5 "$name" >/dev/null 2>&1 || true' EXIT
docker start "$name" >/dev/null
docker exec "$name" bash -c 'rm -rf /opt/aq && mkdir -p /opt/aq && cp -a /code/scripts/linux-desktop/. /opt/aq/'
docker exec "$name" /opt/aq/session.sh stop >/dev/null 2>&1 || true
# The session a check script runs in: kde-shots in kde, gnome-matrix in gnome.
kind=${session%-shots}
kind=${kind%-matrix}
docker exec "$name" /opt/aq/session.sh start "$kind"
case $session in
  gnome-appindicator) script=/opt/aq/checks.sh ;;
  gnome) script="/opt/aq/checks-background.sh && /opt/aq/matrix.sh $tag" ;;
  gnome-matrix) script="MATRIX='${MATRIX:-scale15 scale20}' /opt/aq/matrix.sh $tag" ;;
  kde) script=/opt/aq/checks-kde.sh ;;
  kde-shots) script=/opt/aq/checks-kde-shots.sh ;;
  x11) script=/opt/aq/checks-x11.sh ;;
  *) echo "unknown session $session" >&2; exit 2 ;;
esac
status=0
timeout "$bound" docker exec "$name" bash -c "$script" || status=$?
# The last picture, except on KDE, where asking KWin for one is the kde-shots run's business.
[[ $session == kde* ]] || timeout 60 docker exec "$name" /opt/aq/session.sh shot "/shots/$tag-end.png" >/dev/null 2>&1 || true
# The compositor's and the shell's own words, next to the pictures.
docker exec "$name" bash -c 'for log in gnome-shell kwin plasmashell kded xvfb openbox app; do [[ -s /tmp/$log.log ]] && cp "/tmp/$log.log" "/shots/$0-$log.log"; done; true' "$tag"
echo "session $session on $distro ended with status $status (processes killed for memory in the container: $(docker exec "$name" sed -n 's/^oom_kill //p' /sys/fs/cgroup/memory.events 2>/dev/null)); evidence in $CACHE/shots"
exit "$status"
