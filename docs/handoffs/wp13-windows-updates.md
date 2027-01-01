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

- **The feed, in Go** (`internal/pages/windows_feed.go`). `appcast-windows.xml` (one item, `sparkle:os="windows"`, the enclosure signed) and its detached `appcast-windows.xml.signature` are rendered, signed with Go's `crypto/ed25519` from `WINDOWS_UPDATE_ED_PRIVATE_KEY` (read from the environment once and removed from it), verified with the public key the app ships before the site is assembled (`prepare`) and read back from the deployed site (`verify-live`), beside the Mac's existing checks. Without `--windows-installer` nothing Windows is written; the installer must already be an asset of the public release and be named for the release's version.
- **The updater** (`windows/AgentQueue.Core/Updates`, portable and tested on any OS): `NetSparkleSource` (NetSparkle 3.1.0 in strict mode: check, version comparison, installer signature) behind `UpdateHttp` (HTTPS only, redirects looked at, bounded in time and size) and a strict reader of the verified feed; `UpdateInstaller` (looks at the file, then verifies it again through a handle no one may write to or delete from and starts it with `/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /WaitForPid=<pid>`; Authenticode through WinVerifyTrust when the build names a signer); `UpdateGateProcess` (Go's gate, line by line); `UpdateSession` (the one flow and its states, the Mac's words); `FileUpdateStore` (the choice, the last attempt, the build notified, the update marker); `UpdateView` and `TrayUpdateLines` (what the page and the menu show, as data).
- **The app**: `UpdatesPage` (About and updates), `UpdateService` and `WindowsUpdateNotifier` (one app notification per new build), the menu's two lines and Install Update (`TrayCommand.InstallUpdate`, which opens the page), `AppBuild.Update` (version, published, key, feed and signer from assembly metadata that `build-windows-payload.ps1 -Published` fills), the quit through the app's ordinary `QuitAsync`, and the release of the gate's drain once the new build's helpers are up.
- **The workflow**: the Windows job builds a published build (`-Published`); `delivery` has two new steps that switch the Windows feed on only with the secret and the committed public key, and the Windows key reaches the one step that signs. `windows-update` is a new required CI job.
- **NetSparkle** is a new package (`NetSparkleUpdater.SparkleUpdater` 3.1.0, MIT, with `NetSparkleUpdater.Chaos.NaCl` 0.9.4, MIT), locked in the three `packages.lock.json` files. Reason: ADR 0015 chose it; its verifier is the Ed25519 implementation (no cryptography of our own), and its appcast reader and version comparison are the engine's. The licence notice is in `THIRD-PARTY-NOTICES.md`, and the payload script installs that file beside the app. Its bundled UIs, registry configuration and installer start are not used.

## Tests

- **Go** (`internal/pages/windows_feed_test.go`, `windows_local_test.go`): the feed against a golden file; signed and verified with throwaway keys; refused for another key, a changed byte of the feed, a tampered, truncated, appended or malformed signature, a tampered or truncated installer, another release, a second item, a document type and a lying length; names; the secret only from the environment and nothing written without an installer; `prepare` and `verify-live` with and without the Windows feed; and the loopback acceptance helper. `internal/tooling` pins the workflow: the key reaches one step, only when the feed is on, delivery does not wait for the Windows job, and the glyph list has Download.
- **Core** (`windows/AgentQueue.Core.Tests/Updates`, throwaway keys made in the tests, an HTTPS server in memory): a signed feed is offered with its fields and nothing else is sent; an older or equal build is current; a tampered feed (four different bytes), a tampered, missing, misshapen or oversized signature, another key, an installer signed by another key; no key, an HTTP feed, a redirect to HTTP or to another host, too many redirects; an oversize, non-UTF-8 or BOM feed; a server that does not answer; 18 strict-reading refusals; a download under a fixed name whatever the server says; a truncated, oversize, empty or tampered download and one that is cancelled leave no file; an HTTP installer address; the verifier never reading a key from the working directory; the installer started with `/WaitForPid`; a file swapped after the check (and, on Windows, a write, delete or move while it starts); Authenticode only when a signer is configured; the private folder; the whole flow in order with fakes, the waiting line, retries, cancels, failures at each step, one operation at a time, the next start; the Mac's words from `ui-copy.json` and the Swift source; the settings file; and Windows' own Authenticode check on a signed and an unsigned program.
- **The page** (`UpdatesPage.Proof.cs`, `windows-app` job): the proof walks check, up to date, available with notes, the links, a failed download, downloading, cancel, waiting, the choice kept and refused, and the install through the real controls; captures in light, dark and narrow for every state (`updates-*`), including the page of a real test-hook build, which never checks.
- **End to end** (`scripts/test-windows-update.ps1`, job `windows-update`): two builds of the real app that trust a throwaway key and read a local HTTPS feed; build 11 is installed, a queue job runs through it, UI Automation presses Check for Updates… and Install Update, and build 12 is installed and running, finished the update, and the job, its `agent-heavy run` and the daemon survived.

## Evidence (PR #276, Windows jobs at 373abc75)

| Spec check | Where | Test |
|---|---|---|
| The page in each state (checking, up to date, available with notes, downloading, waiting, waiting failed, failed, install failed, last install not finished, untracked, pull request, no key, test build), light, dark and narrow | `windows-app` (artifact `Windows-app-<attempt>`: `updates-*`) | `scripts/test-windows-app.ps1`, cases `updates-*` |
| The page's proof: no network on opening, the flow through the real controls, the menu's lines, the choice kept and refused, contrast | `windows-app` | `updates-proof-*`, `UpdatesPage.Proof.cs` (25 checks or more) |
| An update from build N to N+1 while a job runs: the job, its `agent-heavy run` and the daemon survive, the new build runs and finishes the update | `windows-update` (artifact `Windows-update-<attempt>`) | `scripts/test-windows-update.ps1` |
| Tampered feed, tampered signature, wrong key, older build, truncated and oversize download, file swapped after the check, http URL, redirect to http | `windows-app-tests`, and the macOS-independent Core tests | `UpdateSourceTests`, `UpdateInstallTests` |
| Windows' own Authenticode check accepts Microsoft's signed program and refuses an unsigned one | `windows-app-tests` | `WindowsOwnCheckAcceptsASignedProgram...` |
| The feed: written, signed, verified with both formats, nothing without an installer; the workflow's switched-off state | `tooling-tests`, Go | `internal/pages/windows_feed_test.go`, `TestWindowsFeedIsSwitchedOffWithoutTheOwnersKey` |

## Landing order

#272 and #275 are on main and merged into this branch. The tray's update lines went into #275's one list: `TrayMenuItems.For(startupLine, canRetry, updates)` takes the `TrayUpdateLines` (two new kinds, `InstallUpdate` and `UpdateWaiting`), the themed menu and the native one both draw them, and `TrayMenuUpdateTests` pins their place above the startup line.

## Review findings, round one (behaviour and spec)

Fixed: the gate runs in a Job Object that ends with the app, a quit cancels a waiting update and gives the drain back first, and every start releases (M1); a notification's launch argument opens the page, registration at start, and the uninstaller removes it (M2, S10); a failed installer starts the app again and waits 180 s (S1, S2; the quit step joins #280's `QuitSteps` when that lands); Cancel wins until the commit point under one lock (S3, m2); settings are one locked read-change-save and consent is read where the request is made (S4); the keyboard is handed on before a button goes, answers are announced once and percentages never, and a scheduled failure is not read out (S5, S6, m11); the page and General work down to 360 px (S7); Install Update is in the quick panel's foot (S8); the update test waits for the drain files to go and proves a start releases the drain of a killed gate (S9); the queue being closed has its own sentence, Cancel says it is stopping, the bar is named, a full disk is said as one, the folder is cleared after an update, the note about the last install goes, and the Mac's "no published build number" note is shown (m1 to m10, m12). The spec rows stay out of this PR on purpose.

## Found by the first Windows run

A cancelled download deleted its temporary file while the download still held it open (Windows refuses; fixed by ending the download first); the page asked for the keyboard focus before it was shown (a crash in the captures); a local feed's own port was refused as a link (the end-to-end update never saw build 12); an indeterminate progress bar never lets a capture settle (paused in test-hook captures).

## NOT PERFORMED

- Everything with a real key, certificate, release or feed (above).
- Authenticode against a real signed installer (the check is run on a signed and an unsigned program only).
- An update on Windows 10 or on a machine with a real notification setting; a real toast (the notification code compiles and a recorded run proves when it is sent, not Windows showing it).
- "Stop waiting" of the supervisor's startup states.
- The themed menu with update lines in a real Windows session (the lines are in the list both menus draw; the launch check's menu captures do not show one).
