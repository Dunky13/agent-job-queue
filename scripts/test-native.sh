#!/bin/bash
set -euo pipefail
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
temporary=$(mktemp -d)
trap 'rm -rf "$temporary"' EXIT
# Every suite below links this one build of the app's code.
export AGENT_QUEUE_TEST_LIBRARY="$temporary/library"
# Every suite also links the pinned Sparkle framework.
export SPARKLE_DIR=${SPARKLE_DIR:-$(bash "$root/packaging/sparkle/fetch.sh")}
# Every step runs under a deadline that names it and samples its stacks if it stalls (native/tests/run-with-deadline.sh).
step() { bash "$root/native/tests/run-with-deadline.sh" "$1" 480 "${@:2}"; }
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
