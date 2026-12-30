# WP10, Linux: Assist (Ask agent)

Seventh group of the WP10 pull requests for Linux ([spec](../specs/cross-platform-desktop.md) section 4; after [Queue](wp10-linux-queue.md), [System](wp10-linux-system.md), [Scheduling](wp10-linux-scheduling.md), [Agents](wp10-linux-agents.md), [About and updates](wp10-linux-about-updates.md) and [Phone access and Permissions](wp10-linux-phone-access.md)). It ports the Mac's **Ask agent** (`native/Assist/Assist.swift`; [ADR 0007](../adr/0007-agent-assist-through-harness-command.md), [spec section 8](../specs/learning-adaptive-redesign.md)) to GTK 4 and libadwaita. Go decides (ADR 0014), and Go already resolves the Linux presets, so there are no Go changes.

## What changed

- **The entry point** (`ui.rs`): **Ask agent** in the System page's header, beside Refresh, as the Mac puts its button in the System section. It exists only where something can answer (a live app, or a capture with recorded answers).
- **The dialog** (`assist_dialog.rs`, an `AdwDialog`; a bottom sheet in a narrow window), in the Mac's order and words: the intro, the **Harness** picker when more than one runner answers, the **Command** (the exact line, shell-quoted so a shell reads it back to the same argv, selectable), the custom-command warning for anything Go says is not a preset, **Include names** (off; toggling builds the report again), **Exact text to send** with its size, and **Send**. Answers show first, so they are in view when they arrive. Each suggestion shows its kind, the change itself written from the report's real names (the harness's title only says why), its reason, its source and an **Apply** with a unique accessible name. A note has no Apply. The harness's words are plain labels, never markup.
- **Go decides** (`assist.rs`): `assist prepare` gives the report, the exact text, the command (Go's, resolved for this host: no preset knowledge in Rust), the short-id mapping and the learning revision; `assist parse` decodes the answer. Both are read strictly (unknown or missing fields refused, a relative command or an unlisted runner refused, `null` maps read as empty because Go marshals a nil map that way). Each suggestion applies by its own click through the existing operations: `profiles merge|split|edit|significance` with `{revision, ...}` on standard input, `limit N`, `settings set headroom.memory|cpu`. Merge and split ask Learning's question first. The revision advances only when Go's answer shows exactly the dialog's own change (revision plus one), so a change made elsewhere makes later suggestions refuse as stale in Go's words.
- **The harness** (`harness.rs`), only after Send, as ADR 0007 says: an absolute executable and no shell; the prompt on standard input; a new directory made by `mkdtemp` (0700) and removed afterwards; an environment of `HOME`, `USER`, `LOGNAME`, `TMPDIR` and `LANG` with `PATH` made as the harness's directory then `/usr/bin:/bin:/usr/sbin:/sbin`; its own process group; a 5 minute timeout, a 1 MiB output cap and Stop each killing the whole group; the last 2 KiB of standard error in the failure message. The answer goes to Go in a private file (0600, removed) for `assist parse`.
- **The UI never blocks.** Go, the harness and each Apply run in `gio::spawn_blocking` and answer through `glib::spawn_future_local`, as `phone.rs` does. A slower earlier report is ignored (an epoch), Stop kills the group from the main thread, and closing the dialog stops a running harness and ignores what is still on its way.
- **Nothing is stored,** and the phone dashboard has no assist control.
- **Captures**: `--assist-prepared FILE` and `--assist-answer FILE` (recorded answers; the capture runs no harness and applies nothing) open the dialog over the System page, with Send clicked for the answer. Only a fixture window takes them, and a forwarded command line may not carry them (`has_test_options`).

## Decisions and words for the owner

- **Linux-only words (pending owner review).** The size is said as GNOME says it ("12.3 kB", "1.5 MB"), where the Mac says "12 KB". "The start of the answer" and "The text sent to the harness" (accessible names of the two text blocks; the Mac's blocks have none). "Ask agent stopped unexpectedly." (a worker thread that panicked). "A recorded status cannot change the queue." (captures and tests only). The button is the words "Ask agent" with no sparkles icon (no icon in the bundle), and there is no **Close** button: the dialog's header close button and Escape close it. Everything else is the Mac's words, including the two Learning questions.
- **The prompt says "macOS".** Go's prompt begins "You are helping tune Agent Queue, a macOS queue ..." and Linux sends it as Go wrote it. The accurate fix is in Go (the word by platform), which changes `assist-prepared.json`; it is not done here because it is Go's text and the fixture is shared. Alternative: leave it, the harness only reads numbers.
- **The environment is the spec's allowlist,** with no `XDG_*` or `LC_ALL`. A harness that keeps its sign-in under `XDG_CONFIG_HOME` finds it through `HOME` (the default), and one that needs more belongs in a user `assistCommand`.

## Known limits

- The answer of a learning change is Learning's detail, a shape the Linux app does not model yet (the Learning page is still a placeholder), so Apply reads its `revision` alone and not the rest (`assist.rs`, `Revision`, marked `shortcut:`). Strict reading comes with the Learning detail model.
- The group kill covers the harness's process group. A process that leaves the group (`setsid`) is not killed; the run waits at most 5 seconds for its pipes and then returns.

## Tests

- Rust, no display (`linux/tests/assist.rs`, 31 tests): Go's two fixtures read strictly (a field added or dropped refused, an impossible answer refused); every kind's effect text and operation with the exact argv and standard input; which kinds ask first; the session (nothing before Send, a stale report ignored, one Apply per suggestion, revisions); the harness against stand-in scripts (standard input byte for byte, the directory, the environment, no shell, stderr tail, output cap, timeout with a grandchild holding the pipes, Stop); Go's `assist parse` through a stand-in (the answer file is 0600 and removed); a learning change and a stale refusal through a stand-in `agent-heavy`.
- GTK (`linux/tests/gtk.rs` step 23, `gtk/assist.rs`): the button on the System page only; the dialog over Go's recorded answers (words and order, the exact text, the picker, the suggestions, unique Apply names, merge asks first, names rebuild the report); and over a stand-in `agent-heavy` and harness (nothing runs before Send, the harness gets exactly the shown text, one operation per click with the revision Go gave, a stale revision refused in Go's words, the headroom's two settings in order, Stop and Close end a running harness, no failure shown for either).
- Go: unchanged. `TestAssistContractGolden` writes the fixtures; they are not edited by hand.
- Captures (`scripts/linux-app-checks.sh`, uploaded by the `linux-app` jobs, light and dark): `linux-assist-consent-{wide,narrow}-*`, `linux-assist-answer-{wide,narrow}-*`, `linux-assist-before-wide-*`.

## NOT PERFORMED

A real Claude Code or Codex run on Linux (ADR 0007 makes that an operator check: each preset is pinned to the CLI version it was read from), a real `setsid` escape, the dialog under a screen reader (Orca), the GTK code on a developer machine (it does not build on macOS; CI is the proof), and `cargo deny` while RUSTSEC-2026-0740 is open (PR #251).

## Next

1. Windows: Ask agent on WinUI over the same `assist prepare` and `assist parse`, with its process-group equivalent (a Job Object).
2. Decide the Linux-only words and the Go prompt's "macOS" above.
3. Learning page on Linux, which gives `Revision` its strict reading.
