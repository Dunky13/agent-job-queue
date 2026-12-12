# Remote test fixtures

`caddy-layout.json` describes the certificate authority storage that the former
Caddy-based phone gateway (Caddy v2.11.9 internal issuer) created: file paths,
modes, PEM block types, key type, and the subject, path length, key usage and
lifetime of its root, intermediate and leaf certificates. It contains no keys
or certificates. `TestAuthorityMigratesCaddyStorageWithoutReplacingRoot`
generates fresh material in exactly that layout at runtime.
