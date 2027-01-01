# Linux app: zbus 6.12 for RUSTSEC-2026-0752

The `Linux app dependencies (cargo deny)` job failed on every pull request after RUSTSEC-2026-0752 ([GHSA-jpqc-cvpm-8cx4](https://github.com/advisories/GHSA-jpqc-cvpm-8cx4), issued 2027-01-01). It follows [RUSTSEC-2026-0740](linux-zbus-rustsec-2026-0740.md), which moved the app to zbus 6.11.

## Advisory

- Affected: zbus before 6.12.0 (and 5.x before 5.19.3). The app reaches zbus only through `ksni 0.4.0` (the tray); it does not use zbus directly, and notifications go through GIO.
- Impact: zbus locks a service's object tree while it waits for one of its interfaces. If a method of that interface registers, unregisters or looks up an object at that moment, both wait forever and the service answers no more calls. Medium severity (CVSS 5.5), local.
- Reach: the tray serves two fixed objects (the status notifier item and its menu). ksni registers them at startup and only looks them up to emit signals afterwards, so the tray does not register or unregister objects while it answers calls. The deadlock needs that, so the app is unlikely to hit it. It is fixed regardless.
- Patched: zbus 5.19.3, and 6.12.0 and later.
- No ignore was added to `linux/deny.toml`, and no check was weakened.

## What changed

Lockfile only (`cargo update -p zbus` in `linux/`); `Cargo.toml` and the toolchain pin are unchanged. ksni 0.4 requires `zbus ^6`, so 6.12.0, the current release, fits. Its `rust-version` is 1.89, which matches `linux/rust-toolchain.toml`.

| Crate | Old | New |
| --- | --- | --- |
| zbus | 6.11.0 | 6.12.0 |
| zbus_macros | 6.11.0 | 6.12.0 |
| zbus_utils | 6.2.1 | 6.3.0 |

- Licences: all three are MIT, which `deny.toml` allows. No crate was added or removed.
- `cargo deny check` (cargo-deny 0.22.2, the version `EmbarkStudios/cargo-deny-action` v2.1.5 pins) reports advisories, bans, licences and sources ok. It still warns about the `syn` and `zruntime` duplicates and the yanked `field-offset` 0.3.6 (a gtk4 dependency); none is new and none is refused.

## Evidence

- `cargo tree -i zbus` shows only zbus 6.12.0, through `ksni 0.4.0`.
- `scripts/test-linux-app.sh` (fmt, `clippy -D warnings` on the pinned 1.89.0, the unit, contract and GTK tests, and the real-app acceptance tests) passed in the pinned `debian:13` container, and the same script, pointed at the pinned `ubuntu:24.04` image, passed there (libadwaita 1.5), including `the_tray_follows_its_host`. The containers were linux/arm64, because the local host is; CI runs amd64.
- Issue #254 (a native Linux job that once hung after a zbus update): no hang in either run.
- macOS cannot build the GTK app, so CI stays the proof on amd64 for the four `Linux app` jobs and `Linux packages`.
