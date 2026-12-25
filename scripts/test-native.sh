#!/bin/bash
set -euo pipefail
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
# On Actions only: the step shell has no job control, so this script would share its group with the runner's step shell. Leading
# its own group makes "every process in the group" mean what this script started, including children launchd adopted. Anywhere
# else the caller owns the group (agent-heavy and Ctrl-C signal it), and a script that left it would escape them.
if [[ ${GITHUB_ACTIONS:-} == true && ${NATIVE_TESTS_OWN_GROUP:-} != 1 ]]; then
  NATIVE_TESTS_OWN_GROUP=1 exec perl -e 'use POSIX; setpgid(0, 0) or die "setpgid: $!"; exec @ARGV or die "exec: $!"' /bin/bash "$0" "$@"
fi
# shellcheck source=native/tests/process-tools.sh
. "$root/native/tests/process-tools.sh"
temporary=$(mktemp -d)
trap 'rm -rf "$temporary"' EXIT
# What a stall leaves behind survives a job that is cancelled: the phases, written as each starts and ends, and the dump below
# go to a directory the workflow uploads. Every phase prints a line before it starts, so a log that stops says where.
# A phase that started and never ended is the last line of phases.csv, with exit "running".
diagnostics=${NATIVE_DIAGNOSTICS:-$temporary/diagnostics}
mkdir -p "$diagnostics"
phases="$diagnostics/phases.csv"
printf 'name,start_seconds,elapsed_seconds,exit\n' >"$phases"
# Every step runs under a deadline that names it and samples its stacks if it stalls (native/tests/run-with-deadline.sh).
# The lines about the step go to standard error, so a step whose output is captured is not polluted by them.
step() {
  local name=$1 began=$SECONDS status=0
  printf '[%s] native step "%s" starting\n' "$(date -u +%H:%M:%S)" "$name" >&2
  printf '"%s",%s,,running\n' "$name" "$began" >>"$phases"
  bash "$root/native/tests/run-with-deadline.sh" "$name" 480 "${@:2}" || status=$?
  printf '"%s",%s,%s,%s\n' "$name" "$began" "$((SECONDS - began))" "$status" >>"$phases"
  printf '[%s] native step "%s" ended with %s after %ss\n' "$(date -u +%H:%M:%S)" "$name" "$status" "$((SECONDS - began))" >&2
  return "$status"
}
# Only names and numbers go to the artifact of this public repository: executable names, never arguments or environments.
# list_processes PID...: our processes by pid, parent, group, age, state and name.
list_processes() {
  [[ $# -gt 0 ]] || return 0
  bounded 20 ps -o pid,ppid,pgid,etime,stat,comm -p "$(IFS=,; echo "$*")" || true
}
# adopted_in_group: processes of this script's own group that launchd adopted (parent 1) and what they started, which no descendant
# walk from the script can reach. Only a script that leads its group (on Actions, see the top) can say which processes are its own.
adopted_in_group() {
  local adopted
  [[ $(ps -o pgid= -p "$$" 2>/dev/null | tr -d ' ') == "$$" ]] || return 0
  for adopted in $(ps -axo pid=,ppid=,pgid= | awk -v group="$$" '$3 == group && $2 == 1 { print $1 }'); do
    printf '%s\n' "$adopted"
    descendants "$adopted"
  done
}
# The step wrappers' descendants plus the adopted processes. $1 lists pids to leave out (the diagnostics' own helpers).
stalled_processes() {
  local pid wrapper
  {
    # Anywhere below the script, not only its children: the Sparkle fetch runs inside $(...), one subshell down.
    for wrapper in $(descendants "$$"); do
      [[ $(ps -o command= -p "$wrapper" 2>/dev/null) == *run-with-deadline.sh* ]] || continue
      printf '%s\n' "$wrapper"
      descendants "$wrapper"
    done
    adopted_in_group
  } | sort -un | while read -r pid; do
    case " $1 " in *" $pid "*) ;; *) printf '%s\n' "$pid" ;; esac
  done
}
dump_processes() {
  local tree
  {
    printf '=== processes at %s (script %ss in)\n' "$(date -u +%H:%M:%S)" "$SECONDS"
    printf '== running phase: %s\n' "$(tail -n 1 "$phases")"
    tree=$(stalled_processes "${2:-}")
    printf '== this script, what it started and its process group\n'
    # shellcheck disable=SC2086
    list_processes $tree
    printf '== the busiest processes on the machine\n'
    bounded 20 ps -axo pid,etime,pcpu,comm -r | head -15 || true
    printf '=== phases so far\n'
    cat "$phases"
  } 2>&1 | tee "$diagnostics/$1.txt" >&2
}
# One line every 30 s in the live log, for whoever watches a run. Whether these lines survive a frozen runner is unconfirmed: the
# job log of the one frozen job examined was lost.
(
  while :; do
    printf '[%s] resources: %ss in, %s processes, load %s, swap used %s of %s, %s\n' "$(date -u +%H:%M:%S)" "$SECONDS" \
      "$(bounded 10 ps -ax | wc -l | tr -d ' ')" "$(sysctl -n vm.loadavg | tr -d '{}' | xargs)" \
      "$(sysctl -n vm.swapusage | sed -n 's/.*used = \([^ ]*\).*/\1/p')" "$(sysctl -n vm.swapusage | sed -n 's/total = \([^ ]*\).*/\1/p')" \
      "$(bounded 10 memory_pressure -Q | grep -o 'free percentage: .*' || echo 'free percentage: unknown')" | tee -a "$diagnostics/resources.log" >&2
    sleep 30
  done
) </dev/null &
sampler=$!
# Evidence only, it stops nothing: the step's own limit ends a stall. It fires above the slowest healthy macos-26-intel step
# seen (640 s of 81 recent runs) and leaves its sampling budget before that limit (15 minutes in the workflow).
# shortcut: fixed at 780 s, raise it with a slower healthy run.
dump_after=${NATIVE_TESTS_DUMP_AFTER:-780}
sample_budget=${NATIVE_TESTS_SAMPLE_BUDGET:-45}
(
  sh -c 'echo $PPID' >"$temporary/watchdog.pid"
  sleep "$dump_after"
  printf 'Native tests are still running after %s seconds.\n' "$dump_after" >&2
  helpers="$sampler $(descendants "$sampler" | paste -sd' ' -) $(cat "$temporary/watchdog.pid") $(descendants "$(cat "$temporary/watchdog.pid")" | paste -sd' ' -)"
  dump_processes stall "$helpers"
  end=$((SECONDS + sample_budget))
  for target in $(stalled_processes "$helpers"); do
    # The wrappers and their timer subshells hold no stack worth sampling, and neither does a sleep: spend the budget on the phase's own processes.
    # The command line only picks what to skip; it is never printed.
    [[ $(ps -o command= -p "$target" 2>/dev/null) == *run-with-deadline.sh* || $(ps -o comm= -p "$target" 2>/dev/null) == sleep || $(ps -o comm= -p "$target" 2>/dev/null) == */sleep ]] && continue
    ((SECONDS < end)) || { printf 'Sampling budget of %ss used up.\n' "$sample_budget" >&2; break; }
    printf -- '--- %s (pid %s) ---\n' "$(ps -o comm= -p "$target" 2>/dev/null)" "$target" >&2
    if bounded 15 /usr/bin/sample "$target" 1 -mayDie -file "$diagnostics/sample-$target.txt" >/dev/null; then head -80 "$diagnostics/sample-$target.txt" >&2; fi
  done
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
    echo 'A last line with exit "running" is the phase that never finished.'
    echo '```'
    if [[ -f $phases ]]; then cat "$phases"; else echo 'no phases were recorded'; fi
    echo '```'
  } >>"$GITHUB_STEP_SUMMARY"
}
trap 'stop_watchdog; summarize; rm -rf "$temporary"' EXIT
# Every suite below links this one build of the app's code.
export AGENT_QUEUE_TEST_LIBRARY="$temporary/library"
# Every suite also links the pinned Sparkle framework.
# A failed fetch stops here, not later as a build with an empty framework path.
if [[ -z ${SPARKLE_DIR:-} ]]; then SPARKLE_DIR=$(step "fetch Sparkle" bash "$root/packaging/sparkle/fetch.sh"); fi
[[ -d $SPARKLE_DIR ]] || { echo "Sparkle is not at '$SPARKLE_DIR'." >&2; exit 1; }
export SPARKLE_DIR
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
if [[ -n $(descendants "$$"; adopted_in_group) ]]; then dump_processes leftovers; else echo "no child processes left behind" >&2; fi
