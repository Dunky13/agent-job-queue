# Linux: Report a Problem and the crash prompt

The GTK app's side of [the Mac's](crash-report-prompt.md).

## Result

- **Report a Problem…** in the window menu opens `problem.yml` with the app version and build, the distribution
  (`os-release`) and the hardware maker, model and architecture. The form's labels no longer say macOS; field ids stay.
- A panic on the main thread writes, in `$XDG_STATE_HOME/agent-queue` (0700, files 0600):
  - `crash.json`, the only thing a report is made from: time, version, build, the place under `src/` and this crate's
    function names. No message.
  - `crash.log`, the message and backtrace, for the person. It is never read back.
  - The first panic's record is kept while it exists, and the process that recorded it offers nothing: glib catches a
    panic in a task, so the app may not have quit.
- The next time the window is on screen, never over another dialog, the crash is offered in the Mac's words with
  "computer". It stays on offer until the person declines it or the form has opened. The setup window and the prompt
  never cover each other: a setup window that opens takes the prompt away, and closing it brings it back. A background
  start shows no window, so it asks nothing until one is opened. Entries older than 7 days are dropped. Only a regular
  file of this user's is read, up to 16 KiB, never through a link or from a pipe.
- **Report…** copies the details in a `text` fence and opens the form. A failed copy is said first. With no browser the
  app says why and shows the form's address, after any open question has been answered.
- The signature, also the title, is the place under `src/` and the innermost of this crate's functions. It is in
  backticks, so `<...>` in a Rust name shows on GitHub. The link stays under 2,000 characters.
- The app sends nothing.
- Release builds keep their symbol names (`strip = "debuginfo"`, `!strip` in the PKGBUILD), and `build-linux.sh` fails
  without them. The Arch job's namcap and any rpmlint or lintian run warn that the binary is unstripped. The app's
  version reaches it as `AGENT_QUEUE_VERSION` from `build-linux.sh`, which `build.rs` checks.

## Tests

- `linux/src/report.rs`: planted user name, host name, path and token in the message and backtrace; file modes; age and
  altered entries; link length and angle brackets.
- `linux/tests/instance.rs`: the real app panics, and its entry is read back.
- `linux/tests/gtk/report.rs`: the prompt, the failed copy, the setup window, another dialog, an open question and a job chosen from
  the tray under the prompt.

## Not covered

- Native crashes outside Rust, such as a GTK abort or a segfault: nothing is recorded.
- A panic on another thread: the app goes on, so it is not offered.
- A crash that cannot be removed from the state folder is offered again at each start.
- The real clipboard failing, a real browser, and the form on GitHub after merge (open a link once to confirm it fills).
- A distribution package that strips the binary reports the place only.
- Which functions an optimized build still names in a real crash: inlining leaves some out, and the tests read a
  debug build. The place in the code does not depend on it.
- libadwaita 1.5 logs one GTK width warning while it measures the prompt's long heading; the heading wraps as it should.
