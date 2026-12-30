# Linux app: zbus 6.11 for RUSTSEC-2026-0740

The `Linux app dependencies (cargo deny)` job failed on every pull request after RUSTSEC-2026-0740 ([GHSA-v9rf-3vmw-55xv](https://github.com/advisories/GHSA-v9rf-3vmw-55xv), published 2026-12-29). It follows [RUSTSEC-2026-0724](linux-zbus-rustsec-2026-0724.md), which moved the app to zbus 6.9.

## Advisory

- Affected: zbus before 6.10.0 (and 5.x before 5.19.2). The app reaches zbus only through `ksni 0.4.0` (the tray).
- Impact: one message from any peer on the session bus can make zbus use up to 3 GiB of memory, end the bus connection, or panic.
- Patched: zbus 5.19.2, and 6.10.0 and later.
- No ignore was added to `linux/deny.toml`, and no check was weakened.

## What changed

Lockfile only (`cargo update -p zbus` in `linux/`); `Cargo.toml` and the toolchain pin are unchanged. ksni 0.4 requires `zbus ^6`, so 6.11.0, the current release, fits. Its `rust-version` is 1.89, which matches `linux/rust-toolchain.toml`.

| Crate | Old | New |
| --- | --- | --- |
| zbus | 6.9.0 | 6.11.0 |
| zbus_macros | 6.9.0 | 6.11.0 |
| zbus_utils | 6.2.0 | 6.2.1 |
| zocket | 0.2.2 | 0.3.0 |
| zruntime (new, via zbus 6.11.0) | none | 0.3.1 |

- Licences: all five are MIT, which `deny.toml` allows.
- New duplicate: `zruntime` 0.2.5 (from `ksni 0.4.0`) and 0.3.1 (from `zbus 6.11.0`). `multiple-versions = "warn"` reports it and does not refuse it.
- `zruntime` 0.2.5 no longer depends on `zocket`: it is optional there, and only zbus 6.9 enabled it. zbus 6.11.0 depends on `zruntime` 0.3.1 directly, and 0.3.1 depends on `zocket`.
- `ksni 0.4.0` is the latest release and requires `zruntime ^0.2`, so it runs on 0.2.5 while zbus uses 0.3.1. Both enable the `helper` feature, so the cost is one extra helper thread, not a panic. The duplicate goes away when ksni moves to `zruntime` 0.3.
- `cargo tree -i zbus` shows only zbus 6.11.0, reached through `ksni 0.4.0`.

## Evidence

- `cargo update -p zbus` resolved the versions above; `cargo tree -i zbus` was run locally.
- GTK cannot build on macOS, so CI is the proof. See the pull request for the result on `Linux app dependencies (cargo deny)`, the four `Linux app` jobs (native, Debian 13, Fedora 45, Arch; including `the_tray_follows_its_host` and the GTK tests) and `Linux packages`.
