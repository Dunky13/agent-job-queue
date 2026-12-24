#!/bin/bash
set -euo pipefail
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
temporary=$(mktemp -d)
trap 'rm -rf "$temporary"' EXIT
# What a stall leaves behind survives a job that is cancelled: the phases, one line each as it ends, and the dump below go to
# a directory the workflow uploads, and every phase prints a line before it starts, so a log that stops says where.
diagnostics=${NATIVE_DIAGNOSTICS:-$temporary/diagnostics}
mkdir -p "$diagnostics"
phases="$diagnostics/phases.csv"
printf 'name,start_seconds,elapsed_seconds,exit\n' >"$phases"
# Every step runs under a deadline that names it and samples its stacks if it stalls (native/tests/run-with-deadline.sh).
# The lines about the step go to standard error, so a step whose output is captured is not polluted by them.
step() {
  local name=$1 began=$SECONDS status=0
  printf '[%s] native step "%s" starting\n' "$(date -u +%H:%M:%S)" "$name" >&2
  bash "$root/native/tests/run-with-deadline.sh" "$name" 480 "${@:2}" || status=$?
  printf '"%s",%s,%s,%s\n' "$name" "$began" "$((SECONDS - began))" "$status" >>"$phases"
  printf '[%s] native step "%s" ended with %s after %ss\n' "$(date -u +%H:%M:%S)" "$name" "$status" "$((SECONDS - began))" >&2
  return "$status"
}
# The steps are bounded one by one, but a step's own wrapper is not, and neither is anything between the steps: this bounds the
# whole run. It names where the run is, lists every process, samples this script's descendants, then stops them.
# shortcut: the budget is a fixed 720 s, about a third more than the slowest macos-26-intel run seen (555 s); raise it only with a measured need.
whole=${NATIVE_TESTS_DEADLINE:-720}
descendants() {
  local child
  for child in $(pgrep -P "$1" 2>/dev/null); do printf '%s\n' "$child"; descendants "$child"; done
}
# bounded SECONDS COMMAND...: a command that can itself hang (sample, ps) is killed after the limit.
bounded() {
  local limit=$1 command_pid timer status
  shift
  "$@" &
  command_pid=$!
  (sleep "$limit"; kill -KILL "$command_pid" 2>/dev/null) </dev/null >/dev/null 2>&1 &
  timer=$!
  wait "$command_pid" 2>/dev/null
  status=$?
  kill "$timer" 2>/dev/null
  return "$status"
}
dump_processes() {
  local tree
  {
    printf '=== processes at %s (script %ss in)\n' "$(date -u +%H:%M:%S)" "$SECONDS"
    tree=$(descendants "$$" | paste -sd, -)
    printf '== this script and what it started\n'
    [[ -z $tree ]] || bounded 20 ps -o pid,ppid,etime,stat,command -p "$tree" || true
    printf '== the busiest processes on the machine\n'
    bounded 20 ps -axo pid,etime,pcpu,command -r | head -15 || true
    printf '=== phases so far\n'
    cat "$phases"
  } 2>&1 | tee "$diagnostics/$1.txt" >&2
}
# One line every 30 s in the live log: a runner that freezes mid-step leaves its trend up to the freeze, not a lost job.
(
  while :; do
    printf '[%s] resources: %ss in, %s processes, load %s, swap %s, %s\n' "$(date -u +%H:%M:%S)" "$SECONDS" \
      "$(bounded 10 ps -ax | wc -l | tr -d ' ')" "$(sysctl -n vm.loadavg | tr -d '{}')" \
      "$(sysctl -n vm.swapusage | sed 's/  */ /g' | cut -d' ' -f3-6)" \
      "$(bounded 10 memory_pressure -Q 2>/dev/null | grep -o 'free percentage: .*' || echo 'free percentage: unknown')" | tee -a "$diagnostics/resources.log" >&2
    sleep 30
  done
) </dev/null &
sampler=$!
# The watchdog is a subshell, not a trap: bash holds a trap until the step in the foreground ends, which is the stall.
(
  sleep "$whole"
  printf 'Native tests exceeded %s seconds in total.\n' "$whole" >&2
  dump_processes stall
  targets=()
  for target in $(descendants "$$"); do
    [[ $target == "$BASHPID" || $target == "$sampler" ]] || [[ $(ps -o ppid= -p "$target" 2>/dev/null | tr -d ' ') == "$BASHPID" ]] ||
      [[ $(ps -o ppid= -p "$target" 2>/dev/null | tr -d ' ') == "$sampler" ]] || targets+=("$target")
  done
  for target in "${targets[@]}"; do
    printf -- '--- %s (pid %s) ---\n' "$(ps -o comm= -p "$target" 2>/dev/null)" "$target" >&2
    if bounded 25 /usr/bin/sample "$target" 1 -mayDie -file "$diagnostics/sample-$target.txt" >/dev/null 2>&1; then head -80 "$diagnostics/sample-$target.txt" >&2; fi
  done
  # TERM first, so the step wrapper stops its own tree and cleanup traps run.
  for target in "${targets[@]}"; do kill -TERM "$target" 2>/dev/null || true; done
  kill -TERM "$$" 2>/dev/null
) </dev/null &
watchdog=$!
stop_watchdog() {
  local process child
  for process in "$watchdog" "$sampler"; do
    for child in $(pgrep -P "$process" 2>/dev/null); do kill "$child" 2>/dev/null || true; done
    kill "$process" 2>/dev/null || true
    wait "$process" 2>/dev/null || true
  done
}
# The step summary is written here, not by a later workflow step: a conditional run step is not allowed in a required job.
summarize() {
  [[ -n ${GITHUB_STEP_SUMMARY:-} ]] || return 0
  {
    echo '### Native test phases'
    echo '```'
    if [[ -f $phases ]]; then cat "$phases"; else echo 'no phases were recorded'; fi
    echo '```'
  } >>"$GITHUB_STEP_SUMMARY"
}
trap 'stop_watchdog; summarize; rm -rf "$temporary"' EXIT
# Every suite below links this one build of the app's code.
export AGENT_QUEUE_TEST_LIBRARY="$temporary/library"
# Every suite also links the pinned Sparkle framework.
export SPARKLE_DIR=${SPARKLE_DIR:-$(step "fetch Sparkle" bash "$root/packaging/sparkle/fetch.sh")}
step "build library" bash "$root/native/build-library.sh" "$AGENT_QUEUE_TEST_LIBRARY" "$(uname -m)" test
step "refresh tests" zsh "$root/native/tests/run-refresh-tests.sh"
step "bootstrap tests" bash "$root/native/tests/run-bootstrap-tests.sh"
step "service-management tests" bash "$root/native/tests/run-service-management-tests.sh"
step "supervisor tests" bash "$root/native/tests/run-supervisor-tests.sh"
step "build BehaviorTests" bash "$root/native/tests/build-test.sh" "$temporary/BehaviorTests" "$root/native/tests/BehaviorTests.swift"
step "BehaviorTests" "$temporary/BehaviorTests" --fixture "$root/native/tests/fixtures/queue.json" --verify-confirmation-navigation
step "build UpdateTests" bash "$root/native/tests/build-test.sh" "$temporary/UpdateTests" "$root/native/tests/UpdateTests.swift"
step "UpdateTests" "$temporary/UpdateTests"

step "build LearningTests" bash "$root/native/tests/build-test.sh" "$temporary/LearningTests" "$root/native/tests/LearningTests.swift"
step "LearningTests" "$temporary/LearningTests"
# Legacy scroll bars toggled the Learning inspector's width until AppKit aborted the window; the crash exits non-zero.
step "build fixture app" bash "$root/native/tests/build-test.sh" "$temporary/AgentQueue" "$root/native/app/AgentQueueMain.swift"
step "Learning inspector with legacy scroll bars" "$temporary/AgentQueue" --fixture "$root/native/tests/fixtures/queue.json" \
  --snapshot "$temporary/learning-legacy-scrollers.png" --snapshot-learning --snapshot-learning-open 0 --snapshot-size 1040x720 \
  -AppleShowScrollBars Always

step "build TransportTests" bash "$root/native/tests/build-test.sh" "$temporary/TransportTests" "$root/native/tests/TransportTests.swift"
step "TransportTests" "$temporary/TransportTests"

step "build AssistTests" bash "$root/native/tests/build-test.sh" "$temporary/AssistTests" "$root/native/tests/AssistTests.swift"
step "AssistTests" "$temporary/AssistTests"

step "build CrashReportTests" bash "$root/native/tests/build-test.sh" "$temporary/CrashReportTests" "$root/native/tests/CrashReportTests.swift"
step "CrashReportTests" "$temporary/CrashReportTests"

# The steps are done. Anything still running here is what could keep the job's step open after this script ends.
printf '[%s] native steps finished after %ss\n' "$(date -u +%H:%M:%S)" "$SECONDS" >&2
stop_watchdog
if [[ -n $(descendants "$$") ]]; then dump_processes leftovers; else echo "no child processes left behind" >&2; fi
