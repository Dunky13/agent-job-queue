# WP10, Windows: the Agents integration in Go

Go side of the Windows Agents row group. It replaces the fail-closed stub in `internal/backend/integration_windows.go`, so `agent-heavy agents status|install|remove` works on Windows. The Windows Agents page ([#241](https://github.com/Dunky13/agent-job-queue/pull/241), merged) now reads Go's answers. The design, with the options rejected, is in [ADR 0015](../adr/0015-windows-install-and-updates.md), "Agent integration, as built". Go decides everything ([ADR 0014](../adr/0014-shell-policy-in-go.md)); the shell asks and renders.

## Result

- **Real Windows implementation** (`internal/backend/integration_windows.go`), on `winsec` and the Windows seams in `platform_windows.go`. `winsec` gained `OpenAt` (open or create one child relative to a directory handle, never following or accepting a reparse point), `ReplaceAt` (rename by handle with the destination named inside a directory handle, no path fallback), `DeleteHandle`, `CreateDirectory` and `ReplaceHandle`.
- **Unix guarantees, in Windows primitives**:
  - Handle-relative: only the drive root is opened by path. Every directory below it, the file, the lock, the backup and the temporary are opened or created relative to their parent's handle (`NtCreateFile` with `RootDirectory`), with any reparse point refused. The rename and every cleanup are by handle.
  - Pinned directories (list access, no delete sharing) stay open for the operation, so none can be renamed or replaced, and each is rechecked for becoming a junction after it is made, before the lock and before each comparison. The lock is held without delete sharing.
  - Ownership: the file owned by the current user and not writable by others; the directory that holds it owned by the current user; every other directory owned by the current user, SYSTEM, Administrators or TrustedInstaller, with an access list that gives no other principal a write right below the trust anchor (the profile, or the first owned directory for a path outside it) and no right to delete or re-permission above it (the Unix "root-owned and not writable" rule, with the sticky-directory analogue for the drive root).
  - Single-link regular file, 1 MiB limit, a change between read and write refused (owner, access list, change time, size, link count and the 128-bit file ID are compared, so the same bytes in another file differ), a backup copy, an atomic replace by handle, the original's access list set on the new file through its handle before the rename.
  - Anything it cannot verify refuses and writes nothing; a refusal removes, by handle, the temporary file, a lock file it made and every directory it made.
- **Which file**: `%USERPROFILE%\.codex\AGENTS.md` (or a non-blank `AGENTS.override.md`) and `%USERPROFILE%\.claude\CLAUDE.md`, with `CODEX_HOME` and `CLAUDE_CONFIG_DIR` honored. The profile is the known folder (`winsec.Home`), never `HOME` or `USERPROFILE`. The registry is `%LOCALAPPDATA%\agent-heavy\config\runners.json` (`defaultConfigDirectory`), and the status names it in `registry`.
- **The instruction names the bare `agent-heavy`** (the installer puts its directory on `PATH`), not a path with a space.
- **Line endings and encoding**: bytes outside the section are untouched, so CRLF and a UTF-8 byte order mark stay; no mark is added. The section is LF text, so a CRLF file is mixed after an install and exact again after a remove. A file that is not valid UTF-8 (UTF-16, an ANSI code page, or binary) is refused (status and install), in words (`integrationNotTextMessage`). `runners.json` may start with a UTF-8 mark.
- **Words for Windows**: the one Unix remedy that does not apply, "try chmod 600" for `runners.json`, reads "remove their write access on the file's Security tab" on Windows. A volume without a 128-bit file ID is refused with "Instructions must be on an NTFS or ReFS volume".
- **Shared code** moved out of `integration_unix.go` into `integration.go`: the path rule, `target()`, `integrationReplacement` (the section edit), `IntegrationSnapshot` and `IntegrationMain`. Unix behavior is unchanged (its tests pass). `integrationRegistryPath` asks `homeDirectory()` and `defaultConfigDirectory()`, which equal `paths.Load()` on Unix.
- **Fixtures** `native/tests/fixtures/agents-status-windows.json` and `agents-status-registry-error-windows.json`, pinned by `TestWindowsIntegrationContractGolden` with the shared `integrationGolden` helper. The paths are those of the fixed account `C:\Users\queue-account`. The Windows app's Core tests and launch check read them (the first-read-fails case, `agents-unavailable`, keeps an injected sentence, because Go answers `agents status` for every account).
- **Test-only seam**: `AGENT_HEAVY_TEST_CONFIG` names the configuration directory in a test binary (`testing.Testing`), as `AGENT_HEAVY_TEST_HOME` names the home, so no test writes the real `runners.json`.

## Evidence

- Windows Go shards, the four Windows app jobs and the Linux and macOS Intel Go shards on this PR's head: see the PR's checks (recorded in the pull request, not here, because they run after this file is committed).
- Local: `go test ./internal/backend -run 'Integration|Registry'` passes on macOS; `GOOS=windows go vet ./internal/...` is clean. The Windows tests (`TestWindowsIntegration*`, `TestWindowsOpenAt...`) cannot run locally; the hosted Windows shards run them.
- **Races, each with a deterministic test**: a directory made on the way down turned into a junction before the next (`IntermediateDirectoryTurnedIntoAJunction`), the final directory turned into one (`DirectoryTurnedIntoAJunctionLeavesNothing`), a junction put on and taken off before any check (`JunctionComesAndGoes`), the lock deleted or the directory emptied after the first comparison (`HeldLockKeepsTheDirectoryFull`), a name swapped for a junction after the rename (`NothingFollowsTheNameAfterTheReplacement`), and a refusal leaving what it made (`RefusalRemovesWhatItMade`).
- **The real profile**: `TestWindowsIntegrationRealProfileChain` walks the CI runner's actual profile and local application data folder (no test override, read only) through the same checks and logs each directory's owner and access list; `...AsAStandardUser` repeats it under a restricted token (Administrators deny-only, no privileges). Observations are in the pull request, with the head they belong to.
- **Known folder**: `TestWindowsIntegrationIgnoresHomeVariables/known_folder` clears the test override, sets `HOME` and `USERPROFILE` to a decoy and checks that `homeDirectory()` is `winsec.Home()`.

## Not done, and limits

- **NOT PERFORMED: a real standard user's profile.** CI runs as the built-in Administrator; the restricted-token walk covers the non-elevated view of that same profile, not a separate account's profile, because creating a local account changes the machine outside a temporary area. A real agent's file on a real Windows account was not exercised either.
- **A file owned by another account** is covered only by the injected check (`TestWindowsIntegrationChecks`); CI cannot create one.
- **Not carried over by a replacement**: alternate data streams and short names. A read-only file refuses the replacement.
- **An editor that rewrites the whole file with CRLF line endings** turns the installed LF section into an edited one: status and remove refuse in words ("edited or have duplicate/unbalanced markers") rather than guess. The same holds for any tool that normalizes line endings.
- **Paths of 200 characters or more** are refused (MAX_PATH less the longest name added), where a long-path-aware build could accept them.
- **A directory that cannot be listed** by the user (traverse-only) is refused, because a pin needs list access.
- **A profile owned by another standard account** is refused with "Instructions have a non-owned or non-directory parent"; one owned by SYSTEM or Administrators is accepted.
- **A volume that cannot rename by handle** (some ReFS or Dev Drive versions are unverified) fails the update in words; there is no rename by path.

## Where the rest is tracked

The remaining Windows rows (Phone access, About and updates, Permissions, Assist, notifications) are the open rows of the Windows column in [the spec's parity table](../specs/cross-platform-desktop.md), section 4, one WP10 pull request per row group, after [Queue](wp10-queue.md), [System](wp10-windows-system.md), [Scheduling](wp10-windows-scheduling.md), [Agents](wp10-windows-agents.md) and [single instance, shortcuts and app commands](wp10-windows-instance-shortcuts.md).
