#!/bin/bash
# Inside the container, with a KDE Plasma session: the pictures, in a run of their own because KWin's screenshot service took the
# virtual KWin down once (Spectacle): the app on a recorded status with its window open, the tray, and what Plasma's panel shows.
set -uo pipefail
session=/opt/aq/session.sh
fixtures=${FIXTURES:-/code/native/tests/fixtures}
$session as bash -c "nohup agent-queue --fixture $fixtures/status-linux.json --size 1000x700 >/tmp/app.log 2>&1 &"
end=$((SECONDS + 90))
until [[ $($session as python3 -W ignore /opt/aq/atspi.py tree 2>/dev/null) == *"frame name='Agent Queue'"* ]]; do
  ((SECONDS < end)) || { echo "FAILED: the window never showed" >&2; exit 1; }
  sleep 1
done
sleep 5
for n in 1 2 3; do
  $session as python3 /opt/aq/kde-shot.py "/shots/kde-shot-$n.png" || { echo "FAILED: picture $n"; exit 1; }
  sleep 3
done
echo ok
