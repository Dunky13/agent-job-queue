# Fix the release pipeline

PR #148, branch `dunky13/fix-release-pipeline`. No release has been published since build 389 on Dec 4. Two separate failures caused that.

## 1. Xcode 16.4's notarytool traps before returning a submission ID

Evidence:

- Every Distribution run after 8cc1c83 that reached `Sign and notarize main installer` (eight runs, 49037621408 through 49074316431) failed there. Both `xcrun notarytool submit` attempts exited 133 with `Trace/BPT trap: 5`, with empty stderr and no output, before printing an ID. The runner was image `macos15` 20261207.0585.1 with Xcode 16.4 (16F6) and `notarytool 1.0.0 (38)`. Example: job 150954857044. Build 54 (image 20260907.0337.1) trapped the same way.
- Controlled comparison in the sibling repository `notary-watch`, with the same API key ID, issuer, `--key` file mode and runner:
  - Xcode 16.4's notarytool trapped ([run 40354745932](https://github.com/Dunky13/notary-watch/actions/runs/40354745932)).
  - With `notarytool 1.1.0 (39)` from Xcode 26.3 (17C529), both submissions came back `Accepted` ([run 40407328943](https://github.com/Dunky13/notary-watch/actions/runs/40407328943), notary-watch PR #3).
- Locally, notarytool 1.1.4 (43) from Xcode 27.2 never trapped across a key and environment matrix. The secret parses as a valid PKCS#8 P-256 key.
- No log shows `stapler`, `spctl` or `syspolicy_check` crashing.
- Run 49053836287 (fb33811) failed earlier, in `distribution-source.sh select`, with no message. That failure was not investigated.

Root cause: a defect in Xcode 16.4's notarytool build, not in our key or environment.

Fix (amendment to [ADR 0010](../adr/0010-notarize-only-with-notarytool.md); notarytool stays the only client):

- The `notarize` job keeps `DEVELOPER_DIR` on Xcode 16.4 for building, signing and stapling. It sets `NOTARY_DEVELOPER_DIR=/Applications/Xcode_26.3.app/Contents/Developer` and `EXPECTED_NOTARYTOOL_VERSION=1.1.0`.
- `macos-signing.sh` routes every notarytool call (`history`, `submit`, `wait`, `log`) through `macos_notarytool`, which sets `DEVELOPER_DIR` to the notarization Xcode for that call only.
- Only notarytool moves, because it is the only tool that crashed. The app is built and qualified with Xcode 16.4, and stapler and Gatekeeper checks work there.
- `apple-toolchain.sh` fails before credentials if the notarization Xcode is missing or its notarytool version differs, and prints the version. Both Xcodes ship a major-1 notarytool, so the check pins the full version.
- Before signing, a read-only `notarytool history` proves the key works without creating a submission.
- On failure, any `~/Library/Logs/DiagnosticReports/*notarytool*` report is uploaded as `notarytool-crash-reports-...` for 7 days. Files containing key material markers are dropped first. Crash reports record threads and loaded images, not key bytes, and the key file is deleted after the wrapper exits.
- `NOTARY_KEY_ID` must be exactly ten characters, Apple's key ID length.
- A workflow test fails if notarytool's directory is not an Xcode 26.x path separate from the build Xcode.

## 2. Publish returned HTTP 403 on 58508c7

Evidence: job 150834006836 failed with `gh: Resource not accessible by integration (HTTP 403)`. Its token had `Contents: write, Metadata: read`, the same as the build 389 publish (job 145408662510). The workflow and script were unchanged. 8cc1c83 was pushed to main at 22:37:52Z and changed `.github/workflows`, and the 58508c7 publish ran at 22:54Z.

The likelier precise rule: GitHub refuses a `GITHUB_TOKEN` tag (and so a release that creates one) when the commit's `.github/workflows` differs from the latest commit of every branch. Allowing it would need a `workflows` permission ([community discussion 151442](https://github.com/orgs/community/discussions/151442), [35410](https://github.com/orgs/community/discussions/35410)). Other reports describe it more loosely as "not a branch head" ([121022](https://github.com/orgs/community/discussions/121022), [action-gh-release 411](https://github.com/softprops/action-gh-release/issues/411)). No official GitHub page documents either rule. `GITHUB_TOKEN` cannot be granted `workflows`, and App tokens are banned.

Fix:

- When the build's tag does not exist yet, `distribution-publish.sh` checks `commits/SHA/branches-where-head` before any write.
- If the build is no longer the head of main, it prints a notice that the newer main build publishes once its CI passes, sets `published=false` and exits 0. `delivery` then skips, and a workflow test guards that gate.
- A failed lookup fails closed. The head of main always matches main's workflows, so the check covers the narrower rule. It is conservative: a superseded build whose workflows still match is skipped as well.

No partial release or tag was left: there is no draft or release for build 405, and no `build-4*` tag.

## Validation (local)

See the PR description for the exact candidate's results: fake-notarytool signing tests, toolchain, workflow and tooling tests, actionlint, shellcheck, `go build ./... && go vet ./...` and govulncheck as CI runs it.

## Remaining, only a real run can prove

1. After merge, the next Distribution run must show `Notarization client: notarytool 1.1.0 (39)`, a successful `notary-authentication` (history) step, IDs and `Accepted` for the app and the DMG, matching logs, stapling, then publication.
2. If the Xcode 26.3 notarytool also traps, the failed run uploads its crash report for diagnosis.
3. The superseded-build skip path runs only when main moves during a distribution.
