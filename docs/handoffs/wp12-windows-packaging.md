# WP12 Windows packaging

Spec: [cross-platform desktop](../specs/cross-platform-desktop.md), WP12. Decisions: [ADR 0015](../adr/0015-windows-install-and-updates.md#the-installer-as-built-wp12) and [ADR 0014](../adr/0014-shell-policy-in-go.md). Owner steps: [signing and winget](../windows-signing.md).

## Result

- A per-user Inno Setup installer, `windows/installer/AgentQueue.iss`, built by `scripts/build-windows-payload.ps1` and `scripts/build-windows-installer.ps1`. No administrator rights; the install directory goes on the user's `PATH`.
- Its `[Code]` section waits for `/WaitForPid`, takes `Local\AgentQueue.Installer`, renames both helpers to `.old-<UTC stamp><digits>.exe` before copying and renames them back when the install does not finish. `[UninstallDelete]` removes `.old-*`.
- Before an install or an uninstall changes anything, the folder is checked for files in use; if any, a running app is asked to quit (`AgentQueue.exe --quit`, bounded, answered only for the program installed beside it), and an app that was closed for nothing is started again. A silent run that cannot free the folder logs why and fails with nothing changed, and the uninstaller deletes this product's files itself before Inno does (from a list the build writes and the installer keeps cumulative; a person's files and folders stay, with a note in the log), so one of its own files that it cannot delete fails the run ([ADR 0015](../adr/0015-windows-install-and-updates.md#quitting-the-app-for-an-install-or-an-uninstall)).
- `internal/selfexec` has a Windows form: a self-spawn starts the image the process runs now, not the path `os.Executable` recorded.
- `installWindowsHolderState` tells a daemon exiting from a renamed image from an unowned holder.
- The distribution workflow gained a `windows` job that builds, signs (when `WINDOWS_SIGNING_THUMBPRINT` exists) and keeps the installer as an artifact. Nothing publishes it.
- A winget manifest template in `packaging/winget`, filled by `scripts/winget-manifest.ps1` and checked with `winget validate`.

## Evidence

| Spec check | Where it runs | Test |
|---|---|---|
| Install, update and uninstall without administrator rights | `windows-installer` (windows-2025), a process with the runner's token minus Administrators (deny-only) and every privilege, at Medium integrity (`internal/wintest`); a real local standard-user account is not used, because a scheduled task never started for a fresh account and `Start-Process -Credential` gives an installer no window station | `scripts/test-windows-installer.ps1`, case "standard user" (`TestInstallerAsAStandardUser`) |
| The signing path: installer, uninstaller, helpers, `AgentQueue.dll` and the app carry the signer; a Microsoft-signed file is left alone; no certificate means an `-unsigned` build | `windows-installer`, a throwaway self-signed certificate | case "signing path" |
| An install over a running `agent-heavy run` leaves it running and puts the new file at the same path | `windows-installer` | case "running job" |
| `.old-*` removed at a later launch once unused; uninstall leaves none | `windows-installer`, the real installed app | cases "running job", every case's uninstall |
| An install after a killed one restores the helpers | `windows-installer`; `windows-app-tests` | case "killed installer"; `AnInstallerKilledAfterItsRenamesLeavesItsNewestImageToBeRestoredNotDeleted` |
| A scanner holding an executable without `FILE_SHARE_DELETE` aborts cleanly, names restored | `windows-installer` | case "scanner" |
| An aborted update leaves a working `agent-heavy.exe` | `windows-installer` | case "aborted update" |
| An uninstall, and an update run by hand, with the real app running: it quits, everything goes or installs; an app that does not quit, or a job that still uses the helpers, stops the run with nothing changed and a non-zero exit | `windows-installer`, the real app (build 3) | case "running app" (8a to 8m: running app, update by hand, another copy, an app that does not quit, an older app, a job through the real app, an update that closed the app and stopped, a late refusal, a person's files, folders and a junction left alone, a list of installed files that is in use during an update, that is cumulative, or that is damaged, an app that quits late); case 9 (`TestInstalledAppJobsFollowAJunctionTheUserMade`): jobs of an app the installer started read through a junction the user made; `QuitCommandTests` |
| An update started while the app is still exiting waits; a timed out wait changes nothing | `windows-installer` | case "waits" |
| `os.Executable` after a rename | `windows-tests` | `TestWindowsSelfSpawnAfterTheImageIsRenamed` |
| The holder check and adoption while the old daemon exits from a renamed image | `windows-tests` | `TestWindowsHolderRunningFromARenamedImageIsExitingNeverOwned`, `TestWindowsHolderRenamedWhileItsOldAppRunsIsRefused`, `TestWindowsHolderUnderAnEndingSuperviseIsExiting`, `TestWindowsSuperviseAdoptsADaemonRunningFromARenamedImage` |
| `winget validate` passes; a broken manifest fails | `windows-winget` | `scripts/test-winget-manifest.ps1` |

## Not done

| Item | Status |
|---|---|
| `signtool verify /pa` on the installer and the app | NOT PERFORMED: no certificate exists. The workflow skips signing with a notice; the owner steps are in [signing and winget](../windows-signing.md) |
| Windows 10 22H2: a running image is renamed and the new file written | NOT PERFORMED (the runners are Windows Server images; the rename is tested there and on no Windows 10 client) |
| Windows 11: the same | NOT PERFORMED |
| The manifest installs in Windows Sandbox | NOT PERFORMED |
| An installer killed between the renames and the copy | The next install, or the app before every start attempt (`ImageKeeper`, `OldImages.Restore`, under the installer's lock), renames the newest `.old-*` back; when an installer holds the lock the supervisor's diagnostic says the helper was not put back yet. Covered by the "killed installer" case and C# tests, including `TheFirstRestoreIsNotSkippedWhenAnInstallerHoldsTheLockAndTheCleanupRunsOnce` |
| A failed copy leaves the app's own files mixed | Documented in ADR 0015; [#200](https://github.com/Dunky13/agent-job-queue/issues/200) |
| `installWindowsHolderState` has no caller | By design until Windows setup exists; the tests pin the contract |
| Uninstall that waits for a drained queue (ADR 0015, "Install layout") | Not built: an uninstall stops with a message while a job uses the helpers; waiting is an owner choice (ADR 0015, "Quitting the app for an install or an uninstall") |
| Interactive Retry and Cancel for the quit and the in-use look | NOT PERFORMED: a message box cannot be driven in CI; the silent paths are tested |
| Publishing the installer, the update feed, the updater | WP13 |
| A signing client step for the certificate authority | Not written: it depends on the authority (owner step 5) |

## Next

1. The owner buys the certificate and follows [signing and winget](../windows-signing.md); then the spec's `signtool verify /pa` check can run.
2. WP13 publishes the installer and the appcast and starts the installer with `/WaitForPid`.
3. Run the three manual checks on real machines and fill in the table above.
