# Connect your coding agents

Open **Agent integration** from the queue's gear menu to add queue instructions for **Codex**, **Claude Code** and any other harness listed in the runner registry below. Select the runners you use, review the instructions, then choose **Save instructions**. Start new agent sessions afterward. This is optional and never blocks installation or opening the queue.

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

Any harness can be listed in `~/.config/agent-heavy/runners.json`, a JSON array with these fields only:

- `id`: starts with a lowercase letter, then lowercase letters, digits and hyphens, at most 32 characters.
- `name`: 1 to 64 printable characters.
- `instructionFile`: a cleaned path, absolute or relative to your home directory, with no `..` and no leading `~`, whose file name ends in `.md`.
- `homeVariable` (optional): an environment variable name such as `MY_HARNESS_HOME`, not `HOME`, `CODEX_HOME` or `CLAUDE_CONFIG_DIR`. When it is set, its directory holds the instruction file's base name.
- `processPatterns` (optional): 1 to 16 patterns, each at most 256 characters, that match the executable path of the harness's running sessions, such as `*/bin/my-harness`. `*` matches any run of characters, slashes included, and each pattern needs at least three letters or digits. Matching processes, and what they start, count as agent sessions in the resource hog list that `agent-heavy status` shows while the Mac is short of resources.
- `assistCommand` (optional): the argv **Ask agent** runs, such as `["/opt/homebrew/bin/my-harness", "--print"]`. It gets the prompt on stdin and must print the suggestion JSON. The first entry is the cleaned absolute path of the harness itself, not a shell or launcher such as `sh`, `bash`, `zsh`, `env` or `sudo`; at most 32 entries of printable text, each at most 1024 bytes. Nothing passes through a shell. The app warns that a custom command runs with your permissions, so disable the harness's tools in its arguments.

The `.config/agent-heavy` directory and every directory above it must be real directories: a symlink there (a common dotfiles setup) makes the registry unreadable and the error row names the link, so keep the registry in a real directory. The file must be a regular file you own, not a symlink, not group or world writable and under 1 MiB. Unknown fields, trailing data and `null` are rejected. An entry whose file is already managed by a built-in runner or another entry is an error. Any error shows one `runners.json` error row, loads none of your entries and leaves Codex and Claude Code unaffected; `agents install|remove --runner codex` still succeeds and exits 0, while `agents status` exits 1.

```json
[{"id": "gemini", "name": "Gemini CLI", "instructionFile": ".gemini/GEMINI.md"}]
```

Then `agent-heavy agents install --runner gemini` works like the built-in entries, and the app lists it in Agent integration. Gemini CLI's `GEMINI_CLI_HOME` replaces the whole home directory, with `GEMINI.md` under its `.gemini/` folder, so it does not fit `homeVariable`; leave it out.

Codex uses its global `AGENTS.md`, or its existing nonempty `AGENTS.override.md` when that takes precedence. Claude Code uses its user `CLAUDE.md`. The CLI honors `CODEX_HOME` and `CLAUDE_CONFIG_DIR`; run it from the runner's shell when using a custom profile. The app shows the paths visible in its own environment. See the official [Codex instruction discovery](https://learn.chatgpt.com/docs/agent-configuration/agents-md) and [Claude Code memory](https://code.claude.com/docs/en/memory) documentation.

These instructions guide agents; they do not intercept commands or enforce queue usage. Other runners can use the shared rule below. Installation and upgrades do not change agent instructions until you explicitly save your selections.

## Other runners

For other runners, add this rule to their shared instructions:

```text
Run resource-intensive builds, broad tests, type checks, browser suites, and
expensive generators through ~/.local/bin/agent-heavy -- <command> [arguments...].
Use the same shared queue across repositories and worktrees. Keep each tool's
internal worker count conservative. Run small focused checks directly. If a
tool call times out, run ~/.local/bin/agent-heavy wait JOB_ID with the job ID
that run printed instead of starting the command again.
```

The rule uses the full path because an agent's shell may not have `~/.local/bin` on its `PATH`.

## Ask agent and the read-only surface

In the app, **System > Ask agent** sends a redacted report to Claude Code or Codex (or a runner with an `assistCommand`) after you see the exact text and command and click Send. The built-in presets run each harness without tools. Each suggestion is applied by its own click. Agent sessions can read the same data, but cannot start a run:

```sh
agent-heavy assist report          # add --json for the typed report, --names to include project and group names
agent-heavy advice --json
agent-heavy system --json          # queue, resources, hogs, advice and headroom
agent-heavy profiles list --json
```

The short ids in the assist report (`g1`, `w1`) and its pseudonyms exist only in that report; no command accepts them. Take group ids from `agent-heavy profiles list --json` and workload families and the current `revision` from `agent-heavy profiles show ID --json`. To propose a change, an agent prints the exact command for you to run. Learning changes read one JSON object on stdin and refuse a stale `revision`:

```sh
echo '{"revision": 42, "targetId": "INTO_GROUP_ID"}' | agent-heavy profiles merge FROM_GROUP_ID --json
echo '{"revision": 42, "family": "WORKLOAD_FAMILY_ID"}' | agent-heavy profiles split GROUP_ID --json
echo '{"revision": 42, "label": "Go tests", "memoryFloorBytes": null, "cpuFloorCores": null}' | agent-heavy profiles edit GROUP_ID --json
agent-heavy limit 3
agent-heavy settings set headroom.memory 15
```

`edit` replaces both floors, so copy the group's current `memoryFloorBytes` and `cpuFloorCores` from `profiles show` unless you mean to clear them.
