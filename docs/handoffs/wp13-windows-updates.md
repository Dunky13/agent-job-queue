# WP13, Windows: About and updates, the update check, download and install

Spec: [cross-platform desktop](../specs/cross-platform-desktop.md), WP13 and the parity rows About and updates, Notification: update available and Status icon menu. Decisions: [ADR 0015](../adr/0015-windows-install-and-updates.md#updates-as-built-wp13), [ADR 0014](../adr/0014-shell-policy-in-go.md), [ADR 0001](../adr/0001-sparkle-updates-in-place.md), [ADR 0005](../adr/0005-update-readopts-running-jobs.md). The Linux notice is [WP10 Linux](wp10-linux-about-updates.md) and [ADR 0016](../adr/0016-linux-packaging-and-updates.md).

This file was written before the code, so it says what existed, what the ADR decides and what only the owner can do. The sections after "Owner steps" record what was built.

## What existed

- **Go owns the restart gate.** `agent-heavy update-gate run|cancel|release` (`internal/backend/update_gate.go`, with `update_gate_windows.go`) drains intake, asks the daemon to prepare a restart so running jobs are re-adopted (ADR 0005), retries a refusal every minute, and reports `draining`, `waiting`, `ready` or `cancelled` as JSON lines. It already runs on Windows.
- **Go owns the Linux check, not the Windows one.** `agent-heavy update-check` reads the Mac's signed `appcast.xml` and refuses on Windows (exit 125). Windows has its own feed and key (ADR 0015).
- **The Windows installer takes `/WaitForPid`.** `windows/installer/AgentQueue.iss` waits for the app's process, renames the helpers, copies, relaunches, and runs under `Local\AgentQueue.Installer` (WP12). Nothing starts it from the app yet, and nothing publishes it.
- **The app has the sidebar entry only.** `About and updates` is in `AppDestination` with a placeholder body; the notification-area menu has the startup line, Open, Settings, the quit explanation and Quit. `AppBuild.Number` is the build the app was linked with (0 is untracked).
- **The Pages tool is macOS-only.** `internal/pages` writes, signs (Sparkle's `sign_update`) and verifies `appcast.xml`; `backend.VerifyFeedSignature` is the one verifier of Sparkle's trailing-comment format. There is no Windows feed, no Windows key and no Windows installer on a release.
- **The distribution workflow builds a Windows installer** (job `windows`, environment `windows-signing`), signs it only when `WINDOWS_SIGNING_THUMBPRINT` exists, and keeps it as an artifact. Nothing attaches it to a release or feeds it to Pages.
- **The Mac's words and policy** are `QueueUpdatePolicy`, `RunningQueueVersion.displayVersion`, `QueueUpdateWait.menuTitle`, `QueueUpdateNotifier` and `QueueUpdatesSettings` in `native/Updates/AgentUpdates.swift`; the shared literals are `aboutPage` in `native/tests/fixtures/ui-copy.json`.

## What the ADR decides

- NetSparkle's core in strict security mode, our own WinUI page, no bundled UI (ADR 0015, "Updates").
- `appcast-windows.xml` and its detached `appcast-windows.xml.signature` beside the Mac's `appcast.xml`; the enclosure carries `sparkle:edSignature`; both signed by `queue-pages` with a **separate Ed25519 key** read from the environment, never the Mac's key.
- Before deploying, the Pages tool verifies both feed formats and every enclosure signature against the public keys the apps ship.
- The app downloads, verifies, runs Go's restart gate (ADR 0014, ADR 0005: jobs survive), starts the installer silently with its own process id (`/WaitForPid`) and quits; the installer renames the helpers, copies and relaunches. Setup on relaunch completes the upgrade.
- Untracked builds, test-hook builds, preview mode and an incomplete installation never check or install. Pull requests receive no signing secrets.
- Authenticode signing of the installer with a CA-held OV certificate (owner step).
- Refusals are tested: a tampered installer, an unsigned or tampered feed and a wrong-key signature are each refused; a terminal `agent-heavy run` survives a real update.

## What only the owner can do

None of this was done here, and none of it is done by the code.

1. **Create the Windows update signing key.** An Ed25519 key pair, separate from Sparkle's. Commit the public key (one base64 line) as `packaging/windows/update-public-key.txt`, and store the private key (base64, 32-byte seed) as the secret `WINDOWS_UPDATE_ED_PRIVATE_KEY` of the `github-pages` environment. Losing it strands every Windows installation on its build until a manual download.
2. **Build the public key into the app.** A published Windows build passes `-p:UpdatePublicKey=<that line>` (the payload script does it from the file once it exists). Without it the app says, on its page, that this build has no update key and never contacts the feed, as the Mac's build refuses a published build without its key.
3. **Buy the code-signing certificate** and follow [signing and winget](../windows-signing.md). A build that carries `-p:UpdateSigner=<certificate subject>` also requires the installer's Authenticode signature to be valid and to name that subject.
4. **Attach the signed installer to the release** (`publish` uploads only the macOS assets) and give the delivery job the installer path (`--windows-installer`); today the workflow passes none.
5. **Publish the feed.** Enable Pages delivery of `appcast-windows.xml` and `appcast-windows.xml.signature` by completing steps 1 and 4; nothing else turns it on.

## Built

Filled in as the work lands; see the sections below.
