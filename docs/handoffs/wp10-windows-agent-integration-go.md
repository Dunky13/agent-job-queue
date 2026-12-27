# WP10, Windows: the Agents integration in Go

Go side of the Windows Agents row group. It replaces the fail-closed stub in `internal/backend/integration_windows.go`, so `agent-heavy agents status|install|remove` works on Windows. It unblocks the Windows Agents page ([#241](https://github.com/Dunky13/agent-job-queue/pull/241), draft), which showed "agent integration is not supported on windows yet". The design, with the options rejected, is in [ADR 0015](../adr/0015-windows-install-and-updates.md), "Agent integration, as built". Go decides everything ([ADR 0014](../adr/0014-shell-policy-in-go.md)); the shell asks and renders.

## Result

- **Real Windows implementation** (`internal/backend/integration_windows.go`), on the helpers `winsec` and the Windows seams in `platform_windows.go` already provide (`winsec.Open`, `Stat`, `Lstat`, `Replace`, `TryLock`, `CurrentSID`). `winsec` gained two small functions: `CreateDirectory` (owner-only inheritable directory in one step) and `ReplaceHandle` (the rename by handle, which `Replace` now calls). The file in the module also holds a raw `CreateFile` for pinned directories and the temporary file, which `winsec` has no function for.
- **Unix guarantees, in Windows primitives**: no following of symlinks, junctions or other reparse points on any directory or on the file; the file owned by the current user and not writable by others; the directory that holds it owned by the current user; parents below the trust anchor owned by the current user, SYSTEM, Administrators or TrustedInstaller with an access list that gives no other principal a write right (the Unix "root-owned and not writable" rule); single-link regular file; 1 MiB limit; a change between read and write refused (owner, access list, change time, size, link count and the 128-bit file ID are compared, so the same bytes in another file differ); a held lock; a backup copy; an atomic replace by handle; the original's access list set on the new file through its handle before the rename. Anything it cannot verify refuses and writes nothing.
- **What is not `openat`**: the files inside the pinned directory are opened by full path, not relative to the directory handle, with every directory of the path pinned (list access, no delete sharing; the directory is rechecked through its handle for becoming a junction). ADR 0015 records why and the rejected alternative.
- **Which file**: `%USERPROFILE%\.codex\AGENTS.md` (or a non-blank `AGENTS.override.md`) and `%USERPROFILE%\.claude\CLAUDE.md`, with `CODEX_HOME` and `CLAUDE_CONFIG_DIR` honored. The profile is the known folder (`winsec.Home`), never `HOME` or `USERPROFILE`. The registry is `%LOCALAPPDATA%\agent-heavy\config\runners.json` (`defaultConfigDirectory`), and the status names it in `registry`.
- **The instruction names the bare `agent-heavy`** (the installer puts its directory on `PATH`), not a path with a space.
- **Line endings and encoding**: bytes outside the section are untouched, so CRLF and a UTF-8 byte order mark stay; no mark is added. The section is LF text, so a CRLF file is mixed after an install and exact again after a remove. A file that is not valid UTF-8 (UTF-16, an ANSI code page, or binary) is refused (status and install), in words (`integrationNotTextMessage`). `runners.json` may start with a UTF-8 mark.
- **Words for Windows**: the one Unix remedy that does not apply, "try chmod 600" for `runners.json`, reads "remove their write access on the file's Security tab" on Windows.
- **Shared code** moved out of `integration_unix.go` into `integration.go`: the path rule (`integrationValidPath`, now splitting on both separators), `target()`, `integrationReplacement` (the section edit), `IntegrationSnapshot` and `IntegrationMain`. Unix behavior is unchanged (its tests pass). `integrationRegistryPath` now asks `homeDirectory()` and `defaultConfigDirectory()`, which equal `paths.Load()` on Unix.
- **Fixtures** `native/tests/fixtures/agents-status-windows.json` and `agents-status-registry-error-windows.json`, pinned by `TestWindowsIntegrationContractGolden` with the shared `integrationGolden` helper (moved to `integration_golden_test.go`, which now also names the first difference). The paths are those of the fixed account `C:\Users\queue-account`.
- **Test-only seam**: `AGENT_HEAVY_TEST_CONFIG` names the configuration directory in a test binary (`testing.Testing`), as `AGENT_HEAVY_TEST_HOME` names the home, so no test writes the real `runners.json`.

## For #241 (the Windows page)

1. Read `agents-status-windows.json` and `agents-status-registry-error-windows.json` in the Core contract tests, as the Linux shell reads its fixtures.
2. The row errors are Go's words and are shown as they come (for example "Instructions must not be group/world-writable", or the reparse-point sentence). Do not map them.
3. The page's caption "For this macOS account" becomes "For this Windows account" by the shared platform words; the "Other harness" caption names the file Go reports in `registry` (`%LOCALAPPDATA%\agent-heavy\config\runners.json`), not `~/.config/agent-heavy/runners.json`.
4. Remove the stub's sentence from the shell once it switches.

## Evidence

- Windows Go shards and the Linux and macOS Intel Go shards on this PR's head: see the PR's checks (recorded in the pull request, not here, because they run after this file is committed).
- Local: `go test ./internal/backend -run 'Integration|Registry'` passes on macOS; `GOOS=windows go vet ./internal/backend` is clean. The Windows tests (`TestWindowsIntegration*` in `integration_windows_test.go`) cannot run locally; the hosted Windows shards run them.
- **The real profile**: `TestWindowsIntegrationRealProfileChain` walks the CI runner's actual profile and local application data folder (no test override, read only) through the same checks and logs each directory's owner and access list. Its observations are in the pull request, with the head they belong to.
- **Known folder**: `TestWindowsIntegrationIgnoresHomeVariables/known_folder` clears the test override, sets `HOME` and `USERPROFILE` to a decoy and checks that `homeDirectory()` is `winsec.Home()`.

## Not done, and limits

- **A file owned by another account** is covered only by the injected check (`TestWindowsIntegrationChecks`); CI cannot create one.
- **A real agent's file on a real Windows account** was not exercised; only the real profile's directory chain is read in CI.
- **Not carried over by a replacement**: alternate data streams and short names. A read-only file refuses the replacement.
- **An editor that rewrites the whole file with CRLF line endings** turns the installed LF section into an edited one: status and remove refuse in words ("edited or have duplicate/unbalanced markers") rather than guess. The same holds for any tool that normalizes line endings.
- **Children are opened by path**, not relative to the pinned directory handle (see above).
- **Paths of 200 characters or more** are refused (MAX_PATH less the longest name added), where a long-path-aware build could accept them.
- **A directory that cannot be listed** by the user (traverse-only) is refused, because a pin needs list access.
- **A profile owned by another account** (for example created by an elevated process) is refused with "Instructions have a non-owned or non-directory parent" or the directory sentence; the directory above the profile is checked only for being a real directory.
- **An access list without DELETE for the owner** is applied after the rename; if applying fails the file stays private to the user and the error says so.
- **Network paths** (UNC) and extended-length paths are refused.
