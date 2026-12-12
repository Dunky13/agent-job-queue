---
status: accepted
---

# Agent assist runs a configured harness command and the queue exposes read-only learning data

The owner wants the connected agent to help tune the system and its learning, with consent and interaction (R14), and the app to work with any harness and any model (R28). The app contains no LLM client and should not hold API keys.

The decision (D2) has two parts.

1. **Ask agent.** The native app asks `agent-heavy assist prepare` for a redacted assist report: numbers, tags and short ids. It contains no arguments, paths, environment, usernames or hog names, and by default no project names, group labels or workload titles.
   - The app shows the exact text and command line, warns when the command is not a built-in preset, and starts the command itself only after the operator clicks Send.
   - The command is an argv with an absolute executable and no shell. Built-in presets run Claude Code print mode with no tools, and Codex exec with its shell tool, connectors and plugins disabled in a read-only sandbox. A runner in `runners.json` can set its own `assistCommand`.
   - The prompt goes on stdin. The command runs in an empty private directory with a minimal environment, a 5 minute timeout and a 1 MiB output cap.
   - No CLI command runs a harness, so an agent session cannot start a run, and the phone dashboard has no assist control.
   - The output must be one JSON object in a closed suggestion schema (merge, split, label, limit, headroom, note). `agent-heavy assist parse` decodes it strictly.
   - Suggestions show in the sheet with their source, as plain text. Each is applied by its own click through the existing CLI operations; learning changes stay revision-checked. Nothing is stored.
2. **Read-only surface.** `agent-heavy assist report`, `advice` and `system --json` expose the same data to any agent session. An agent proposes changes by printing the existing `profiles`, `limit` or `settings` commands for the operator.

The details are in the [spec](../specs/learning-adaptive-redesign.md#8-agent-assist-and-the-agent-surface-r14-r28-d2).

## Consequences

- No API keys or model choices live in the app. Authentication and model belong to the harness.
- Every change needs an operator click. A harness can be wrong or prompt-injected through labels, but it can only produce data.
- Starting or configuring the assist command is local-only, because a remote surface that sets or runs a local command would be remote code execution.
- Harness flags change over time, so each preset is pinned to the CLI version it was read from. A real probe run of each preset is an operator check, not a CI test.
- Without an inbox, suggestions last only as long as the sheet; asking again builds a fresh report.

## Considered options

- **Call a model API directly.** This needs stored keys and a provider choice, and it ties the app to one vendor.
- **Let the agent apply changes through the MCP surface.** It is faster, but it removes the consent and interaction the owner required.
- **An MCP server.** Cut: the CLI already serves every harness that can run a shell.
- **A suggestions inbox and `suggestions submit`.** Cut as more than R14 needs: an agent session can print the commands it proposes, and Ask agent shows its answer in the sheet.
- **A terminal `assist run` with confirmation on `/dev/tty`.** Cut: some harnesses give commands a terminal, so a terminal check cannot tell a person from an agent.
