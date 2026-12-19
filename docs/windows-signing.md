# Windows signing and winget

How the Windows installer is signed, what the owner has to put in place first, and how the winget manifest gets
submitted. Nothing here is in place yet: the certificate does not exist, and until it does the distribution workflow
builds an unsigned installer and says so in its log.

## What the workflow does

The `Build and sign the Windows installer` job in `.github/workflows/distribution.yml` builds the app and both helpers
from the commit CI verified, signs them, compiles the installer, signs it and keeps it as the workflow artifact
`Agent-Queue-Windows-<version>`. It never publishes anything: attaching the installer to a release and the update feed
are the update work package (WP13).

Signing is `scripts/sign-windows.ps1`. It is gated on one secret, `WINDOWS_SIGNING_THUMBPRINT`:

- **Secret absent or empty.** The script writes the notice `Authenticode signing skipped` (a GitHub annotation, visible
  on the run page), lists the files it left unsigned and exits 0. The job succeeds with unsigned files.
- **Secret present.** It runs `signtool sign /fd SHA256 /td SHA256 /tr <timestamp> /sha1 <thumbprint>` on each file and
  then `signtool verify /pa`. Any failure fails the job. A malformed thumbprint fails it too.

The files signed are `AgentQueue.exe`, `AgentQueue.Core.dll`, `agent-heavy.exe`, `agent-remote.exe` and the installer.
Inno Setup also embeds an uninstaller in the installer; it is not signed separately (`SignedUninstaller` needs the signing
tool inside the Inno compile, which the cloud signing services do not allow). Windows SmartScreen judges the installer
and the app.

## Owner steps

These need the owner, an account and money, so none of them is done and none is done by an agent.

1. **Buy an OV code signing certificate** whose key lives in the certificate authority's cloud signing service
   (ADR 0015, "Code signing"; since June 2023 OV keys must sit on a hardware security module). Azure Artifact Signing
   is not available to this project; SignPath Foundation is the alternative for open-source projects, and moves signing
   into SignPath's own pipeline instead of this workflow.
2. **Read the authority's instructions for GitHub Actions.** Every authority ships a signing client for Windows that
   registers the cloud certificate in the machine's certificate store, so that `signtool ... /sha1 <thumbprint>` works.
   It needs credentials (an API key, a client certificate, a one-time-password seed), which belong in the repository's
   secrets.
3. **Create the environment.** In the repository settings, create the environment `windows-signing` and restrict its
   deployment branches to `main`. The distribution job names it, so branches cannot reach what it holds.
4. **Add the secrets to that environment.** `WINDOWS_SIGNING_THUMBPRINT`: the certificate's SHA-1 thumbprint, forty
   hexadecimal digits. Add the authority's own credentials beside it, under the names its client documents.
5. **Add the client setup step.** Put the authority's setup step (install the client, authenticate it with those
   secrets) in the two signing steps of the `windows` job in `.github/workflows/distribution.yml`, before the
   `sign-windows.ps1` line. It is not written yet because it depends on the authority; the script and the secret gate
   do not change.
6. **Optional variable.** `WINDOWS_SIGNING_TIMESTAMP_URL` in the repository variables: the authority's RFC 3161
   timestamp service. The default is `http://timestamp.digicert.com`.
7. **Run the distribution workflow for a main build** and check the run: the notice is gone, the job log shows
   `Signed and verified 5 file(s).`, and on a Windows machine `signtool verify /pa Agent-Queue-Setup-<version>-x64.exe`
   passes. The spec's WP12 row needs that check, which is why it stays open until the certificate exists.

Expect SmartScreen warnings on the first signed releases: both OV and EV build reputation through clean downloads
under one publisher identity.

## winget

`packaging/winget` holds the manifest template (a version, an installer and a default locale file, schema 1.10.0,
installer type `inno`, scope `user`). `scripts/winget-manifest.ps1` fills in a release's version, installer URL and
SHA-256 and validates the result with `winget validate`. CI validates the template and a filled-in copy on every change
(`scripts/test-winget-manifest.ps1`), and checks that a broken manifest is refused.

Nothing submits a manifest. When there is a signed release:

1. Run `scripts/winget-manifest.ps1 -Version <v> -Url <release URL of Agent-Queue-Setup-<v>-x64.exe> -Sha256 <its SHA-256> -Output <dir>`.
2. Submit the three files to [microsoft/winget-pkgs](https://github.com/microsoft/winget-pkgs) under
   `manifests/d/Dunky13/AgentQueue/<version>` as a pull request, or run `wingetcreate submit`.
3. Install it in Windows Sandbox (`winget install --manifest <dir>` after `winget settings --enable LocalManifestFiles`)
   and confirm the install, the Start menu entry and `agent-heavy` on PATH. This check is manual and not done yet.

The in-app updater stays the update path; winget is a second way to install.
