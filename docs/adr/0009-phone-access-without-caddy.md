---
status: accepted
---

# Phone access without Caddy

Phone access ran Caddy v2 as a library inside `agent-remote`. Caddy brought certmagic and smallstep/certificates, which pulled in `go-jose/v3` with unpatched advisories, and grew `agent-remote` to 955 packages and 96.5 MB. The service used only a small part of Caddy: one HTTPS listener, Basic authentication, a local certificate authority, a log file and a reverse proxy to the API on a private Unix socket.

`agent-remote` now serves phone access with the Go standard library, `golang.org/x/crypto/bcrypt` and `golang.org/x/time/rate`. `agent-remote` drops to 221 packages, and `go-jose/v3` leaves the module graph.

## Decision

- **HTTPS.** `net/http` serves HTTP/1.1 and HTTP/2 over TLS 1.2 or later on the first configured host and port. TLS 1.2 is limited to the six ECDHE AES-GCM and ChaCha20-Poly1305 suites, matching Caddy's AEAD-only default. The timeouts are the same as before: 5 s to read headers, 30 s to read, 30 s to write, 30 s idle, 16 KiB of headers, and a 1 s grace period on shutdown. No `Server` header is sent.
- **Request chain.** A request whose `Host` is not a configured host gets 421 before authentication. Next come the existing authentication admission limits, then Basic authentication for `agent` against the stored cost-14 bcrypt hash. The API handler runs in the same process after `Authorization`, `Forwarded` and `X-Forwarded-*` are removed. The reverse-proxy hop and the private Unix socket are gone. Only the service's own readiness checks used the socket, and they now probe the HTTPS challenge.
- **Credential cache.** Like Caddy's `basic_auth` cache, results (including failures) are cached, at most 1,000 entries, and concurrent checks of one password share one bcrypt run. The cache key is an HMAC of the password under a random per-process key, so plaintext passwords are not kept in memory, which Caddy did. Missing credentials never reach bcrypt. The challenge is still `Basic realm="restricted"`.
- **Certificates.** The service keeps Caddy's storage: `caddy/pki/authorities/local/{root,intermediate}.{crt,key}` under the remote state directory, with 0600 files and 0700 directories. Startup still refuses unsafe or linked files and a partial or mismatched root. Phones trust only the root, so an intermediate that is partial, mismatched or not signed by the stored root is discarded and a new one is minted under the same root. A lone `root.key` without `root.crt` or intermediate files was never trusted, so it is replaced as on a fresh install. A fresh install creates an ECDSA P-256 root (10 years) in the same layout. The intermediate (ECDSA P-256, 7 days) is created when it is missing and renewed and saved once less than a third of its lifetime is left. Leaf certificates are made in memory through `tls.Config.GetCertificate`. Each is ECDSA P-256, valid for 12 hours, renewed with a third of its lifetime left, and has a random 127-bit serial. A leaf has an empty subject with critical SANs for every configured host (DNS names and IP addresses), digitalSignature, serverAuth and clientAuth, which is Caddy's internal-issuer profile. The server sends the leaf with its intermediate. An unknown SNI name gets no certificate. Error messages never contain key material.
- **CSRF.** Gorilla CSRF stays. The API's own exact `Origin` allowlist and strict HTTPS `Referer` check run first, then Gorilla's double-submit token in `X-CSRFToken` with its Secure, HttpOnly, SameSite=Strict cookie. The tests now send requests in the form the gateway passes in process, with an origin-form URL and TLS state set.
- **Log.** `gateway.log` gets HTTP server errors and certificate failures. It rotates at 2 MiB and keeps three backups (`gateway.log.1` to `.3`). A backup older than seven days is removed at the next rotation.
- **Migration.** The generation marker changes from `embedded-caddy-v1` to `embedded-stdlib-v1`, so a service recorded by an older release is never adopted as running. Serving removes the Caddy-era `gateway.json`, which held the password hash. Old Caddy leaf certificates, locks and rotated `gateway-*.log` files stay in the private state directory and are no longer read.

## Consequences

- Phones that trust the existing `root.crt` keep working without reinstalling it, because the root and its key never change. A test runs the migration on fresh material generated in the exact layout and certificate profile recorded from the Caddy-based release.
- Caddy logged at WARN level, which left out TLS handshake noise. The new log records every `net/http` server error, so scanners can fill it faster. Rotation keeps it under about 8 MiB.
- The old private socket allowed only 32 accepted API connections. That limit did not apply to Caddy's own TCP listener, and it is not kept. The authentication admission limits still bound the work that unauthenticated clients can cause.
- If the process stops between writing a renewed intermediate key and its certificate, the next start discards the mismatched pair and mints a new intermediate under the same root. If renewal fails while the current intermediate is still valid, the error is logged and leaves keep being signed with it until it expires.
- The root is not renewed, as in Caddy. If the root expires, startup fails with a clear error instead of replacing phone trust.

## Exception to the established-library rule

The owner rule is to use established libraries for security-sensitive behaviour. This decision makes an explicit exception for three small pieces of in-house code: the Basic credential check with its cache and single-flight, and leaf and intermediate issuance. The exception is justified because:

- Each piece is a thin layer over established implementations. TLS is `crypto/tls`, certificates are built and checked by `crypto/x509`, keys come from `crypto/ecdsa` and `crypto/rand`, passwords are compared by `golang.org/x/crypto/bcrypt`, and rate limiting is `golang.org/x/time/rate`. No cryptographic primitive, protocol or password scheme is implemented here.
- The only established alternative found was Caddy itself. Its dependency tree is the advisory and size problem this decision removes.
- The code is small and fully covered by tests: issuance and renewal, SAN coverage, chain checks against the stored root, refusal of unsafe files, recovery of a broken intermediate, migration from the Caddy layout, and the cache bounds and single-flight behaviour.

## Considered options

- Replace Gorilla CSRF with Go's `http.CrossOriginProtection` (Go 1.25 and later, so available in 1.26). It cannot keep parity. It rejects only requests whose `Sec-Fetch-Site` or `Origin` shows a cross-origin browser request, and allows requests that send neither. It has no token, so the rejected cases for a missing, invalid or other-session `X-CSRFToken` would be accepted, and the token cookie with its attributes would go away. It does not check `Referer`. The API's own `Origin` and `Referer` checks are already stricter than it, so adding it would add nothing. Gorilla CSRF and SecureCookie are two small modules with no known advisories.

- Keep Caddy and wait for upstream to drop `go-jose/v3`. This keeps the advisories and the size, with no date for a fix.
- Keep the private Unix socket and a stdlib reverse proxy. The extra hop and the unauthenticated local listener are no longer needed.
- Sign leaves straight from the root and drop the intermediate. This is simpler, but the existing storage checks and a downgraded release both expect the intermediate files.
