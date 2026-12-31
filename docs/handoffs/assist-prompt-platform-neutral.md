# Assist prompt names no platform

## Result

The prompt Ask agent sends (`assistPrompt`, `internal/backend/assist.go`) called Agent Queue "a macOS queue". The Linux and Windows apps send the same Go-built text, so a harness there was told the wrong platform. It now says "a desktop queue". Nothing else in the prompt or the JSON report names a platform.

The terminal form of `agent-heavy assist report` started with `Mac:`. It now starts with `Machine:` on every platform. The harness never reads that form.

## Decisions

- **No `runtime.GOOS` in the prompt.** Nothing in the instructions needs the platform to tune well (the report already carries cores, memory, limit and headroom), and a GOOS-dependent prompt would make `assist-prepared.json` differ by the OS that wrote it. The existing `hostWords` helper stays for sentences that already name the Mac.
- The closed suggestion schema and the redaction rules are unchanged (spec section 8.1 and 8.4).

## Evidence

- `native/tests/fixtures/assist-prepared.json` was rewritten by `go test ./internal/backend -run TestAssistContractGolden -update`, not by hand. Its only change is the prompt's first sentence.
- `TestAssistReportTextState` and the Unix assist test assert `Machine:`.
- The spec's section 8.3 now says the instructions name no platform.

## Not checked

- Swift (`native/tests/AssistTests.swift`) reads the fixture; it runs in macOS CI, not locally.
- No harness was run on Linux or Windows with the new wording.
