# Linux: Report a Problem and the crash prompt

The GTK app's side of [the Mac's](crash-report-prompt.md).

## Result

- **Report a Problem…** in the window menu opens `problem.yml` with the app version and build, the distribution
  (`os-release`) and the hardware maker, model and architecture. The form's labels no longer say macOS; field ids stay.
- A panic on the main thread writes, in `$XDG_STATE_HOME/agent-queue` (0700, files 0600):
  - `crash.json`, the only thing a report is made from: time, version, build, the place under `src/` and this crate's
    function names. No message.
  - `crash.log`, the message and backtrace, for the person. It is never read back.
- The next time the window is on screen, never over the setup window or another dialog, the entry is removed and then
  offered, in the Mac's words with "computer". Entries older than 7 days are dropped. A background start shows no
  window, so it asks nothing until the window is opened.
- **Report…** copies the details in a `text` fence and opens the form. A failed copy is said first. The signature field
  is in backticks, so `<...>` in a Rust name shows on GitHub. The link stays under 2,000 characters.
- The app sends nothing.
- Release builds keep their symbol names (`strip = "debuginfo"`, `!strip` in the PKGBUILD): without them a report has
  no function names. The app's version reaches it as `AGENT_QUEUE_VERSION` from `build-linux.sh`.

## Tests

- `linux/src/report.rs`: planted user name, host name, path and token in the message and backtrace; file modes; age and
  altered entries; link length and angle brackets.
- `linux/tests/instance.rs`: the real app panics, and its entry is read back.
- `linux/tests/gtk/report.rs`: the prompt, the failed copy, the setup window and another dialog.

## Not covered

- Native crashes outside Rust, such as a GTK abort or a segfault: nothing is recorded.
- A panic on another thread: the app goes on, so it is not offered.
- A setup window that appears after the prompt is already open lies over it.
- The real clipboard failing, a real browser, and the form on GitHub after merge (open a link once to confirm it fills).
- A distribution package that strips the binary reports the place only.
- The function names of a release build: the test reads them from a debug build.
- libadwaita 1.5 logs one GTK width warning while it measures the prompt's long heading; the heading wraps as it should.
