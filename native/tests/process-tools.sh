# shellcheck shell=bash
# Sourced by the native test scripts, which run on macOS's Bash 3.2: no $BASHPID, no associative arrays,
# and no expansion of an empty array under set -u.

# descendants PID: every process below PID, one per line.
descendants() {
  local child
  for child in $(pgrep -P "$1" 2>/dev/null); do printf '%s\n' "$child"; descendants "$child"; done
}

# bounded SECONDS COMMAND...: prints COMMAND's output and gives up after SECONDS. It polls instead of waiting, so a
# command stuck in the kernel (sample can be) is abandoned: SIGKILL cannot end it, and nothing here blocks on it.
bounded() {
  local limit=$1 output command_pid ticks=0 status=0
  shift
  output=$(mktemp "${TMPDIR:-/tmp}/bounded.XXXXXX") || return 1
  "$@" >"$output" 2>&1 </dev/null &
  command_pid=$!
  while kill -0 "$command_pid" 2>/dev/null; do
    if ((ticks >= limit * 5)); then
      kill -KILL "$command_pid" 2>/dev/null
      cat "$output"
      rm -f "$output"
      return 124
    fi
    sleep 0.2
    ticks=$((ticks + 1))
  done
  wait "$command_pid" 2>/dev/null || status=$?
  cat "$output"
  rm -f "$output"
  return "$status"
}
