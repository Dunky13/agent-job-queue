#!/bin/bash
# Run one native test step with a deadline. On expiry, name the step, sample the stuck
# processes' stacks, stop them and exit 124, so a stall fails loudly before the job limit.
set -uo pipefail
name=${1:?Usage: run-with-deadline.sh NAME SECONDS COMMAND...}
seconds=${2:?}
shift 2
descendants() {
  local child
  for child in $(pgrep -P "$1" 2>/dev/null); do printf '%s\n' "$child"; descendants "$child"; done
}
"$@" &
pid=$!
(sleep "$seconds"; kill -0 "$pid" 2>/dev/null && kill -USR2 $$ 2>/dev/null) &
timer=$!
expired=0
trap 'expired=1' USR2
wait "$pid"
status=$?
if [[ $expired == 1 ]]; then
  printf 'Native test step "%s" exceeded its %s-second deadline.\n' "$name" "$seconds" >&2
  for target in $pid $(descendants "$pid"); do
    printf -- '--- %s (pid %s) ---\n' "$(ps -o comm= -p "$target" 2>/dev/null)" "$target" >&2
    sample "$target" 1 -mayDie 2>&1 | sed -n '1,60p' >&2 || true
  done
  for target in $(descendants "$pid") $pid; do kill -KILL "$target" 2>/dev/null; done
  exit 124
fi
kill "$timer" 2>/dev/null
exit "$status"
