#!/bin/bash
# Sourced by scripts/test-linux-package-inner.sh. The caller defines fail().
# pm WHAT SECONDS COMMAND...: runs a package manager under its own time limit and keeps its output in a log file
# (PM_LOG_DIR, default /tmp) instead of throwing it away. On a failure the log's tail is shown; a command that is still
# running after SECONDS is ended and named, so a stalled mirror fails here with what stalled and not with the job's timeout.
pm_count=0
pm() {
  local what=$1 seconds=$2 status=0 log
  shift 2
  log="${PM_LOG_DIR:-/tmp}/pm-$((++pm_count)).log"
  timeout -k 10 "$seconds" "$@" >"$log" 2>&1 || status=$?
  ((status == 0)) && return 0
  tail -n 40 "$log" >&2
  if ((status == 124)); then
    fail "gave up after ${seconds}s on: $what (a stalled mirror or download; the output is in $log)"
  fi
  fail "$what failed with status $status (the output is in $log)"
}
