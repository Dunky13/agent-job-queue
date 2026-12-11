---
status: proposed
---

# Agent assist runs a configured harness command and the queue exposes read-only learning data

The owner wants the connected agent to help tune the system and its learning, with consent and interaction (R14), and the app to work with any harness and any model (R28). The app contains no LLM client today and should not hold API keys.

The decision (D2) has two parts.

1. **Ask agent.** The native app builds a redacted assist report: numbers, tags and pseudonymous ids. It contains no arguments, paths or environment, and by default no project names, group labels or workload titles.
   - The app shows the exact report and command line, warns when the command is not an unmodified preset, and runs the command only after the operator clicks Send.
   - The command is configurable, uses an absolute path, and runs headless: for example Claude Code print mode or Codex exec, in presets that disable tools.
   - The prompt goes on stdin. The command runs in an empty private directory with a minimal environment, a 5 minute timeout and a 1 MiB output cap.
   - The CLI equivalent needs confirmation on a terminal and has no `--yes`, so an agent session cannot start a run.
   - The output must be one JSON object in a closed suggestion schema. Go decodes it strictly.
   - Valid suggestions wait in an inbox with their source shown, rendered as plain text. Each is applied by one click through the existing revision-checked mutations.
2. **Read-only surface.** `agent-heavy` CLI reads expose the same learning and system data to any agent session, plus one inbox-only `suggestions submit`, which never mutates learning. An MCP server is deferred to a follow-up.

A runner registry replaces the hard-coded Codex and Claude lists, so any harness can receive instructions and act as the assist command. The details are in the [spec](../specs/learning-adaptive-redesign.md#8-agent-assist-and-the-agent-surface-r14-r28-d2).

## Consequences

- No API keys or model choices live in the app. Authentication and model belong to the harness.
- Every change needs an operator click. A harness can be wrong or prompt-injected through labels, but it can only produce data.
- Starting or configuring the assist command is local-only, because a remote surface that sets or runs a local command would be remote code execution.
- The phone dashboard can view suggestions, but it can apply only learning-shape kinds. Parallel-limit, headroom and floor suggestions apply on the Mac.
- Harness flags change over time, so each preset is pinned and probed for no-tools behaviour. A preset that cannot be made no-tools is not shipped.

## Considered options

- **Call a model API directly.** This needs stored keys and a provider choice, and it ties the app to one vendor.
- **Let the agent apply changes through the MCP surface.** It is faster, but it removes the consent and interaction the owner required.
- **An MCP server now.** Sessions that prefer tools get them directly, but it adds a dependency and a surface. It is deferred because the CLI already serves every harness.
