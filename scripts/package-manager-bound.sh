#!/bin/bash
# Sourced by scripts/test-linux-package-inner.sh. The caller defines fail().
# pm WHAT SECONDS COMMAND...: runs a package manager under its own time limit and keeps its output in a log file
# (PM_LOG_DIR, default /tmp) instead of throwing it away. On a failure the whole log is printed, because the container that
# held the file is gone when the job ends. A command that is still running after SECONDS is ended (after PM_KILL_AFTER more
# seconds, KILL) and named as stalled, so a stalled mirror fails here with what stalled and not with the job's timeout.
pm_count=0
pm() {
  local what=$1 seconds=$2 status=0 log
  shift 2
  log="${PM_LOG_DIR:-/tmp}/pm-$((++pm_count)).log"
  timeout -k "${PM_KILL_AFTER:-10}" "$seconds" "$@" >"$log" 2>&1 || status=$?
  ((status == 0)) && return 0
  cat "$log" >&2
  # 124 is the time limit, 137 a command that ignored TERM and was killed: both are a stall.
  if ((status == 124 || status == 137)); then
    fail "gave up after ${seconds}s on: $what (a stalled mirror or download)"
  fi
  fail "$what failed with status $status"
}
