# Dependency batch: PRs 82 and 85

## Change

One maintainer-owned PR replaces both Dependabot PRs. Their commits fail Commit
policy with `missing author-matching DCO sign-off`, as described in
[CONTRIBUTING.md](../../CONTRIBUTING.md#commit-policy).

| Original PR | Dependency | Previous | Updated |
| --- | --- | --- | --- |
| #82 | `github.com/aws/aws-sdk-go-v2` | 1.47.5 | 1.47.7 |
| #82 | `github.com/aws/aws-sdk-go-v2/credentials` | 1.20.12 | 1.20.15 |
| #82 | `github.com/aws/aws-sdk-go-v2/service/s3` | 1.114.6 | 1.114.8 |
| #82 | `github.com/caddyserver/caddy/v2` | 2.11.7 | 2.11.9 |
| #82 | `github.com/go-jose/go-jose/v4` | 4.1.6 | 4.1.9 |
| #82 | `modernc.org/sqlite` | 1.61.0 | 1.61.1 |
| #82, #85 | `@playwright/test` | 1.64.1 | 1.65.1 |
| #82, #85 | `eslint` | 10.13.0 | 10.15.0 |
| #82, #85 | `globals` | 17.13.0 | 17.14.0 |
| #85 | `actions/setup-go` | 7.0.0 | 7.1.0 |
| not in either | `cross-spawn` (npm, indirect) | 7.0.6 | 7.1.2 |

Where the PRs overlap, the newer version from #85 is used. The
`actions/create-github-app-token` update in #85 is dropped because #89 removed
that action. `cross-spawn` fixes GHSA-ghv9-86vm-4v8m, a Windows-only command
injection. `npm audit` already reported it on main, together with moderate
`minimatch` advisories that the `eslint` update clears. The new indirect npm
package `@isaacs/nonrecursive-glob-match` comes with that newer `minimatch`.

Caddy 2.11.9 fixes the password-cache race that `internal/remote/gateway.go`
works around with base64 hashes. The workaround still works and is unchanged.

## Validation

Independent Standards and Spec reviews found nothing blocking. `go mod verify`,
`go mod tidy -diff`, govulncheck and `npm audit` are clean. Hosted CI results
belong to the replacement PR.

## Remaining work

After this merges, verify the author, sign-off and signature of the squash
commit, then close #82 and #85. Newer releases than these exist; the next
scheduled Dependabot run proposes them.
