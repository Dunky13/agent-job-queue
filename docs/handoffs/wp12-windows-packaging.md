# WP12 Windows packaging

Spec: [cross-platform desktop](../specs/cross-platform-desktop.md), WP12. Decisions: [ADR 0015](../adr/0015-windows-install-and-updates.md#the-installer-as-built-wp12) and [ADR 0014](../adr/0014-shell-policy-in-go.md). Owner steps: [signing and winget](../windows-signing.md).

## Result

- A per-user Inno Setup installer, `windows/installer/AgentQueue.iss`, built by `scripts/build-windows-payload.ps1` and `scripts/build-windows-installer.ps1`. No administrator rights; the install directory goes on the user's `PATH`.
- Its `[Code]` section waits for `/WaitForPid`, takes `Local\AgentQueue.Installer`, renames both helpers to `.old-<UTC stamp><digits>.exe` before copying and renames them back when the install does not finish. `[UninstallDelete]` removes `.old-*`.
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
| Uninstall that waits for a drained queue (ADR 0015, "Install layout") | Not built |
| Publishing the installer, the update feed, the updater | WP13 |
| A signing client step for the certificate authority | Not written: it depends on the authority (owner step 5) |

## Next

1. The owner buys the certificate and follows [signing and winget](../windows-signing.md); then the spec's `signtool verify /pa` check can run.
2. WP13 publishes the installer and the appcast and starts the installer with `/WaitForPid`.
3. Run the three manual checks on real machines and fill in the table above.
