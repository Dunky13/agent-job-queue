---
status: accepted
---

# Windows installs per user and updates through a signed Sparkle-format feed

The owner wants a Sparkle-like in-app updater on Windows (D4 in [ADR 0013](0013-native-desktop-app-per-platform.md)). The macOS trust model is set by [ADR 0001](0001-sparkle-updates-in-place.md): an EdDSA signature on the archive and on the feed, verified before extraction, plus code signing and setup's build checks. Setup never uses `sudo`, so the Windows install must not need administrator rights either. Running jobs survive an update ([ADR 0005](0005-update-readopts-running-jobs.md)), and on Windows that includes the `agent-heavy run` processes that agents keep open in their terminals for as long as their jobs run.

The owner decided: a per-user installer without administrator rights, NetSparkle's update engine with our own WinUI screens, a Windows-only Ed25519 key, and an OV certificate held in a CA's cloud signing service. The rest of this ADR records how, and the Windows implementation choices that follow.

## Options compared (checked 2026-12-17)

| Option | Install | Update trust | UI | Fit |
|---|---|---|---|---|
| **[NetSparkleUpdater](https://github.com/NetSparkleUpdater/NetSparkle)** 3.1.0, MIT | None; runs the installer it downloads | Ed25519 on each package and, in strict mode, on the appcast through a detached `<appcast>.signature` file | Ships WinForms, WPF and Avalonia UIs; the core works with our own WinUI UI | Sparkle's appcast format and signature scheme. No delta updates. |
| **[WinSparkle](https://winsparkle.org/)** 0.9.4, MIT | None; runs the installer | EdDSA signature on the downloaded file | Its own Win32 dialogs, not Fluent | Same appcast family. The dialogs would break the Fluent requirement. |
| **[Velopack](https://docs.velopack.io/)** 1.2.161, MIT | Installs per user under `%LocalAppData%`, no administrator prompt | SHA-256 from its own feed; no built-in publisher signature check before applying. [velopack#975](https://github.com/velopack/velopack/issues/975) tracks this for macOS, and [a Windows comment on it](https://github.com/velopack/velopack/issues/975#issuecomment-5864726499) notes that the package's own updater replaces `Update.exe` before an app-side check can run | None; we build it | Best installer and delta updates, but authenticity rests on HTTPS alone, below ADR 0001's bar. |
| **MSIX with App Installer** | Per user, OS-managed updates ([App Installer file](https://learn.microsoft.com/en-us/windows/msix/app-installer/app-installer-file-overview)) | Package signature | OS | Requires package identity: new AppData files are virtualized per package ([flexible virtualization](https://learn.microsoft.com/en-us/windows/msix/desktop/flexible-virtualization)), so the CLI and the app's helpers would disagree about state unless the restricted `unvirtualizedResources` capability is granted. |
| **[winget](https://learn.microsoft.com/en-us/windows/package-manager/package/manifest)** manifests | Runs our installer | Hash in the manifest | None | A distribution channel, not an updater. Complementary. |

## Decision

### Install layout

- A per-user [Inno Setup](https://jrsoftware.org/ishelp/topic_setup_privilegesrequired.htm) installer with `PrivilegesRequired=lowest`, which never requests administrator rights, installs under `%LocalAppData%\Programs\Agent Queue`, adds the Start menu entry and the uninstall entry, and puts a `bin` directory on the user's `PATH` through `HKCU\Environment`.
- **Side by side.** Each build installs into its own `app-<build>` directory. `bin` holds small stable launchers, `agent-heavy.exe` and `agent-remote.exe`, that start the current build's binary named in a `current` file, pass through standard streams and the console, and exit with the child's exit code. Each launcher puts its child in a kill-on-close Job Object, so killing the launcher (agent tools end a timed-out command with `TerminateProcess` on the process they started) also ends the real `agent-heavy`; console control events reach the child directly, and the launcher ignores them and waits. The app has its own stable launcher, `Agent Queue.exe` in the install root, which the Start menu entry and the sign-in Run value point at. Windows cannot overwrite a running executable, and an `agent-heavy run` started before an update keeps its old build's files open until its job ends. The installer therefore never touches a previous build's directory; a later launch removes old build directories that are no longer in use. A launcher that must change is renamed before the new copy is written, which Windows allows for a running executable.
- The installer sets `CloseApplications=no` and `RestartApplications=no`. Restart Manager would otherwise close the open `agent-heavy run` processes and their jobs' callers, breaking ADR 0005. The app quits itself through the restart gate instead.
- Removal follows the macOS rule: it waits for a drained queue before stopping anything.

### Updates

- NetSparkleUpdater's core in strict security mode, with our own WinUI **About and updates** page instead of its bundled UI.
- Each release publishes `appcast-windows.xml` and its detached signature `appcast-windows.xml.signature` beside the macOS `appcast.xml` on GitHub Pages. The macOS feed embeds its signature in a trailing `sparkle-signatures` comment produced by Sparkle's `sign_update` (`internal/pages/verify.go`, `internal/pages/pages.go`). The Windows feed and the installer's enclosure signature are signed in the same delivery job by `queue-pages` with Go's `crypto/ed25519`, the Windows key read from stdin only, in the formats NetSparkle's verifier accepts. Before deploying, the Pages tool verifies both feed formats and every enclosure signature against the public keys the apps ship.
- When an update is downloaded and verified, the app runs the Go restart gate ([ADR 0014](0014-shell-policy-in-go.md)), then quits and runs the installer silently, which installs the new `app-<build>` directory, switches `current` and relaunches the app. Setup on relaunch completes the upgrade as on macOS.
- **Keys.** A separate Ed25519 key for Windows, held as a CI secret like `SPARKLE_ED_PRIVATE_KEY`. Losing or leaking one key does not affect the other platform.
- **Gates.** As on macOS: untracked builds, test-hook builds, preview mode and an incomplete installation never check or install updates. Pull requests receive no signing secrets.
- **Refusals are tested.** A tampered installer, an unsigned or tampered feed, and a feed or installer signed with the wrong key are each refused without installing, and a terminal `agent-heavy run` with a running job survives a real update.

### Code signing

- Authenticode-sign the launchers, the app, the helpers and the installer with timestamping, using an OV certificate whose key lives in the CA's cloud signing service and is usable from the distribution workflow. Since June 2023 the CA/Browser Forum requires OV keys on a hardware security module or token ([code signing options](https://learn.microsoft.com/en-us/windows/apps/package-and-deploy/code-signing-options)).
- Azure Artifact Signing (formerly Trusted Signing) is not available: individuals qualify only in the USA and Canada; organizations qualify in the USA, Canada, the EU, the UK, Australia, New Zealand, Japan, South Korea, Singapore, Switzerland, Norway and Israel ([Artifact Signing quickstart](https://learn.microsoft.com/en-us/azure/artifact-signing/quickstart)), which needs a registered business. SignPath Foundation, which Microsoft lists, offers free signing for qualifying open-source projects through its own managed pipeline; it is an alternative if the certificate cost matters, with signing moving into SignPath's pipeline instead of the distribution workflow.
- EV no longer grants immediate SmartScreen reputation: since 2024 OV and EV both build reputation through clean downloads under one consistent publisher identity ([distribution feature status](https://learn.microsoft.com/en-us/windows/apps/package-and-deploy/distribution-feature-status)). Expect SmartScreen warnings on the first releases.

### Phone access and the firewall

- Phone access is off by default. Allowing inbound LAN connections needs a Windows Firewall rule, and adding one needs administrator rights. When phone access is turned on, from the app or with `agent-remote enable`, `agent-remote` asks for elevation once to add an inbound rule for the phone-access TCP port on private networks only; the rule is port-scoped so side-by-side build directories do not invalidate it. Declining leaves phone access off with an explanation on the Phone access page. Install, updates and everything else stay without administrator rights.
- Risk to verify on a real Windows machine: Windows Firewall may still prompt for each new `app-<build>\agent-remote.exe` path, and a cancelled prompt can add program block rules that take precedence over allow rules. The phone-access and update work packages check that phone access keeps working after an update with no new prompt; if it does not, `agent-remote` moves to a stable path like the launchers.

### winget

- Publish a winget manifest (installer type `inno`, scope `user`) once releases are signed. It is a second way to install; the in-app updater stays the update path.

## Windows implementation choices

These follow from the decisions above and from D1 to D3; they are implementation choices, revisited in the scaffold work package if the evidence changes.

- **Unpackaged, self-contained.** The app ships as an unpackaged WinUI 3 app with the Windows App SDK and .NET bundled self-contained ([self-contained deployment](https://learn.microsoft.com/en-us/windows/apps/package-and-deploy/self-contained-deploy/deploy-self-contained-apps); [unpackaged WinUI apps](https://learn.microsoft.com/en-us/windows/apps/package-and-deploy/unpackage-winui-app)), because MSIX virtualizes the AppData state the CLI must share (table above).
- **Windows App SDK pin.** The current stable line is 2.7 (2.7.2, 8 December 2026) and supports Windows 10 1809 and later ([downloads](https://learn.microsoft.com/en-us/windows/apps/windows-app-sdk/downloads); [Windows App SDK](https://learn.microsoft.com/en-us/windows/apps/windows-app-sdk/)). Pin it like the Xcode and Sparkle pins and update deliberately.
- **Notification-area icon.** [H.NotifyIcon](https://github.com/HavenDV/H.NotifyIcon) for WinUI (MIT; stable 2.4.1, 2.5 in beta through 2026) for the icon, its context menu and the popup that hosts the panel. If its popup cannot meet the panel's behavior (opens next to the icon, does not take activation from the previous app, dismisses on an outside click), fall back to [`Shell_NotifyIcon`](https://learn.microsoft.com/en-us/windows/win32/api/shellapi/nf-shellapi-shell_notifyiconw) through generated P/Invoke and a borderless WinUI window. The icon's light or dark variant follows the taskbar theme (`SystemUsesLightTheme`), not the app theme. Windows 11 puts a new app's icon in the overflow area by default, so the first launch shows a one-time hint explaining how to pin it to the taskbar corner.
- **Notifications.** Windows App SDK app notifications (`AppNotificationManager`) work for unpackaged apps ([app notifications quickstart](https://learn.microsoft.com/en-us/windows/apps/develop/notifications/app-notifications/app-notifications-quickstart)). Reference the full Windows App SDK package: a self-contained app referencing only the WinUI package failed to register them ([WindowsAppSDK#6071](https://github.com/microsoft/WindowsAppSDK/issues/6071)).
- **Start at sign-in.** [`StartupTask`](https://learn.microsoft.com/en-us/uwp/api/windows.applicationmodel.startuptask) needs package identity, so the app writes its own value under `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, pointing at the stable launcher path. Windows lets the user disable that entry in Settings and Task Manager, so the switch reads the user's choice back rather than assuming its own write is in effect. Windows copy says "sign in", not "log in".

## Consequences

- One feed format and Pages pipeline for macOS and Windows; the Pages tool gains Ed25519 signing for the Windows feed and verifies two feed formats.
- No delta updates on Windows; every update downloads the full installer, tens of megabytes.
- Old build directories stay on disk until their last `agent-heavy run` ends.
- The first signed releases will show SmartScreen warnings until reputation builds.
- Enabling phone access on Windows needs one elevation prompt.
- The distribution workflow gains a Windows job for building, signing and acceptance, and the delivery job publishes two feeds.

## Considered options

- **Velopack with our own signed-feed layer.** Its installer, deltas and per-user model fit well. It loses because update authenticity would depend on custom verification wrapped around a library that replaces its own updater during the download call. Revisit if Velopack adds publisher signature checks.
- **WinSparkle.** Correct trust model, but its dialogs are not Fluent.
- **MSIX and App Installer.** OS-managed updates, but package identity virtualizes state the CLI must share, and `unvirtualizedResources` is a restricted capability.
- **In-place overwrite with Restart Manager.** Closes running `agent-heavy run` processes and their callers on every update.
- **Shared Ed25519 key with macOS.** One secret fewer, but one leak would compromise both platforms.
- **Azure Artifact Signing.** Not available to an individual in the Netherlands.
- **Microsoft Store.** Not pursued, for the same packaging reasons as MSIX.
