# Windows signing and winget

How the Windows installer is signed, what the owner has to put in place first, and how the winget manifest gets
submitted. Nothing here is in place yet: the certificate does not exist, and until it does the distribution workflow
builds an unsigned installer and says so in its log.

## What the workflow does

The `Build and sign the Windows installer` job in `.github/workflows/distribution.yml` builds the app and both helpers
from the commit CI verified, signs them, compiles the installer (ISCC signs the installer and the uninstaller it embeds),
installs and uninstalls the finished installer as a smoke test and keeps it as the workflow artifact
`Agent-Queue-Windows-<version>`. It publishes nothing itself. Only when the owner has switched the update feed on
([below](#the-update-feed)) do the later jobs use what it built: `publish` puts its installer into the draft release with
the macOS assets (the release is immutable once published, so it cannot be added afterwards), and `windows-delivery` signs
the feed for it.

Signing is `scripts/sign-windows.ps1`. It is gated on one secret, `WINDOWS_SIGNING_THUMBPRINT`:

- **Secret absent or empty.** The script writes the notice `Authenticode signing skipped` (a GitHub annotation, visible
  on the run page), lists the files it left unsigned, reports `signed=false` and exits 0. The build goes on, and its
  installer file and artifact are named `...-unsigned`, so an unsigned build cannot pass for a signed one. Setting the
  repository variable `WINDOWS_SIGNING_REQUIRED` to `true` turns a missing certificate into a failed job.
- **Secret present.** It signs every `.exe` and `.dll` of the payload whose signature is not already valid (so
  `AgentQueue.dll` and third-party DLLs are signed and Microsoft's runtime files are left alone), then the installer and
  its uninstaller, with `signtool sign /fd SHA256 /td SHA256 /tr <timestamp> /sha1 <thumbprint>`. Each file is verified
  with `signtool verify /pa` and must carry a timestamp countersignature (`/pa` does not require one, and without it the
  signature would expire with the certificate). Any failure fails the job.

**Why the job rebuilds.** CI uploads no Windows artifact the way it uploads the macOS app, so there is no digest to
verify. The job builds the exact commit that passed CI, with the pinned tool versions (`scripts/check-windows-toolchain.ps1`
fails on a different Inno Setup or winget), and runs the install, check and uninstall smoke test on what it signed. The
full acceptance runs in CI on every change, on installers built from the same scripts. Producing the installer in CI and
signing that exact artifact is the stricter design, and is what to move to once the first signed release exists.

## Owner steps

These need the owner, an account and money, so none of them is done and none is done by an agent.

1. **Buy an OV code signing certificate** whose key lives in the certificate authority's cloud signing service
   (ADR 0015, "Code signing"; since June 2023 OV keys must sit on a hardware security module). Azure Artifact Signing
   is not available to this project; SignPath Foundation is the alternative for open-source projects, and moves signing
   into SignPath's own pipeline instead of this workflow.
2. **Read the authority's instructions for GitHub Actions.** Every authority ships a signing client for Windows that
   registers the cloud certificate in the machine's certificate store, so that `signtool ... /sha1 <thumbprint>` works.
   It needs credentials (an API key, a client certificate, a one-time-password seed), which belong in the
   `windows-signing` environment's secrets, never the repository's.
3. **Create the environment.** In the repository settings, create the environment `windows-signing` and restrict its
   deployment branches to `main`. The distribution job names it, so branches cannot reach what it holds. It does not exist
   yet, and neither branch rule nor reviewers are set. Required reviewers would make each signing run wait for an owner's
   approval, **and** the macOS publication of that build waits with it: `publish` waits for the Windows job so that the
   installer can go into the immutable release with the other assets (a job that fails or is skipped never holds it up,
   only one that is waiting for approval does). Add reviewers only if you accept that wait.
4. **Add the secrets to that environment** (environment secrets, not repository secrets). `WINDOWS_SIGNING_THUMBPRINT`: the certificate's SHA-1 thumbprint, forty
   hexadecimal digits. Add the authority's own credentials beside it, under the names its client documents.
5. **Add the client setup step.** Put the authority's setup step (install the client, authenticate it with those
   secrets) in the two signing steps of the `windows` job in `.github/workflows/distribution.yml`, before the
   `sign-windows.ps1` line. It is not written yet because it depends on the authority; the script and the secret gate
   do not change.
6. **Optional variable.** `WINDOWS_SIGNING_TIMESTAMP_URL` in the repository variables: the authority's RFC 3161
   timestamp service. The default is `http://timestamp.digicert.com`.
7. **Run the distribution workflow for a main build** and check the run: the notice is gone, the job log shows
   `Signed and verified <n> file(s).`, and on a Windows machine `signtool verify /pa Agent-Queue-Setup-<version>-x64.exe` (without `-unsigned`)
   passes. The spec's WP12 row needs that check, which is why it stays open until the certificate exists.

Expect SmartScreen warnings on the first signed releases: both OV and EV build reputation through clean downloads
under one publisher identity.

## winget

`packaging/winget` holds the manifest template (a version, an installer and a default locale file, schema 1.10.0,
installer type `inno`, scope `user`, and `/NoLaunch` so a silent winget install does not relaunch the app).
`scripts/winget-manifest.ps1` fills in a release's version and installer URL, downloads the installer, hashes it and
validates the result with `winget validate`. CI validates the template and a filled-in copy on every change
(`scripts/test-winget-manifest.ps1`), and checks that a broken manifest is refused.

Nothing submits a manifest. When there is a signed release:

1. Run `scripts/winget-manifest.ps1 -Version <v> -Url <release URL of Agent-Queue-Setup-<v>-x64.exe> -Output <dir>`.
2. Submit the three files to [microsoft/winget-pkgs](https://github.com/microsoft/winget-pkgs) under
   `manifests/d/Dunky13/AgentQueue/<version>` as a pull request, or run `wingetcreate submit`.
3. Install it in Windows Sandbox (`winget install --manifest <dir>` after `winget settings --enable LocalManifestFiles`)
   and confirm the install, the Start menu entry and `agent-heavy` on PATH. This check is manual and not done yet.

The in-app updater stays the update path; winget is a second way to install.

## The update feed

The in-app updater ([ADR 0015](adr/0015-windows-install-and-updates.md#updates-as-built-wp13), [updates](updates.md#windows)) is built and tested, and **switched off**. Off means: a build without an update key built in says so on its About and updates page and never contacts a feed, the release carries no Windows installer, the macOS feed and homepage are delivered as before, and nothing Windows is fetched, signed or published. **One explicit repository variable switches it on: `WINDOWS_UPDATE_FEED` set to `true`. The secret or the committed public key alone switch nothing on.** None of the steps below is done, and none is done by an agent. Do them in this order:

1. **Make the update signing key.** An Ed25519 key pair, separate from Sparkle's (one leaked key must not reach the other platform). Sparkle's `generate_keys` makes the same kind of key; any tool that writes the seed and the public key as one base64 line each works. Keep the private line out of every chat and file.
2. **Commit the public key** as `packaging/windows/update-public-key.txt` (one base64 line of 32 bytes). It is read by the `windows` job only when the variable in step 6 is on, and built into the app (`-p:UpdatePublicKey`), which is what lets a published build check. Delivery verifies the feed with the same key the job built the app with (the job hands it on), never with whatever a later commit holds.
3. **Store the private key** as the secret `WINDOWS_UPDATE_ED_PRIVATE_KEY` of the `github-pages` environment. Only the `windows-delivery` job reads it, in one step, through its environment and never in a script; the workflow test counts every mention.
4. **Make the code signing certificate real** (the owner steps above) and set the repository variable `WINDOWS_SIGNING_SIGNER` to the certificate's **full subject** (the distinguished name as `certutil -dump` or the file's Digital Signatures tab shows it, for example `CN=..., O=..., L=..., S=..., C=...`). The app then requires the installer's Authenticode signature to be valid and to carry exactly that subject, so another organisation's certificate with the same display name is refused. With the feed on, a job without `WINDOWS_SIGNING_THUMBPRINT`, or with a certificate but no signer, fails, and so does an installer that came out unsigned: **an unsigned installer is never published to the feed.** Whether an unsigned one may ever be is the owner's decision; it is made in one place, `installerNameFor` in `internal/pages/windows_feed.go` (widen its pattern to `-x64(-unsigned)?`), together with `distribution-publish.sh`'s name check and the windows job's refusal, and the app is then built without a signer.
5. **Create the environment `github-pages` secrets** as it already holds `SPARKLE_ED_PRIVATE_KEY`, and check that the `windows-signing` environment is as described above.
6. **Set the repository variable `WINDOWS_UPDATE_FEED` to `true`.** That is the switch. From the next main build: the `windows` job builds a signed installer with the key and the signer built in and records its SHA-256; `publish` puts that installer into the draft release beside the six macOS assets (`distribution-publish.sh` accepts exactly one file, named for the version, and only with that hash) before the release is published; `delivery` (the macOS feed and the homepage) carries the live Windows feed over unchanged, because GitHub Pages replaces the whole site; and `windows-delivery`, after it and on its own, downloads the release's installer, requires its SHA-256 to be the windows job's, signs the feed and the installer with the Windows key, verifies both with the app's key before the site is assembled and reads both back from the deployed site. A Windows build that is missing or failed leaves the macOS release, feed and homepage exactly as they would be, and the live Windows feed stays as it was.
7. **Check the run.** The job summary says "Windows feed: published for Agent-Queue-Setup-<version>-x64.exe with its detached signature", and `https://dunky13.github.io/agent-job-queue/appcast-windows.xml` and `.signature` are served. Setting the variable back to anything else switches it off again: the next Mac deployment no longer carries the Windows files.
