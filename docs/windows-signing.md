# Windows signing and winget

How the Windows installer is signed, what the owner has to put in place first, and how the winget manifest gets
submitted. Nothing here is in place yet: the certificate does not exist, and until it does the distribution workflow
builds an unsigned installer and says so in its log.

## What the workflow does

The `Build and sign the Windows installer` job in `.github/workflows/distribution.yml` builds the app and both helpers
from the commit CI verified, signs them, compiles the installer (ISCC signs the installer and the uninstaller it embeds),
installs and uninstalls the finished installer as a smoke test and keeps it as the workflow artifact
`Agent-Queue-Windows-<version>`. It never publishes anything: attaching the installer to a release and the update feed
are the update work package (WP13).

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
3. **Create the environment.** In the repository settings, create the environment `windows-signing`, restrict its
   deployment branches to `main` and add required reviewers, so each signing run waits for an owner's approval. The
   distribution job names it, so branches cannot reach what it holds.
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

The in-app updater ([ADR 0015](adr/0015-windows-install-and-updates.md#updates-as-built-wp13), [updates](updates.md#windows)) is built and tested, and **switched off**: a build without an update key built in says so on its About and updates page and never contacts a feed, and the distribution workflow writes, signs and publishes nothing Windows until the steps below are done. None of them is done, and none is done by an agent.

1. **Make the update signing key.** An Ed25519 key pair, separate from Sparkle's (one leaked key must not reach the other platform). Sparkle's `generate_keys` makes the same kind of key; any tool that writes the seed and the public key as one base64 line each works. Keep the private line out of every chat and file.
2. **Commit the public key** as `packaging/windows/update-public-key.txt` (one base64 line of 32 bytes). `scripts/build-windows-payload.ps1 -Published` builds it into the app (`-p:UpdatePublicKey`), which is what lets a published build check.
3. **Store the private key** as the secret `WINDOWS_UPDATE_ED_PRIVATE_KEY` of the `github-pages` environment (the `delivery` job reads it; it reaches the one step that signs).
4. **Attach the signed installer to the release.** `publish` uploads only the macOS assets today; the installer named `Agent-Queue-Setup-<version>-x64.exe` (or `...-unsigned.exe`) must be one asset of the public release `build-<n>-<sha>` before the feed names it.
5. **Optional: name the signer.** A build made with `-p:UpdateSigner="<certificate simple name>"` also requires the installer's Authenticode signature to be valid and to carry that name (needs the certificate above).
6. **Run the distribution workflow.** With the secret and the committed key present, `delivery` fetches the release's installer, `queue-pages prepare --windows-installer` signs the feed and the installer, verifies both with the public key before the site is assembled, and `verify-live` reads both back from the deployed site. Without either, the run says "Windows feed: not published" and changes nothing else.
