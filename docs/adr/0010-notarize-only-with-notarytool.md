---
status: accepted
---

# Notarize only with notarytool

Releases were notarized by two layers of our own code. The resume layer came first: stage records, immutable checkpoints after each step, public receipts, a resume script, and a `Distribution recovery` workflow that ran every 15 minutes. It existed because Apple can take hours to process a submission and because stapling hit CloudKit connection losses, so a job had to stop and continue later without resubmitting. The REST layer came later: our own client for Apple's Notary API (`internal/notaryapi`, about 1000 lines plus 2000 lines of tests, the AWS S3 SDK and `go-jose`). It existed because native `notarytool submit` crashed once on a hosted runner with `Trace/BPT trap: 5` before returning a submission ID ([notary API recovery](../handoffs/notary-api-recovery.md)). That crash was never reproduced or explained. Together the layers cost about 8700 lines across scripts, Go, workflows and tests.

The decision (owner): notarize only with Apple's `xcrun notarytool`. The `notarize` job runs `scripts/with-apple-signing.sh scripts/macos-signing.sh package`. For the app and then the DMG it signs, runs `notarytool submit` with the App Store Connect key (`--key`, `--key-id`, `--issuer`) and prints the returned ID at once, then runs `notarytool wait` on that ID. It prints `notarytool log`, fails on any status other than `Accepted`, checks the log's `jobId` and `sha256` against the submission and archive, then staples and validates. Signing, notarization and stapling stay mandatory; only the bespoke machinery goes.

The trade-off: we give up automatic, byte-exact continuation of a pending submission in exchange for deleting both layers. What covers the original reasons now:

- **The crash.** Submit and wait are separate calls, so the ID is printed and saved before any wait can crash. A submit that returns no ID is retried once, accepting a possible duplicate submission; a wait that dies without a status is retried up to twice. If `notarytool` crashes before returning an ID on every attempt, the job fails and there is no fallback client.
- **Slow processing.** A manual resume replaces the cron: dispatch `distribution.yml` with `app_submission_id`, and the job waits on that app submission instead of submitting again. Re-signing unchanged code keeps its code directory hashes, so the earlier ticket still staples. A DMG cannot be resumed, because a rebuilt image has new bytes; its timeout means a fresh DMG submission.
- **CloudKit flakes.** The stapling retry for the classified CloudKit connection loss stays in `macos-signing.sh`. If it is exhausted, the job fails and a rerun starts again (resuming the app stage by ID if needed) instead of continuing from a checkpoint.

## Consequences

- `internal/notaryapi`, `macos-resume.sh`, `macos-checkpoint.sh`, `macos-receipts.sh`, `distribution-recover.sh`, `distribution-checkpoints.sh`, the `notarization-stage` action, `distribution-recovery.yml`, `queue-tool notarize` and `queue-tool verify-checkpoint-origin` are deleted with their tests.
- `queue-tool` links 14 modules instead of 29. The S3 SDK is gone from `go.mod`; the AWS core modules and `go-jose/v4` stay as indirect requirements of Caddy until it is removed.
- There is no automatic resume state. A failed job reruns from the original app; the app stage resumes only when an operator passes its submission ID. The IDs and Apple's responses are printed and uploaded as a 90-day artifact.
- Nothing retries a failed distribution automatically any more, including Pages delivery. An operator reruns failed jobs.
- The per-submission wait default rises from 5 to 20 minutes and the job budget from 45 to 60 minutes, since there is no later continuation.
- `apple-notarization.json` stays a release asset with a simpler schema 2: team, version and, per stage, submission ID, `Accepted`, submitted archive SHA-256 and final stapled asset SHA-256. It drops schema 1's repository, source commit, run and artifact fields; the release manifest and tag still bind the source. `distribution-publish.sh` checks it with `jq`; it no longer needs a Go record validator.
- Releases started under the old flow cannot be resumed from their checkpoints. A dispatched rerun of such a build signs and submits it afresh, or waits on its app submission ID if one is passed.

## Considered options

- **Keep the REST client.** It removes the native submission process, but it is hand-written Apple and S3 request code we maintain for one unexplained crash.
- **Keep checkpoints but call notarytool.** It keeps most of the 8700 lines to continue from exact submitted bytes; the manual app resume covers the common slow-processing case.
- **Lower the recovery cron to hourly.** Smaller, but it keeps all of the resume machinery the cron depends on.

## Amendment (2026-12-13): notarytool from Xcode 26.3

The crash this ADR treated as unexplained came back on every Distribution run after this change: Xcode 16.4's `notarytool 1.0.0 (38)` exits 133 with `Trace/BPT trap: 5` before returning an ID. The sibling `notary-watch` repository, with the same key, issuer and runner, reproduced it under Xcode 16.4 ([run 40354745932](https://github.com/Dunky13/notary-watch/actions/runs/40354745932)). It got `Accepted` with `notarytool 1.1.0 (39)` from Xcode 26.3 ([run 40407328943](https://github.com/Dunky13/notary-watch/actions/runs/40407328943)). The defect is in that notarytool build, so the decision stands: notarize only with `notarytool`. The `notarize` job now runs notarytool, and only notarytool, from `NOTARY_DEVELOPER_DIR` (Xcode 26.3). It qualifies that tool's version before credentials, checks authentication with a read-only `notarytool history`, and keeps notarytool crash reports from failed runs for 7 days. Building, signing and stapling stay on Xcode 16.4. A workflow test pins notarytool to an Xcode 26.x directory. The REST client stays deleted.

## Amendment (2026-12-13): build with Xcode 26.6, drop the separate pin

The first amendment's separate Xcode 26.3 for notarytool is superseded. CI builds the app, and Distribution builds, signs and notarizes it, with Xcode 26.6 (17F113) on `macos-26` (arm64). The native tests also run on `macos-26-intel`, because Xcode 27 has no Intel runner image and 26.6 is the newest Xcode both architectures ship. The build Xcode's own notarytool is at least 1.1.0, so `NOTARY_DEVELOPER_DIR` is removed. `apple-toolchain.sh` requires a numeric `notarytool --version` of at least `MINIMUM_NOTARYTOOL_VERSION` (1.1.0) before credentials, in the CI `app` job and the Distribution `notarize` job. The release app is still verified on the deployment target: Distribution `notarized-tests` and the CI `app-macos-15` job run on `macos-15` and `macos-15-intel`. Workflow tests guard the Xcode pin, the minimum version and those matrices.

Note (2026-12-13): the Intel graphical UI tests compile with Xcode 26.3 on `macos-15-intel`, because `macos-26-intel`'s IconServices agent never answers and no other working Intel image ships Xcode 26.6. The app build, signing and notarization stay on Xcode 26.6.
