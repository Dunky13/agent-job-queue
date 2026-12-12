# Notarize only with notarytool

## Goal and scope

Owner decision, recorded in [ADR 0010](../adr/0010-notarize-only-with-notarytool.md): drop our Notary API client and the resumable notarization tooling, and notarize only with `xcrun notarytool`. Builds are still Developer ID signed, notarized and stapled. Branch `dunky13/notarytool-only`, stacked on `dunky13/cut-pass` (PR #128). Nothing was pushed, published or submitted to Apple.

## New flow

The `notarize` job in `distribution.yml`:

1. Builds `queue-tool` and qualifies Xcode 16.4 (`apple-toolchain.sh`) before any credential is loaded.
2. Downloads and verifies the original CI artifact (`distribution-source.sh download`), extracts the app and runs `queue-tool verify-app`.
3. Runs `scripts/with-apple-signing.sh scripts/macos-signing.sh package 'prepared-app/Agent Queue.app' dist "$BUILD_VERSION"`. For the app, then the DMG, `macos-signing.sh`:
   1. signs inside out and verifies against the team requirement;
   2. runs `xcrun notarytool submit ARCHIVE --key --key-id --issuer --output-format json` and prints the ID at once (retried once only if no ID came back);
   3. runs `xcrun notarytool wait SUBMISSION_ID --timeout NOTARY_TIMEOUT` (retried up to twice only if it died without a status);
   4. runs `xcrun notarytool log SUBMISSION_ID` and prints it;
   5. fails unless the status is `Accepted` and the log's `jobId` and `sha256` match the submission and the archive;
   6. runs `stapler staple`, `stapler validate`, then `syspolicy_check` and `spctl` (app) or `spctl --type open` and `hdiutil verify` (DMG).
4. Uploads the notarytool responses and logs as `Apple-notarization-logs-...` with `if: always()`.
5. Renders `agent-job-queue.json` and uploads the six release assets.

`notarized-tests`, `publish` and `delivery` are unchanged apart from `publish` no longer building a Go record validator.

## Removed

| What | Lines |
|---|---|
| `internal/notaryapi` (client, record, tests, testdata) | 3058 |
| `macos-resume.sh`, `macos-checkpoint.sh`, `macos-receipts.sh`, `distribution-recover.sh`, `distribution-checkpoints.sh` | 1238 |
| `.github/actions/notarization-stage`, `distribution-recovery.yml` (the 15-minute cron) | 178 |
| Their tooling tests (checkpoint, distribution checkpoint, recover, receipts, resume, stage record, resume ticket retries) | about 3950 |
| `queue-tool notarize`, `queue-tool verify-checkpoint-origin` and `VerifyCheckpointOrigin` | about 70 |
| `with-apple-signing.sh` outcome file, `macos-signing.sh` ticket recovery file | about 25 |

Whole change: 54 files, about 9200 lines deleted and 420 added before docs. `go.mod` drops `aws-sdk-go-v2/service/s3` and its internal modules. `aws-sdk-go-v2`, its `credentials` and `go-jose/v4` stay as indirect requirements because Caddy's tree (`caddypki`, `caddytls`) still imports them (`go mod why -m`). `queue-tool` now links 14 modules, down from 29, none of them AWS or go-jose.

There were no notary-specific CI shards or weights: the runtime partitions enumerate packages dynamically and `backend-test-weights.tsv` covers only the backend.

## Kept, and why

- `macos-signing.sh` (signing, `verify-app`, `verify-dmg`, the CloudKit-only ticket retry): it is the notarytool path, and `test-notarized-installer.sh` and `build-app.sh` use it.
- `queue-tool verify-build-artifact`, `verify-app`, `render-manifest`: `distribution-source.sh`, the `notarize` job and CI use them.
- `with-apple-signing.sh`: disposable Keychain, private key file and trusted-context checks.
- `apple-notarization.json` as a release asset, now schema 2 (team, version, and per stage the submission ID, `Accepted`, submitted and final SHA-256). Schema 2 drops schema 1's `repository`, `source_sha`, `run_id`, `run_number`, `build_attempt`, `artifact_id` and `artifact_digest` fields and the stage `phase` and `prepared_*` fields; the release manifest and tag still bind the source commit. It keeps the asset inventory, Pages and old release links unchanged, and stays a permanent Apple record after the 90-day log artifact expires. `record.go` was not needed for it; `distribution-publish.sh` checks it with `jq`.

## Behaviour changes

- No automatic resume state. A rerun signs and submits again, unless it is dispatched with `app_submission_id`, which waits on that earlier app submission instead (`NOTARY_APP_SUBMISSION_ID` in `macos-signing.sh`). The DMG cannot be resumed: a rebuilt image has new bytes, so an earlier ticket never staples to it.
- Nothing retries failed distribution or Pages delivery automatically; rerun failed jobs.
- `APPLE_NOTARY_TIMEOUT` defaults to `20m` (was `5m`), and the job budget is 60 minutes (was 45).
- `QUEUE_NOTARY_TOOL` is now `QUEUE_TOOL` (`distribution-source.sh`).

## Validation

Run on `46da143` through `agent-heavy` with `GOTOOLCHAIN=go1.26.11` (the `go.mod` toolchain; the local Nix Go lacks `LICENSE`).

| Step | Result | Seconds |
|---|---|---|
| go core-1 | PASS | 241 |
| go core-2 | PASS | 237 |
| go https (includes `cmd/*`) | PASS | 117 |
| go installer | PASS | 87 |
| go tooling 1 (53 of 105 tests, includes the workflow tests) | PASS | 121 |
| go tooling 2 (52 of 105 tests) | PASS | 68 |
| build-go | PASS | 67 |
| build-app | PASS | 145 |
| test-dmg `--finder-layout` | PASS | 3 |
| test-installer | PASS | 144 |
| check-source, gofmt, vet, ShellCheck, actionlint | PASS | 52 |
| Linux `queue-tool` build | PASS | 18 |
| govulncheck | FAIL, unchanged | 38 |

Review fixes (`e49f332`, `98748e9`: submit then wait, retries, `app_submission_id` resume) were run again through `agent-heavy`: check-source, gofmt, vet, ShellCheck, actionlint, go core-1 (219 s), core-2 (249 s), https (59 s), installer (87 s), tooling 1 (105 s) and tooling 2 (88 s) all PASS. The app and DMG builds were not rerun; those commits do not touch them.

`npm run lint:web` was skipped: no web file changed and `node_modules` is not installed in this worktree. govulncheck reports the same 9 findings as the cut-pass base (`x/net` 0.63.0, the standard library, Caddy's `go-jose/v3`); none come from this change. The tooling suite went from 205 and 193 seconds per shard (cut-pass) to 121 and 68, so one shard may now fit the 12-minute budget; that is left to the owner.

## Not covered, needs a real release run

- `notarytool submit --wait` with the API key on the hosted `macos-15` runner and Xcode 16.4. That exact combination crashed once with `Trace/BPT trap: 5` before returning an ID ([notary API recovery](notary-api-recovery.md)); it was never reproduced, so the first release run is the proof.
- The real JSON shape of `submit --wait` and `notarytool log` (`id`, `status`, `jobId`, `sha256`); the tests use fakes of Apple's documented shape.
- Stapling, `spctl` and `syspolicy_check` against a real ticket, and the Apple Silicon and Intel `notarized-tests` jobs.
- Publication with the schema 2 `apple-notarization.json`, and Pages delivery after it.
- Hosted CI for the changed workflows.

## Next steps

1. Push the branch and open the PR on top of #128.
2. After merge, watch the first `Distribution` run's `notarize` job; on any failure read the printed `notarytool log` and the `Apple-notarization-logs-...` artifact.
3. If `notarytool` crashes again on Xcode 16.4, try a newer Xcode on the runner before reconsidering the REST client.
