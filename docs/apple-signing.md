# Apple signing and notarization

Research checked against Apple and GitHub primary documentation on 2026-10-26.
This guide describes the release implementation and its acceptance criteria.
It does not certify an artifact while Apple is still processing it.

## Signing policy

Use Developer ID Application for the app bundle, its two bundled Go executables
(`agent-heavy` and `agent-remote` in `Contents/MacOS`), and the DMG. Sign universal executables after combining their architecture slices. Each
executable receives Hardened Runtime, a secure timestamp, and a stable code
identifier. Verify both architecture slices against Apple's certificate chain
and the configured team. Sign components explicitly from the inside out (Sparkle's `Autoupdate`, `Updater.app` and framework first, then the helpers, then the app); use
`--deep` for verification only. These choices follow Apple's
[distribution signing instructions](https://developer.apple.com/documentation/xcode/creating-distribution-signed-code-for-the-mac/).

Start without exception entitlements. In particular, do not add JIT, unsigned
executable memory, disabled library validation, or debugging access merely
because an example for another runtime uses them. Test the actual Swift app,
Go queue daemon and HTTPS gateway with their hardened signatures. Apple advises
using only exceptions required by the app's behavior in its
[Hardened Runtime documentation](https://developer.apple.com/documentation/security/hardened-runtime).

Developer ID notarization is separate from App Store distribution. The current
product needs no App Store upload, sandbox conversion, or Developer ID Installer
certificate for its ZIP and DMG formats. The Apple
[notarization prerequisites](https://developer.apple.com/documentation/security/notarizing-macos-software-before-distribution)
require Developer ID signing, runtime protection and secure timestamps.

## Packaging order

The release is one self-contained `Agent Queue.app`. No installer or payload is
assembled around it, so the app itself is the notarized unit and the DMG is an
additional container that receives its own ticket. Notarization has two stages,
`app` then `dmg`:

1. Sign Sparkle's code and the two Go helpers in the app's `Contents/MacOS`, then sign the app. The agent definitions remain in the app's `Contents/Library/LaunchAgents` and use `BundleProgram` so upgrades can unregister registrations from earlier versions; the app itself no longer registers them. Submit the app as a ZIP (`ditto -c -k --sequesterRsrc --keepParent`).
2. Submit it with `xcrun notarytool submit` (from the build Xcode on CI; see [Builds, reruns and provenance](#builds-reruns-and-provenance)), then `notarytool wait` on the returned ID, require `Accepted`, print the log, then staple and validate the app.
3. Recreate the distribution ZIP from the stapled app. It contains only `Agent Queue.app` at its top level.
4. Package the stapled app, an `Applications` symlink and the committed Finder layout (`packaging/dmg/DS_Store`, from `packaging/dmg/generate-layout.py`) in the DMG, sign the DMG, notarize it the same way, and staple it. The layout opens a plain window with the app on the left and the link on the right. `scripts/test-dmg.sh --finder-layout` requires that exact layout for freshly built images; release verification omits the flag, so images built before the layout existed or changed stay verifiable.
5. Generate final checksums, `apple-notarization.json` and the release manifest after all byte changes.

Final release assets are `Agent-Queue-VERSION-universal.zip` and
`Agent-Queue-VERSION-universal.dmg`, each with a `.sha256` file, plus
`agent-job-queue.json` and `apple-notarization.json`.
The hosted app submission is named `Agent-Queue-VERSION-build-N-SHA-universal.zip`,
where `N` is the original CI build number and `SHA` is its seven-character
source prefix; local packaging keeps version-only names. The DMG is submitted
under its release name.

The submission ID is printed and written to the diagnostics directory as soon
as Apple returns it, before the wait starts. A timeout leaves the submission at
Apple; inspect it with `notarytool info` or `log`, and resume the app stage with
its ID rather than submitting again (see [CI notarization](#ci-notarization)).
Read successful logs for warnings too.
ZIPs and standalone executables cannot themselves carry stapled tickets. Bare
Go helpers can require access to Apple's service on first launch, so offline
first launch of the complete installed product remains a separate test.
These requirements come from Apple's
[custom notarization workflow](https://developer.apple.com/documentation/security/customizing-the-notarization-workflow).

The app carries support metadata and documents without duplicate helper binaries; its only executables are the helpers in `Contents/MacOS`. Opening the app from `/Applications` or `~/Applications` runs setup (`agent-heavy install --app-bundle`) from inside the bundle. Setup writes the CLI wrappers to `~/.local/bin`, migrates state, unregisters queue, resource and phone-access registrations left by older versions, and never modifies the installed bundle or copies executables out of it. The app then runs the helpers in `Contents/MacOS` as its own child processes and registers only its login item. Helpers are signed before sealing the app. The ZIP and the DMG deliver the same stapled app, preserving signatures, tickets and quarantine. Nothing runs at install time and the first launch completes setup.

The app is stapled only after its notarization is accepted, and no signed
resource file changes afterward. Verification copies the app with
`ditto --rsrc --extattr --qtn --acl` and checks the copy's signature, ticket and
quarantine. Apple's [packaging guide](https://developer.apple.com/documentation/xcode/packaging-mac-software-for-distribution)
describes container signing, stapling and distribution testing.

## Credentials and CI

The `apple-signing` GitHub environment is restricted to branch `main`. Store
the following secrets there, with no repository-scoped Apple secret copies:

- `APPLE_DEVELOPER_ID_P12_BASE64`: the password-protected identity, base64 encoded.
- `APPLE_DEVELOPER_ID_P12_PASSWORD`: its export password.
- `APPLE_NOTARY_KEY_P8`: the App Store Connect team API private key.

Its non-secret variables are `APPLE_SIGNING_IDENTITY`, `APPLE_TEAM_ID`,
`APPLE_NOTARY_KEY_ID` (exactly ten characters, as App Store Connect issues
them; packaging rejects any other length before signing), and
`APPLE_NOTARY_ISSUER_ID`. Optional
`APPLE_NOTARY_TIMEOUT` defaults to `20m` per submission. The signing job has a
60-minute outer budget for two submissions and packaging. This is a bounded
wait, not a claim about Apple's turnaround time.

PRs build and test ad hoc development artifacts without Apple credentials.
After required main validation passes, a separate distribution workflow imports the
identity into a disposable private Keychain and signs the already-built
app. It does not recompile code with the signing key loaded. The wrapper
removes temporary credentials on success, failure and cancellation. Publication
consumes only the finalized notarized artifact. Missing credentials, rejection,
stapling or policy failures stop publication with no ad hoc fallback. Distribution
uses trusted main automation and the original build's verified artifacts. Its
workflow run number and automation commit never replace the source build identity.

Before invoking a signing child, the wrapper checks both the matching and valid
code-signing identity inventories in its owned Keychain. It requires exactly
one configured full certificate name or fingerprint, a Developer ID Application
name and the expected team. It passes the resolved SHA-1 to the child. Missing,
invalid, ambiguous or inconsistent identities fail before signing. Public
diagnostics contain fixed classifications, matching/valid counts and, on
success, the selected fingerprint and team. Raw inventories and tool errors
are withheld; a child failure refreshes this diagnostic without replacing the
child's exit status. This check establishes identity selection, while the
subsequent signature and Apple-chain verification remain required.

Signing and verification operations emit fixed begin/success/failure markers
with the original tool exit status, so a failure can be attributed to
one operation without tracing command arguments. The markers do not include
paths, credential selectors or command arguments. Inventory `ready` means
one valid matching identity was enumerated; it does not establish successful
private-key use by `codesign`.

The macOS test suite includes a native probe that creates a new synthetic
identity in a disposable private Keychain, signs a copied system executable
with its explicit fingerprint, and verifies the certificate embedded in that
signature. A unique identity prevents an existing operator identity from
satisfying lookup. It uses no production credentials, notarization uploads,
trust overrides and checks cleanup and unchanged final Keychain settings.
The hosted-runner wrapper temporarily appends its
owned Keychain to the existing search list, then restores the original list;
local runs keep the unlisted probe and never change search settings. Registration
requires `GITHUB_ACTIONS=true` and `RUNNER_ENVIRONMENT=github-hosted`, rejecting
self-hosted runners. The operator authorized this CI-only registration scope;
the operator's local search list and trust settings remain untouched.
Only the newly owned Keychain's existing parent is resolved to its physical
path before registration. Captured original entries and order remain exact;
readback and concurrent-change checks are not relaxed. A symlinked final file
is rejected. The fixed `owned-path-normalized` classification reports this
case without exposing paths.
The probe is separate from Developer ID acceptance
and never executes its signed target.

Before publication, separate fresh Apple Silicon and Intel jobs verify final
checksums, signatures, tickets and app-copy policy (a quarantine-preserving copy of the extracted app), exercise the hardened queue
and HTTPS gateway.
The runtime test then runs setup from inside the extracted, signed app. It owns
private daemon processes and user directories,
substitutes native lifecycle and launchctl readback, and bounds descendants
before cleanup. These checks do not qualify real Service Management registration,
approval, subsequent login or reboot; those need an isolated login-session test.
No Apple credential is passed to these acceptance jobs. Checkout precedes all
artifact downloads so its workspace cleanup cannot erase the release inputs.

GitHub recommends secret storage and disposable runner Keychains in its
[Apple certificate guide](https://docs.github.com/en/actions/how-tos/deploy/deploy-to-third-party-platforms/sign-xcode-applications).
Environment branch rules protect secret access independently of workflow
conditions, as described in
[managing environments](https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/manage-environments).
The existing main protection and signed-commit policy continue to apply.

Apple submission responses and logs are uploaded as a 90-day workflow artifact
(`Apple-notarization-logs-...`) even when the job fails. Private keys and
exported identities are excluded. Local credentials stay outside the checkout.

## CI notarization

The protected `notarize` job runs one command:

```sh
scripts/with-apple-signing.sh scripts/macos-signing.sh package 'prepared-app/Agent Queue.app' dist "$BUILD_VERSION"
```

The wrapper imports the identity into a disposable Keychain, writes the App
Store Connect key to a private file, and exports `NOTARY_KEY_FILE`,
`NOTARY_KEY_ID` and `NOTARY_ISSUER_ID`. `macos-signing.sh` then, for the app and
then the DMG:

1. Signs inside out and verifies the signature against the team requirement.
2. Runs `xcrun notarytool submit ARCHIVE --key KEY --key-id ID --issuer ISSUER --output-format json`
   and prints the returned submission ID at once. Only a submit that returned no ID
   is tried a second time.
3. Runs `xcrun notarytool wait SUBMISSION_ID --timeout NOTARY_TIMEOUT`. A wait that
   exits without any status (a crash or lost connection) is retried up to twice; a
   timeout or a final status is not. All attempts share one `NOTARY_TIMEOUT`
   budget from the first wait, and none starts after it runs out.
4. Runs `xcrun notarytool log SUBMISSION_ID` and prints the log, whether or not Apple accepted it.
5. Fails the job unless the submission status is `Accepted`, the log is
   retrievable, and the log's `jobId` and `sha256` match the submission ID and
   the submitted archive.
6. Runs `xcrun stapler staple`, then `xcrun stapler validate`, then `syspolicy_check distribution` and `spctl --assess` (app) or `spctl --assess --type open` and `hdiutil verify` (DMG).

Any non-`Accepted` status (`Invalid`, `Rejected`, or `In Progress` after the
timeout) fails the job and publishes nothing. There is no automatic resume.

On a slow Apple day the app stage can be resumed by hand. Take the app
submission ID from the failed job's log (or `app.submission-id` in the
`Apple-notarization-logs-...` artifact), then dispatch a new distribution run
that waits on it instead of submitting again:

```sh
gh workflow run distribution.yml --repo Dunky13/agent-job-queue \
  --ref main -f build_run_id=BUILD_RUN_ID -f app_submission_id=APP_SUBMISSION_ID
```

The rerun signs the same app again, which keeps its code directory hashes, so
the earlier ticket still staples; stapling fails loudly if it does not. The
log's archive hash is then the earlier upload's, so only the ID and `Accepted`
status are checked for that stage. The DMG has no such input: a rebuilt DMG has
different bytes, so an earlier DMG ticket can never staple to it, and a DMG
timeout means a fresh DMG submission. Do not resubmit the same build repeatedly
to try to speed Apple up.

`apple-notarization.json` is the permanent public record. It lists, for each
stage, the Apple submission ID, the `Accepted` status, the submitted archive's
SHA-256 (from Apple's log) and the final stapled asset's SHA-256, plus the team
and version. `distribution-publish.sh` refuses a candidate whose record does not
match this shape or the final assets.

Ticket stapling and validation retry only a positively identified CloudKit connection loss:
stapler exit 68 together with `NSURLErrorDomain -1005` and the exact Apple ticket lookup
endpoint in that error's own fields. Each operation permits six attempts, with
5-, 10-, 20-, 40- and 80-second delays (155 seconds of backoff in total). Invalid,
revoked, missing, or otherwise failed ticket checks remain fatal, as does an
exhausted retry. Stapling retries attach the ticket to the same working copy;
they never sign or submit code. A successful staple still requires a separate
successful validation.

## Builds, reruns and provenance

Build CI and distribution run independently. `ci.yml` validates and retains the
universal app (artifact `Agent-Queue-App-N`). `distribution.yml` automatically follows a successful
same-repository main-push CI run. It can also be dispatched manually from `main`
with the original `build_run_id`, so a merged automation repair can process the
retained app without recompiling it.

The build run ID, artifact-producing attempt, build number, source commit,
artifact ID, artifact digest and embedded version identify the original build.
The workflow checks API provenance, the successful artifact-producing build
job and the effective successful required validation gate for the same run and
source commit, the outer GitHub artifact digest, ZIP/DMG checksums and the
embedded build identities before credentials are used. The app may come
from an earlier attempt when a failed-job retry passed the remaining checks. It reads the version from the original
artifact, even when current main has a different `VERSION`. The job then
extracts the app into `prepared-app/` and checks it with `queue-tool verify-app --app`.

Manual recovery also supports a completed legacy CI run whose app and
required validation passed before its old distribution jobs failed. It does not
make a failed application build eligible. Automatic distribution requires the
whole triggering CI run to have succeeded.

The automation commit is pinned separately across distribution jobs. Release
tags, manifests and target commits keep the original build identity. Changing
application source requires a new CI build; changing distribution automation can
reuse the existing artifact.

To retry with unchanged automation, rerun failed jobs on the **distribution run**:

```sh
gh run rerun DISTRIBUTION_RUN_ID --failed --repo Dunky13/agent-job-queue
```

If the workflow or scripts needed a repair, merge that repair first, then
substitute the original numeric CI run ID for `BUILD_RUN_ID`:

```sh
gh workflow run distribution.yml --repo Dunky13/agent-job-queue \
  --ref main -f build_run_id=BUILD_RUN_ID
```

The expected result is a new **Distribute build BUILD_RUN_ID** run using main's
corrected automation and the original source artifact. Inspect it with:

```sh
gh run list --repo Dunky13/agent-job-queue --workflow distribution.yml --limit 5
```

Distribution executions share the original CI run's concurrency lock without
cancelling an active signing job. Fresh Apple Silicon and Intel acceptance jobs
still precede publication and Pages delivery. Final artifacts use
execution-specific names; downstream jobs consume the successful signing job's
exact artifact.

GitHub failed-job retries retain the original automation revision, ref and
actor privileges, and are available for 30 days with at most 50 attempts.
Dispatching a new distribution run is the path for using a repaired workflow.
See GitHub's [rerun rules](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/re-run-workflows-and-jobs),
[workflow-run trigger](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#workflow_run)
and [artifact API](https://docs.github.com/en/rest/actions/artifacts).

Build and signing jobs explicitly select Xcode 26.6 (17F113) on `macos-26`
(the required native tests also run on `macos-15-intel` with Xcode 26.3, and informationally on
`macos-26-intel`; the notarized app is verified on `macos-15` and `macos-15-intel`), and verify that selection with `scripts/apple-toolchain.sh`
before credentials. Hosted qualification is required for this pin; a local run on
another Xcode is not its proof.

The AppKit UI fixtures need a working IconServices agent, which every `NSAlert` queries while
loading. On `macos-26-intel` that agent never answered the first icon lookup of a process
(no answer within 300 s, run 49112681742; the image is stale), so the graphical fixtures
run in one job, `native-ui`, on `macos-26` (Xcode 26.6) and `macos-15-intel` (Xcode 26.3,
17C529, the newest Xcode on that image). `native-tests` keeps only the non-graphical
regression tests on `macos-26` and `macos-15-intel` (Xcode 26.3), both required. The same tests also run on
`macos-26-intel` in a separate informational workflow (`native-tests-intel.yml`) that `ci-required` does not need and
that cannot fail the CI run, because that image freezes
(docs/handoffs/ci-runner-health.md). `native-ui` verifies its Xcode, waits
for IconServices (the fixtures also wait up to 90 s, or `AGENT_QUEUE_ICON_SERVICES_SECONDS`,
and print the latency) and runs the Resume and bootstrap fixtures. The sample-based
watchdog in the bootstrap fixture still reports real main-thread stalls with their stack.

`notarytool` comes from that same Xcode. Xcode 16.4's `notarytool 1.0.0 (38)`
exited 133 with `Trace/BPT trap: 5`, with empty stderr, before it returned a
submission ID on the hosted `macos-15` image (for example job 150954857044 and
build 54). The sibling repository `notary-watch`, with the same API key, issuer
and runner, reproduced the trap under Xcode 16.4
([run 40354745932](https://github.com/Dunky13/notary-watch/actions/runs/40354745932))
and got `Accepted` from `notarytool 1.1.0 (39)` in Xcode 26.3
([run 40407328943](https://github.com/Dunky13/notary-watch/actions/runs/40407328943)).
Locally, notarytool 1.1.4 never trapped. The crash was a bug in that notarytool
build, not in our key or environment. `apple-toolchain.sh` fails before
credentials if `notarytool --version` is below `MINIMUM_NOTARYTOOL_VERSION`
(1.1.0), and prints the version it found. A `notarytool history` call then proves
authentication before anything is signed, without creating a submission. When the
job fails, any `~/Library/Logs/DiagnosticReports/*notarytool*` crash report is
uploaded for 7 days as `notarytool-crash-reports-...`. Files that contain key
material are dropped first.

The channel remains numbered main-build prereleases, with `VERSION` as the
product version and `build-N-SHA` as the immutable release identity. No stable
version or updater trust authority changes. `ci-required` remains the aggregate
CI gate. The protected environment stays main-only without recurring reviewers.

Publication creates a private draft, binds its entire candidate inventory in the
draft notes, and uploads without overwriting assets. It verifies exact remote
inventory, source/tag identity and downloaded bytes before exposure. GitHub
release immutability is enabled as repository policy. Published release metadata
must confirm immutability, alongside the exact inventory and byte readback. The
workflow uses its existing contents-write Actions token; no additional App or
administration credential is required. The same complete assets are checked again
after publication. An existing identical public release is verified read-only;
a conflicting draft, tag or asset fails closed. Unfinished provider uploads are
retained for explicit reconciliation. Pages delivery remains a separate
exact-build gate that deploys through GitHub Pages and commits nothing to `main`.

A build that is no longer the head of `main` when it reaches publication is
skipped, not published. GitHub refuses `GITHUB_TOKEN` tag creation on a commit
whose `.github/workflows` matches no branch head (HTTP 403 "Resource not
accessible by integration"), and the token cannot be granted the `workflows`
permission that would allow it. Before any write, when the build's tag does not
exist yet, `distribution-publish.sh` checks that the commit is still the head of
`main`. If it is not, the script prints a notice, writes `published=false` to
the job output and exits successfully. The `delivery` job runs only when
`needs.publish.outputs.published == 'true'`, so no feed is built for an
unpublished build. The newer main build publishes once its CI passes. A failed
head lookup fails the job before any write.

## Local use

Ad hoc development remains the default:

```sh
agent-heavy run --label "Agent Queue app" -- scripts/build-app.sh
```

For Developer ID packaging, provide your installed identity, expected team,
and an existing `notarytool` Keychain profile:

```sh
SIGNING_MODE=developer-id \
APPLE_SIGNING_IDENTITY='Developer ID Application: YOUR NAME (YOURTEAMID)' \
APPLE_TEAM_ID=YOURTEAMID \
NOTARY_KEYCHAIN_PROFILE=YOUR_PROFILE \
agent-heavy run --label "Agent Queue notarized app" -- scripts/build-app.sh
```

The team placeholder must be replaced by the actual ten-character team ID.
Alternatively use `NOTARY_KEY_FILE`, `NOTARY_KEY_ID`, and, for a team API key,
`NOTARY_ISSUER_ID`. Profile and direct-key authentication cannot be mixed.
`NOTARY_KEYCHAIN` selects a non-default profile Keychain, while
`APPLE_SIGNING_KEYCHAIN` selects a signing Keychain. Paths are operator inputs,
never committed private material. `NOTARY_LOG_DIR` must be outside `DIST_DIR`.
Configuration is checked before compiling.

To sign an already validated extracted app without rebuilding it:

```sh
scripts/macos-signing.sh package 'prepared-app/Agent Queue.app' dist "$(cat VERSION)"
```

Supply the same Developer ID environment for that command. Inspect a retained
submission with `xcrun notarytool info SUBMISSION_ID --keychain-profile YOUR_PROFILE`.
Do not submit the same pending build repeatedly to try to accelerate processing.

## Distribution and acceptance

The notarized app runs setup itself on first launch and executes its signed Go
helpers from inside the bundle. The DMG and ZIP deliver only the app, with no
installer script or setup hook; the user opens it to finish setup, and quarantine
is preserved. After publication, the distribution workflow deploys the verified,
signed Sparkle feed and the homepage to GitHub Pages, as documented in
[Verified delivery through GitHub Pages](pages-delivery.md).

Acceptance requires valid signatures on the app, both bundled helpers and the DMG, Apple
acceptance and logs for both stages, valid stapled tickets on the app and DMG,
final ZIP extraction and mounted-DMG checks (exactly `Agent Queue.app` and an
`Applications` link), successful `syspolicy_check distribution` for the app,
and actual packaged queue and HTTPS execution. Automated tests also exercise
rejection, malformed responses, missing or conflicting configuration, wrong
teams, cleanup and quarantine preservation.

Use `codesign --verify --check-notarization` with an explicit `notarized`
requirement for the standalone Go executables. An app-oriented `spctl` check
does not establish the correct behavior for every non-app code type. The
quarantined installer test copies the extracted release app and verifies the
app's and both helpers' notarization. It registers no
Service Management jobs; signing and packaged job execution
cannot certify live Service Management or endpoint-security acceptance. Apple documents these distinct checks in
[Testing a Notarised Product](https://developer.apple.com/forums/thread/130560).

Signing, notarization and Gatekeeper acceptance are distinct results. A normal
first-open confirmation can still appear for a correctly notarized download.
Apple's [trusted execution troubleshooting](https://developer.apple.com/forums/thread/706442)
recommends testing a quarantined download on a fresh Mac or restored VM,
including offline behavior where supported. Local development-Mac checks do
not establish clean-Mac or Intel runtime acceptance. Hosted Intel tests and
clean-machine installation evidence must be reported separately.

The committed guide describes the source contract. Qualification handoffs record
actual source, workflow, submission and public asset witnesses separately.
