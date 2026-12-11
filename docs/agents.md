# Connect your coding agents

Open **Agent integration** from the queue's gear menu to add queue instructions for **Codex** and **Claude Code**. Select the runners you use, review the instructions, then choose **Save instructions**. Start new agent sessions afterward. This is optional and never blocks installation or opening the queue.

<details>
<summary>Preview agent integration setup</summary>

![Agent integration setup offering Codex and Claude Code with no runners selected](screenshots/agent-integration.png)

</details>

Setup shows each instruction file and whether this app has configured it. It preserves existing text, adds its own marked section, and makes a private backup before changing an existing file. Deselecting a runner removes only that section. Existing custom rules and shared imports remain in place; the status describes this app's section only.

The command line supports the same actions:

```sh
agent-heavy agents status
agent-heavy agents install --runner codex
agent-heavy agents install --runner claude
agent-heavy agents remove --runner codex
```

Any harness can be listed in `~/.config/agent-heavy/runners.json`, a JSON array. Each entry has an `id` (lowercase letters, digits and hyphens), a `name` and an `instructionFile`, plus optional `homeVariable`, `processPatterns` and `assistCommand` (an argv array). `instructionFile` is absolute or relative to your home directory; when `homeVariable` names a set environment variable, its directory is used with the file's base name instead.

```json
[{"id": "gemini", "name": "Gemini CLI", "instructionFile": ".gemini/GEMINI.md", "homeVariable": "GEMINI_CLI_HOME"}]
```

Then `agent-heavy agents install --runner gemini` works like the built-in entries, and the app lists it in Agent integration. An invalid registry file shows an error row and leaves Codex and Claude Code unaffected.

Codex uses its global `AGENTS.md`, or its existing nonempty `AGENTS.override.md` when that takes precedence. Claude Code uses its user `CLAUDE.md`. The CLI honors `CODEX_HOME` and `CLAUDE_CONFIG_DIR`; run it from the runner's shell when using a custom profile. The app shows the paths visible in its own environment. See the official [Codex instruction discovery](https://learn.chatgpt.com/docs/agent-configuration/agents-md) and [Claude Code memory](https://code.claude.com/docs/en/memory) documentation.

These instructions guide agents; they do not intercept commands or enforce queue usage. Other runners can use the shared rule below. Installation and upgrades do not change agent instructions until you explicitly save your selections.

## Other runners

For other runners, add this rule to their shared instructions:

```text
Run resource-intensive builds, broad tests, type checks, browser suites, and
expensive generators through agent-heavy -- <command> [arguments...].
Use the same shared queue across repositories and worktrees. Keep each tool's
internal worker count conservative. Run small focused checks directly.
```
