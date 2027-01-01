# Installed version and updates

Agent Queue updates itself with [Sparkle](https://sparkle-project.org). Sparkle downloads a new build, verifies it, installs it in place and relaunches the app. See [ADR 0001](adr/0001-sparkle-updates-in-place.md) for the decision and [the spec](specs/sparkle-updates.md) for the design.

## Operator flow

Open the queue's gear menu and choose **About and updates**. The window shows the running app's bundle version immediately and reads the installed controller version locally. Opening the window does not contact the network.

The first time Sparkle is due to check, it asks once whether Agent Queue may check for updates automatically. After you agree it checks on its own schedule. Sparkle opens its own window for an update found by a scheduled check only when Agent Queue was just launched or the Mac was idle, so the window cannot open unseen behind other apps. Instead **Install Update…** appears in the queue panel and the menu-bar menu, and a notification announces the version; macOS asks once for permission to show it. Clicking either opens Sparkle's install dialog. **Check for Updates…** in the window asks Sparkle to check now and shows Sparkle's own dialogs for the release notes, the download and the install. The button is disabled while Sparkle is busy or may not act.

When Sparkle is ready to relaunch for an update, the app does not wait for the queue. Running jobs survive the restart and the new daemon re-adopts them ([ADR 0005](adr/0005-update-readopts-running-jobs.md)). The sequence:

1. The app closes queue intake with the bundled `agent-heavy drain --for 4h`. New `agent-heavy run` calls wait instead of failing, and callers of running or queued jobs stay attached.
2. The app runs `agent-heavy update-restart prepare --json`. The daemon stops dispatching new jobs (an in-memory flag, not the paused status), waits up to 30 seconds until no job is starting, and writes the private marker `~/.local/state/agent-heavy/update-restart.json`. It holds the boot, the daemon's process identity and build number, and an expiry equal to the drain's. If a job is still starting after 30 seconds, dispatch resumes, the command fails, and the app retries once a minute while the menu shows "Update ready: waiting for starting jobs before it restarts".
3. The app releases Sparkle's relaunch. Sparkle quits the app, the app stops its daemon and scheduler, the running jobs' workers (separate process groups that write to their log files and the queue store) keep running, and Sparkle replaces the bundle and relaunches. Setup completes without a running daemon.
4. The new daemon resumes instead of pausing only when the marker is a private regular file you own, from this boot, unexpired, from a daemon that is no longer alive, of a known version, and from an adoptable build: at least `minimumAdoptableBuild` (the first build that writes the marker) and no newer than the new daemon. Anything else, including a daemon build it cannot determine, brings the queue up paused as before.
5. The daemon's normal tick re-verifies each running worker with the process-group identity check. The job's exit status always comes from the queue store: the worker's published outcome, or 125 with "worker lost during update" in the job's output when the worker is gone without publishing one.
6. After its first successful tick the daemon deletes the marker and logs "Resumed after update: N running jobs re-adopted". A daemon that crashes before that tick finds the marker again when the app restarts it.
7. The relaunched app releases the drain it started (below). Queued jobs dispatch and new submissions are accepted. A run that spanned the restart is recorded as incomplete learning.

If the install does not happen, dispatch resumes: a cancelled or failed Sparkle session makes the app run `agent-heavy update-restart cancel`, which resumes dispatch and removes the marker before the app releases its drain. Each `prepare` call polls under its own session, and the daemon refuses a poll of a session that was cancelled, so a poll that arrives after the cancel cannot hold dispatch again. A daemon that is not asked to quit within 10 minutes of the prepare does the same by itself. An attached caller sees "queue daemon not responding (drain); still waiting for job N" during the restart and keeps tailing the job's log by offset, so it receives output written during the gap. The added latency is the relaunch plus setup, typically a few seconds. If the drain cannot be set, the app logs it and carries on, because the drain only protects callers.

An update that Sparkle installs when you quit the app has no prepare step and never restarts the app mid-session: the app declines Sparkle's immediate-install offer. Without a marker the next daemon comes up paused, and queued jobs run as described in [upgrade recovery](upgrade-recovery.md).

Because a previous build's worker and client meet the new daemon and store, three rules bind every later change, and review enforces them: queue store migrations stay additive at the same schema version, daemon socket operations stay backward compatible, and a change that cannot keep either raises `minimumAdoptableBuild` so that one update takes the paused restart. A running worker must not execute files from the replaced bundle; a test replaces the bundle directory under a running worker and the worker still finishes and publishes.

The app records the drain it started in a private marker file, `~/.local/state/agent-heavy/update-drain.json` (mode 0600 in a 0700 directory, created without following links and read back only if it is a regular file owned by you). The marker holds the drain's exact expiry and whether the queue was already paused. After the relaunch, once setup reports the queue up, the app reads the marker strictly (unknown or duplicate keys, other owners and loose permissions all make it void), consumes it, and runs `agent-heavy undrain` only if the live drain still has the recorded expiry. A drain you set, extended or replaced yourself has a different expiry and is never released, and a marker whose drain has lapsed is removed without running anything. If the queue was paused before the update, or its status could not be read as running, the app runs `agent-heavy undrain --keep-paused`, which ends only the drain and never resumes your pause. Otherwise `undrain` also resumes the queue, which ends the pause a restarted queue starts with.

The marker is consumed when the relaunched queue is up, whether or not the release succeeds. It is left in place on purpose when the queue never comes up within a minute of launch and when the app runs without helpers (fixture, setup-disabled and unmanaged launches): a later launch releases it if the drain is still live, and removes it otherwise. See [upgrade recovery](upgrade-recovery.md) for the drain itself.

The CLI reports only the installed version:

```sh
agent-heavy version
agent-heavy version --json
```

There is no `agent-heavy updates` command. A test build launched with `--fixture` is a test-hook build, so it never checks or installs.

### When updates are unavailable

The updater exists only in a published build. These builds never check or install:

- Untracked builds (local and pull-request builds, or a build whose release metadata cannot be verified).
- Test-hook builds, including any launched with `--fixture`.

The window says which applies and links to the releases page. A tracked build also refuses checks and installs while the incomplete-installation marker (`install-in-progress.json`) exists. Open Agent Queue from Applications to finish setup first.

Installations older than the first Sparkle build (build 340) cannot update in place. Their own download announces the new build but then fails with "Update archive contains unsafe paths or entries": it accepts no symbolic links, and the signed `Sparkle.framework` needs them. Install the DMG from the homepage or the release page once instead: quit Agent Queue, drag the app from the DMG into Applications, choose Replace and open it. Sparkle updates it from then on.

## Version identity

Each release ZIP, `Agent-Queue-<version>-universal.zip`, contains only `Agent Queue.app` at its top level. The release manifest `agent-job-queue.json` contains repository, semantic version, monotonically increasing CI build number, full source commit, immutable tag, asset name and SHA-256. The Sparkle feed `appcast.xml` carries the build number as `sparkle:version` and the semantic version as `sparkle:shortVersionString`, so consecutive source builds with the same semantic version are comparable.

Packaging embeds matching build-info.json records in the app's `Contents/Resources` and in its runtime payload (`Contents/Resources/payload/source`) before signing. Published main-branch CI receives its build number and commit from the CI environment. Local and pull-request packages remain untracked. For an intentionally tracked test package, supply BUILD_NUMBER and SOURCE_COMMIT together; this does not publish it, and it requires `packaging/sparkle/public-ed-key.txt`. A checkout name or current branch alone does not establish a published build.

Setup validates source and app metadata before replacing support files. Under the existing installation lock, it rejects older tracked builds and conflicting equal-build identities across completed, app and pending-installation identities. Identical tracked builds can be reinstalled. A durable incomplete-installation marker precedes the first support-file replacement and remains after failure or interruption. It is cleared only after service registration is verified (for the app, only its login item remains registered and older queue, resource and phone-access registrations are retired), remote adoption and the completed identity commit succeed. While the marker is present, version checks fail and Sparkle refuses checks and installs; open Agent Queue from Applications to finish setup. Before replacing a running daemon, setup waits for that daemon's jobs. Uncertain attempts or process ownership fail closed. Runtime refuses to certify an incomplete installation and otherwise compares the completed marker, bundled identity and bundle version.

Managed publication records exact candidate and backup custody in private installation state. A changed candidate, newer target, substituted backup or retained backup without an owned receipt blocks publication or recovery and preserves the evidence. Do not delete these records to force an update. Setup also refuses executable locations with group- or world-writable ancestors before service changes; the default target is the account's Applications folder.

## Trust

An update is trusted through these layers:

1. Sparkle's EdDSA signature on the archive, verified before extraction (`SUVerifyUpdateBeforeExtraction`).
2. Sparkle's EdDSA signature on the feed itself (`SURequireSignedFeed`).
3. Sparkle's check that the new app is code-signed by the same Developer ID team.
4. Apple notarization, with a stapled ticket on the app and the DMG.
5. Setup's build-identity, downgrade and incomplete-installation checks when the relaunched app runs setup. Setup rejects an older tracked build.

The app carries these `Info.plist` keys:

| Key | Value |
| --- | --- |
| `SUFeedURL` | `https://dunky13.github.io/agent-job-queue/appcast.xml` |
| `SUPublicEDKey` | The public key in `packaging/sparkle/public-ed-key.txt`. Required for a tracked build, optional for an untracked one. |
| `SURequireSignedFeed` | true |
| `SUVerifyUpdateBeforeExtraction` | true |
| `SUEnableAutomaticChecks` | Unset, so Sparkle asks for consent once. |

The EdDSA private key is a CI secret. Losing it strands every installation on its current build until a manual download.

The app is not sandboxed, so the bundled `Sparkle.framework` omits its XPC services, headers and modules. It contains `Autoupdate` and `Updater.app`, signed inside out with the hardened runtime, and the app is notarized with them. `queue-tool verify-app` allows exactly that one nested app and framework layout, requires universal Mach-O files signed by the app's team, and rejects any other nested app or framework and any XPC service. Sparkle's license is shipped as `source/licenses/Sparkle-LICENSE`.

This work qualifies Sparkle's installer mechanism on an employer-managed Mac that previously quarantined Agent Queue, not Agent Queue's own binaries. The open acceptance gate is a Sparkle update of Agent Queue from build N to N+1 on that Mac. See [the investigation](handoffs/sentinelone-detection-investigation.md).

Agent Queue is no longer distributed through Homebrew. An app installed earlier through the Homebrew tap updates itself through Sparkle like any other installation. Never run `brew uninstall` on it, which deletes the app; `brew untap dunky13/agent-job-queue` is optional. See [Pages delivery](pages-delivery.md).

## Validation contract

Native tests cover the tracked, untracked and test-hook decision for creating the updater, the refusal while the incomplete-installation marker exists, the update gate (drain, prepare and a single install without waiting for the queue, a refused prepare retried, a failed session cancelling the marker and releasing the drain, an operator drain kept), the install-on-quit offer being declined without a drain, the failed-drain continuation, and the rule that `undrain` runs only for a marker whose recorded expiry still matches the live drain (operator drains, extended drains and prior pauses included). Go tests cover the update restart (a running job re-adopted with its output and exit status, a lost worker reporting 125, every unusable marker pausing the queue, prepare waiting for starting jobs, cancel and the timeout resuming dispatch, a worker surviving a replaced bundle directory, and setup completing around a live orphan worker), the installed-version command and `queue-tool verify-app` for the Sparkle layout, signatures, architectures, `Info.plist` keys and licenses. Signing tests pin the inside-out order, hardened runtime and the absence of `--deep`. Real Developer ID signing, notarization and an actual update from one build to the next cannot run in these tests; tests never write to the operator's Applications or live queue. Operating-system approval and endpoint-protection policy remain independent requirements.

Sparkle behavior is documented in [Sparkle's documentation](https://sparkle-project.org/documentation/). Bundle display reads Apple's [infoDictionary](https://developer.apple.com/documentation/foundation/bundle/infodictionary).

## Linux

Linux never downloads or installs: the package manager does ([ADR 0016](adr/0016-linux-packaging-and-updates.md)). The app only says that a newer build exists.

- **Who decides.** Go does ([ADR 0014](adr/0014-shell-policy-in-go.md)): `agent-heavy update-check [--json] [--installed]`. The GTK app asks, shows the answer and decides only when to ask. `--installed` prints this build's own version and number and touches no network (the page uses it as it opens, as the Mac reads its bundle). Without it the command reads the feed, and it fails closed: an error on standard error with exit 125 (a usage error is exit 2) and no state, for an unreachable or oversize feed, a feed without a signature, or one the key does not verify. A pull-request or local build (it has a number but `scripts/build-linux.sh` did not mark it published) is `untracked`, as on the Mac: it fetches nothing. The page shows such a build as "0.1.0 · build 6 (untracked)", as the Mac does; only a build `queue-build-info` numbered as a release (a push to `main`) is published.
- **Endpoint and authenticity.** The same feed the Mac's `SUFeedURL` names, `https://dunky13.github.io/agent-job-queue/appcast.xml`, believed only when the EdDSA signature Sparkle writes into it (`SURequireSignedFeed`) verifies with the Mac's `SUPublicEDKey` (`packaging/sparkle/public-ed-key.txt`, copied into `UpdatePublicKey`; `TestUpdatePublicKeyIsTheMacs` fails when they differ). The feed's one item must carry a build number and a release link that agree. The enclosure and its archive signature are not read: nothing is downloaded. `internal/pages` tests check that what the Pages job publishes is what the check accepts.
- **What is sent.** One HTTPS GET, no query, cookie, identifier or system profile (the Mac leaves `SUSendProfileInfo` unset too), and a `User-Agent` of `agent-heavy-update-check/<build>`. Sparkle sends its own app and version string. GitHub sees the address the request comes from, as it does for the Mac. A redirect is followed only within the same host, over HTTPS, at most three times; 20 seconds, 64 KiB. The request shows the sender's internet address and, in the User-Agent, the build number; nothing else is sent. A replayed older signed feed reads as current, as it does for Sparkle.
- **When.** The Mac asks once whether it may check automatically (`SUEnableAutomaticChecks` is unset), then checks every 24 hours, and **Check for Updates…** checks now. Linux has the same three things: **Check for updates automatically** is off until the person turns it on, a check runs at most once every 24 hours (the attempt time is kept in `$XDG_STATE_HOME/agent-queue/updates.json` (`~/.local/state` when the variable is not an absolute, clean path), mode 0600, with the choice and the newest build already notified, so a restart neither checks again nor notifies again), and the button always checks. A failed attempt counts as an attempt. Opening the page contacts no network.
- **Notification.** A scheduled check that finds a build newer than any notified sends one `GNotification` through `GApplication` ("Agent Queue 0.1.0 · build N is available", "Update it with your package manager."). The same build is never sent twice, a later build is, and a check that finds the build current takes it back. A button press shows the answer on the page and sends nothing, but a check that finds the build current withdraws the notification, whatever started it, and so does turning the switch off. In background mode the notification is the only surface.

## Windows

The Windows app updates itself in place through NetSparkle's core in strict mode and its own About and updates page ([ADR 0015](adr/0015-windows-install-and-updates.md#updates-as-built-wp13)); the Mac's Sparkle and Linux's notice are separate. Windows has its own feed, `appcast-windows.xml` with the detached signature `appcast-windows.xml.signature`, and its own Ed25519 key.

- **When it checks.** Only a published build with a signing key built in and a feed address that is HTTPS. A local, pull-request or test build, and a published build without its key, say why on the page and never contact the feed. Opening the page reads no network. **Check for Updates…** always works for a build that may update; **Check for updates automatically** is off until the person allows it, then a check runs at start and hourly once a day has passed.
- **What is sent.** One HTTPS GET of the feed and one of its signature, no query, cookie, identifier or profile, and a `User-Agent` of `AgentQueueUpdate/<build>`. GitHub sees the address the request comes from and the build number. The installer is fetched from the release only after **Install Update** is chosen.
- **What is checked.** The feed's signature against the key built into the app before anything in it is read; a feed of exactly one Windows item, for a build strictly newer than the running one (a replayed older signed feed reads as current, as on the other platforms); the installer's size and Ed25519 signature after the download and again right before it starts; and the installer's Authenticode signature when the build names a signer.
- **What happens to the queue.** Go's restart gate (`agent-heavy update-gate`) drains intake, prepares the daemon so running jobs are re-adopted (ADR 0005) and waits for starting jobs, saying so on the page and in the notification-area menu. Then the installer starts silently with `/WaitForPid` and the app quits; the installer renames the helpers, copies and starts the app again. Jobs, and the `agent-heavy run` of a terminal, keep running.
- **When it fails.** Nothing has been replaced: the page says which step failed and that this build keeps running. If the installer itself did not finish, the next start says so once.
- **Files.** Settings and the update marker are in `%LOCALAPPDATA%\AgentQueue\app\updates.json`; the downloaded installer is in the private folder `%LOCALAPPDATA%\AgentQueue\updates`.
- **Switched off until the owner acts.** The keys, the certificate and one repository variable, `WINDOWS_UPDATE_FEED`, are owner steps (a key or a secret alone change nothing) ([signing and winget](windows-signing.md#the-update-feed)).
