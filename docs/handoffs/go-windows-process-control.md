# Go: Windows process control replaces the fail-closed stubs

The remote service (`internal/remote`) and the backend had `shortcut:` stubs for process groups on Windows that set `cmd.Err` or returned an error. They are replaced with Job Object based control. The design and the options rejected are in [ADR 0017](../adr/0017-windows-service-process-groups.md).

## Result

- **`winproc.StartGroup`** starts a command as the leader of a named Job Object the caller owns: created suspended, assigned, resumed, with kill on close and no breakaway. A failed step kills and reaps the command. `winproc.OpenIdentified` opens a process only if it runs and has the recorded creation time, and `Verify` now builds on it. `Process.Terminate` ends one process with the SIGKILL exit code.
- **`internal/remote`, Windows**: `processGroupOf`, `signalProcess`, `signalProcessGroup` and `ownProcessGroup` are real, and a new `startOwned` starts a service child as a signalable group (the Unix form is `Setpgid` and `Start`). The supervisor's `spawn` uses it and releases the group after `Wait`. The Windows birth is the process creation time and the boot identity is `winproc.BootIdentity`, replacing the `ps` and `sysctl` paths that cannot run there (`birth_windows.go`; the `sysctl` code moved to `birth_other.go`, the Linux form to `birth_linux.go`).
- **The controller's seams take the recorded creation time**: `groupFn`, `killFn` and `killGroupFn` are `(pid, birth, ...)`. Unix ignores the birth, as before.
- **`internal/backend`, Windows**: `ownProcessGroup` is a console process group (`CREATE_NEW_PROCESS_GROUP`), the sibling of `ownSession`. The worker's own Job Object, `signalProcessGroup`, the census and the ownership checks were already in place and are unchanged.
- **Semantics on Windows** (the choices and reasons are in the ADR):
  - A group is the Job Object, named by PID and creation time. A stale creation time reads as no such process. A running process that leads no group is refused (`ErrNotMember`), not seen as gone.
  - `SIGTERM`, `SIGINT`, `SIGHUP` and `SIGKILL` end the target at once; `0` probes; any other signal is refused. A graceful-then-forced sequence ends at its first step.
  - Closing the group (after waiting for the leader) or the owner dying ends every member and frees the name.
  - Breakaway is off for service groups, so a member cannot leave unseen. The queue worker's group still allows it, so [#185](https://github.com/Dunky13/agent-job-queue/issues/185) is unchanged.

## Evidence

- Windows tests, run by the `windows-tests` jobs on `windows-2022` and `windows-2025` (`other` shard): `internal/winproc/group_windows_test.go` (the leader is in its Job Object on its first instruction, a grandchild is born in it, a breakaway is refused, terminating the group ends every member with exit code 137, closing the group ends every member and frees its name, a stale creation time is refused, a start that cannot resume kills the leader, no handle leaks over 20 cycles) and `internal/remote/process_control_windows_test.go` (the service seams: group lookup, signalling a whole group, an exited leader reading as gone, a stale identity never signalled, a process with no group refused, unsupported signals refused, release ends the members and frees the name, birth and boot identity). They wait on handles and on the helper's own report, with no sleeps for synchronization.
- Local: `GOOS=windows go vet ./...` is clean and the macOS tests of `internal/remote` and `internal/winproc` pass. The Windows tests cannot run locally.
- CI results are in the pull request, not here, because they run after this file is committed.

## Not done, and limits

- **Managed install** (`internal/backend/install_windows.go`) and the **appservices metadata read** (`internal/appservices/appservices_windows.go`) keep their fail-closed stubs. They are not process control.
- **Hooks on Windows**: `internal/backend/hooks.go` still needs `/bin/sh` and extra file descriptors, which Windows lacks, so a plugin hook cannot start there. `ownProcessGroup` no longer fails the start, but a hook would run with no group to kill; porting hooks should start them with `winproc.StartGroup`.
- **The remote tests that stay skipped on Windows** (`scripts/windows-skipped-tests.txt`) were not re-evaluated; they use POSIX shell fixtures and descriptor passing beyond the process model.
- **Phone access on Windows** is still planned: the service has process control now, but its Windows service management and the firewall rule are not done here.
- **#185** (msys and Cygwin children leaving the worker's Job Object) is not addressed.
- **No graceful stop for a service child.** A child's own shutdown (closing connections, a one second grace) does not run when it is ended by the group; the supervisor's lifeline is the orderly path.
