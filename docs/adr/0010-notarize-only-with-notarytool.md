---
status: accepted
---

# Notarize only with notarytool

Releases were notarized by our own client for Apple's Notary API (`internal/notaryapi`, about 1000 lines plus 2000 lines of tests, the AWS S3 SDK and `go-jose`) and a resumable flow around it: stage records, immutable checkpoints after each step, public receipts, a resume script, and a `Distribution recovery` workflow that ran every 15 minutes to continue pending submissions. It existed because native `notarytool submit` crashed once on a hosted runner before returning a submission ID ([notary API recovery](../handoffs/notary-api-recovery.md)). That crash was never reproduced or explained, and the machinery cost about 8700 lines across scripts, Go, workflows and tests.

The decision (owner): notarize only with Apple's `xcrun notarytool`. The `notarize` job runs `scripts/with-apple-signing.sh scripts/macos-signing.sh package`, which for the app and then the DMG signs, runs `notarytool submit --wait` with the App Store Connect key (`--key`, `--key-id`, `--issuer`), prints `notarytool log`, fails on any status other than `Accepted`, checks the log's `jobId` and `sha256` against the submission and archive, then staples and validates. Signing, notarization and stapling stay mandatory; only the bespoke machinery goes.

## Consequences

- `internal/notaryapi`, `macos-resume.sh`, `macos-checkpoint.sh`, `macos-receipts.sh`, `distribution-recover.sh`, `distribution-checkpoints.sh`, the `notarization-stage` action, `distribution-recovery.yml`, `queue-tool notarize` and `queue-tool verify-checkpoint-origin` are deleted with their tests.
- `queue-tool` links 14 modules instead of 29. The S3 SDK is gone from `go.mod`; the AWS core modules and `go-jose/v4` stay as indirect requirements of Caddy until it is removed.
- A timeout or crash leaves no resume state. A rerun signs and submits again, so a slow submission can be duplicated. The submission ID and Apple's responses are printed and uploaded as a 90-day artifact so an operator can check `notarytool info` first.
- Nothing retries a failed distribution automatically any more, including Pages delivery. An operator reruns failed jobs.
- The per-submission wait default rises from 5 to 20 minutes and the job budget from 45 to 60 minutes, since there is no later continuation.
- `apple-notarization.json` stays a release asset with a simpler schema 2: team, version and, per stage, submission ID, `Accepted`, submitted archive SHA-256 and final stapled asset SHA-256. `distribution-publish.sh` checks it with `jq`; it no longer needs a Go record validator.
- Releases started under the old flow cannot be resumed from their checkpoints. A dispatched rerun of such a build signs and submits it afresh.

## Considered options

- **Keep the REST client.** It removes the native submission process, but it is hand-written Apple and S3 request code we maintain for one unexplained crash.
- **Keep checkpoints but call notarytool.** It keeps most of the 8700 lines for a benefit (no duplicate submission after a timeout) that Apple's own submission history already covers.
- **Lower the recovery cron to hourly.** Smaller, but it keeps all of the resume machinery the cron depends on.
