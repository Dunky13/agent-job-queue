---
status: proposed
---

# Windows installs per user and updates through a signed Sparkle-format feed

The owner wants a Sparkle-like in-app updater on Windows (D4 in [ADR 0013](0013-native-desktop-app-per-platform.md)). The macOS trust model is set by [ADR 0001](0001-sparkle-updates-in-place.md): an EdDSA signature on the archive and on the feed, verified before extraction, plus code signing and setup's build checks. Setup never uses `sudo`, so the Windows install must not need administrator rights either. The app is unpackaged (ADR 0013), because MSIX virtualizes new AppData files away from the CLI.

## Options compared (checked 2026-12-17)

| Option | Install | Update trust | UI | Fit |
|---|---|---|---|---|
| **[NetSparkleUpdater](https://github.com/NetSparkleUpdater/NetSparkle)** 3.1.0, MIT | None; runs the installer it downloads | Ed25519 on each package and, in strict mode, on the appcast itself; can write Sparkle's `sparkle:edSignature` attribute | Ships WinForms, WPF and Avalonia UIs; the core works with our own WinUI UI | Same appcast format and signature scheme as macOS, so `internal/pages` (which already signs and verifies Sparkle feeds with `crypto/ed25519`) can produce the Windows feed. No delta updates. |
| **[WinSparkle](https://winsparkle.org/)** 0.9.4, MIT | None; runs the installer | EdDSA signature on the downloaded file | Its own Win32 dialogs, not Fluent | Same appcast family. The dialogs would break the Fluent requirement. |
| **[Velopack](https://docs.velopack.io/)** 1.2.161, MIT | Installs per user under `%LocalAppData%`, no administrator prompt | SHA-256 from its own feed only; no publisher signature check before applying ([velopack#975](https://github.com/velopack/velopack/issues/975)) | None; we build it | Best installer and delta updates, but authenticity rests on HTTPS alone, below ADR 0001's bar, unless we add a signed-feed layer of our own in a security path. |
| **MSIX with App Installer** | Per user, OS-managed updates ([App Installer file](https://learn.microsoft.com/en-us/windows/msix/app-installer/app-installer-file-overview)) | Package signature | OS | Requires package identity: AppData writes are virtualized per package ([flexible virtualization](https://learn.microsoft.com/en-us/windows/msix/desktop/flexible-virtualization)), so the CLI and the app's helpers would disagree about state unless the restricted `unvirtualizedResources` capability is granted. |
| **[winget](https://learn.microsoft.com/en-us/windows/package-manager/package/manifest)** manifests | Runs our installer | Hash in the manifest | None | A distribution channel, not an updater. Complementary. |

## Decision

- **Installer.** A per-user [Inno Setup](https://jrsoftware.org/ishelp/topic_setup_privilegesrequired.htm) installer with `PrivilegesRequired=lowest`, which never requests administrator rights, installs to `%LocalAppData%\Programs\Agent Queue`, adds the Start menu entry and the uninstall entry, and puts `agent-heavy.exe` and `agent-remote.exe` on the user's `PATH` through `HKCU\Environment`. No step needs administrator rights. Removal follows the macOS rule: it waits for a drained queue before stopping anything.
- **Updater.** NetSparkleUpdater's core in strict security mode, with our own WinUI "About and updates" page instead of its bundled UI. Each release publishes `appcast-windows.xml` beside the macOS `appcast.xml` on GitHub Pages, with Ed25519 signatures on the installer and the feed, produced and verified by the existing Pages tool. When an update is downloaded and verified, the app runs the Go restart gate ([ADR 0014](0014-shell-policy-in-go.md)), then quits and runs the installer silently, which relaunches the app; setup on relaunch completes the upgrade as on macOS.
- **Keys.** A separate Ed25519 key for Windows, held as a CI secret like `SPARKLE_ED_PRIVATE_KEY`. Same format and tooling, but losing or leaking one key does not affect the other platform.
- **Code signing.** Authenticode-sign the app executables, the helpers and the installer with timestamping. [Azure Artifact Signing](https://learn.microsoft.com/en-us/windows/apps/package-and-deploy/code-signing-options) (formerly Trusted Signing) validates individual developers only in the United States and Canada; organizations elsewhere, including the EU, are eligible with an established business identity. For an individual maintainer in the Netherlands the route is an OV code-signing certificate whose key lives in the CA's cloud signing service, usable from the distribution workflow. EV no longer grants immediate SmartScreen reputation: since 2024 OV and EV both build reputation through clean downloads under one consistent publisher identity ([distribution feature status](https://learn.microsoft.com/en-us/windows/apps/package-and-deploy/distribution-feature-status)). Expect SmartScreen warnings on the first releases.
- **Gates.** As on macOS: untracked builds, test-hook builds, preview mode and an incomplete installation never check or install updates. Pull requests receive no signing secrets.
- **winget.** Publish a winget manifest (installer type `inno`, scope `user`) once releases are signed. It is a second way to install, and the in-app updater stays the update path.

## Open for the owner

- **Certificate provider.** Which CA's OV certificate with cloud key storage, and under which legal identity. If Artifact Signing opens to EU individuals, switching is cheaper per year, but a new certificate restarts SmartScreen reputation.

## Consequences

- One feed format, signature scheme and Pages pipeline for macOS and Windows; the Pages tool learns a second feed.
- No delta updates on Windows; every update downloads the full installer, tens of megabytes.
- The first signed releases will show SmartScreen warnings until reputation builds.
- The distribution workflow gains a Windows job for building, signing and acceptance, and the delivery job publishes two feeds.
- An installer-based update replaces files only after the app and its helpers quit, so the restart gate's drain and prepare sequence is identical to macOS.

## Considered options

- **Velopack with our own signed-feed layer.** Its installer, deltas and per-user model fit well. It loses because update authenticity would depend on custom verification code wrapped around a library that applies packages on its own schedule (it can replace `Update.exe` during the download call). Revisit if Velopack adds publisher signature checks.
- **WinSparkle.** Correct trust model, but its dialogs are not Fluent.
- **MSIX and App Installer.** OS-managed updates, but package identity virtualizes state the CLI must share, and `unvirtualizedResources` is a restricted capability.
- **Microsoft Store.** Not pursued, for the same packaging reasons.
