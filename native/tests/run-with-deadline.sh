#!/bin/bash
# Run one native test step with a deadline. On expiry, name the step, print stack samples of the
# stuck processes, stop them (TERM, then KILL) and exit 124, so a stall fails loudly before the
# job limit. Interrupting this script stops the step too (exit 130 or 143).
set -uo pipefail
name=${1:?Usage: run-with-deadline.sh NAME SECONDS COMMAND...}
seconds=${2:?}
shift 2
descendants() {
  local child
  for child in $(pgrep -P "$1" 2>/dev/null); do printf '%s\n' "$child"; descendants "$child"; done
}
# Stops the step's whole tree: TERM first so cleanup traps run, then KILL after about 5 seconds.
stop_step() {
  local targets target waited=0 alive
  targets="$(descendants "$pid") $pid"
  for target in $targets; do kill -TERM "$target" 2>/dev/null; done
  while ((waited < 50)); do
    alive=0
    for target in $targets; do kill -0 "$target" 2>/dev/null && alive=1; done
    ((alive)) || return 0
    sleep 0.1
    waited=$((waited + 1))
  done
  for target in $targets; do kill -KILL "$target" 2>/dev/null; done
}
stop_timer() {
  local child
  [[ -n ${timer:-} ]] || return 0
  for child in $(pgrep -P "$timer" 2>/dev/null); do kill "$child" 2>/dev/null; done
  kill "$timer" 2>/dev/null
}
# bounded SECONDS COMMAND...: the sample of a process stuck in the kernel can itself hang, and then the deadline never ends.
bounded() {
  local limit=$1 command_pid watch status
  shift
  "$@" &
  command_pid=$!
  (sleep "$limit"; kill -KILL "$command_pid" 2>/dev/null) </dev/null >/dev/null 2>&1 &
  watch=$!
  wait "$command_pid" 2>/dev/null
  status=$?
  kill "$watch" 2>/dev/null
  return "$status"
}
work=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/deadline.XXXXXX") || exit 1
pid=
timer=
fired=0
trap 'fired=1' USR2
trap 'stop_timer; [[ -z $pid ]] || stop_step; rm -rf "$work"; exit 130' INT
trap 'stop_timer; [[ -z $pid ]] || stop_step; rm -rf "$work"; exit 143' TERM
"$@" &
pid=$!
parent=$$
(sleep "$seconds"; kill -USR2 "$parent" 2>/dev/null) </dev/null >/dev/null 2>&1 &
timer=$!
wait "$pid"
status=$?
if [[ $fired == 1 ]] && kill -0 "$pid" 2>/dev/null; then
  printf 'Native test step "%s" exceeded its %s-second deadline.\n' "$name" "$seconds" >&2
  for target in $pid $(descendants "$pid"); do
    printf -- '--- %s (pid %s) ---\n' "$(ps -o comm= -p "$target" 2>/dev/null)" "$target" >&2
    if bounded 25 /usr/bin/sample "$target" 1 -mayDie -file "$work/$target.txt" >/dev/null 2>&1; then head -80 "$work/$target.txt" >&2; fi
  done
  stop_step
  stop_timer
  rm -rf "$work"
  exit 124
fi
stop_timer
rm -rf "$work"
exit "$status"
