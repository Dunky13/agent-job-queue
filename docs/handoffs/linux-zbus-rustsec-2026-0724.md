# Linux app: zbus 6.9 for RUSTSEC-2026-0724, and Rust 1.89

The `Linux app dependencies (cargo deny)` job failed on every pull request after RUSTSEC-2026-0724 ([GHSA-pw6x-mf6v-82h4](https://github.com/advisories/GHSA-pw6x-mf6v-82h4), published 2026-12-26).

## Advisory

- Affected: zbus 5.13.2, which the app reached only through `ksni 0.3.9` (the tray). The affected zbus stops reading its connection when a message header has an unknown field, so any peer on the session bus can cut the tray off the bus.
- Patched: zbus 6.9.0 and later. There is no fix in the 5.x line, so no 5.x pin or patch could clear it.
- No ignore was added to `linux/deny.toml`, and no check was weakened.

## What changed

- `linux/Cargo.toml`: `ksni` 0.3 to 0.4 (needs zbus 6, rust-version 1.89). `Cargo.lock` now resolves zbus 6.9.0. ksni 0.4 removed the `async-io` feature; its `zruntime` feature is the runtime-agnostic replacement (async-io through zbus), so the features are `["zruntime", "blocking"]` with default features still off. Tokio is not in the dependency tree.
- `linux/src/tray.rs`, the ksni 0.4 API: `Tray::watcher_online` is `tray_available`, `Tray::watcher_offline(OfflineReason)` is `tray_unavailable(Error)`, and `Tray::activate` and `StandardItem::activate` take the XDG activation token as a parameter (ignored; the window opens the same way). The tray still waits for a late watcher, follows it away and back, and keeps the service when the watcher leaves.
- **Behavior change: the tray follows its host, not only the watcher.** ksni 0.4 asks the watcher for a registered tray host right after registering and again on each `StatusNotifierHostRegistered` and `StatusNotifierHostUnregistered` signal, and calls `tray_unavailable(Error::NoHost)` when there is none. ksni 0.3.9 skipped that check because the app builds the tray with `assume_sni_available(true)`, so a watcher without a host counted as a tray that was up. Now a session with a watcher but no host (a restarting shell, a standalone watcher) runs in background mode with notifications, and a host registering later brings the tray back. This matches [ADR 0016](../adr/0016-linux-packaging-and-updates.md), which says the host is checked and followed. `tray.rs` doc comments now say "tray host".
- Rust minimum 1.85 to 1.89 (`rust-version` in `linux/Cargo.toml`, `channel = "1.89.0"` in `linux/rust-toolchain.toml`). 1.89 is the lowest release the new tree builds on: ksni 0.4, zbus 6.9, zbus_macros and zbus_utils declare it, and the rest of the tree declares 1.88 or less.
- `scripts/test-linux-app.sh`: the Debian 13 container used Debian's `rustc` and could no longer build the crate, so it installs the pinned toolchain with Debian's `rustup` package (1.27 has no argument-less `rustup toolchain install`, which arrived in 1.28, so the script reads the channel itself and cargo then picks it up from `rust-toolchain.toml`). The toolchain lives in the cached `/cargo`. `clippy -D warnings` still gates on Debian 13 and native, now on 1.89.0.
- Docs: `docs/specs/cross-platform-desktop.md`, `docs/handoffs/wp9-linux-app-scaffold.md`, the Dependabot comment for the gtk4 and libadwaita ignore (their 1.92 floor is still above the pin).

## Consequence for Debian 13

Debian 13's packaged `rustc` is 1.85.1, so building the app from source with distribution Rust no longer works; use rustup with the pinned toolchain. The `.deb`, `.rpm` and Arch packages are built in CI with the pinned toolchain, so installed packages are unaffected. Fedora and Arch use their own `rustc`, which is newer than 1.89.

## Evidence

- `cargo update -p ksni` resolves zbus 6.9.0 and drops zbus 5.13.2; Tokio is not in the tree. `cargo fmt --check` passes locally.
- CI on the final head of PR 246: `Linux app dependencies (cargo deny)` passes with no ignore in `deny.toml`. `Linux app` passes on native (Ubuntu 24.04, libadwaita 1.5), Debian 13 (rustc 1.89.0 from rustup), Fedora 45 and Arch. Each runs `cargo clippy -D warnings` where gated (native, Debian 13), the unit tests, the GTK tests and `linux/tests/tray.rs`, whose one test `the_tray_follows_its_host` reports `ok` in all four jobs (it runs the real ksni service on a private session bus, in two cases: the watcher late, lost and back, and the host absent, registered and unregistered). `Linux packages (build and lint)` and the six Linux package install tests pass.
- Rust 1.89 lints that the 1.85.1 pin did not have, fixed rather than allowed: `collapsible_if` (let chains are stable from 1.88; 24 sites in `linux/src` and `linux/tests`) and `cloned_ref_to_slice_refs` (`std::slice::from_ref`). No `allow` was added.
- First CI round failed only on `shellcheck` (an apostrophe in a comment inside the container script) and on those lints; both fixed in this PR.
- `linux/tests/tray.rs` has a second case for the host check: a watcher whose host flag the test controls, with `StatusNotifierHostUnregistered` in its interface. It asserts three transitions, each waited for on the service's own channel (no sleeps): host absent at the start means no tray (`spawn` reports no host and `false` arrives), a registered host means tray up (`true`), an unregistered host means the fallback (`false`). The two cases run in turn inside one test, because they share the bus, the watcher name and the default main context.
- ksni 0.3.9's startup race (a watcher that appeared between the first failed registration and the name subscription was missed, see [WP10, Linux: Scheduling](wp10-linux-scheduling.md)) is gone: 0.4 subscribes before it registers.
- GTK cannot build on macOS, so nothing Linux-specific ran locally beyond `cargo update`, `cargo metadata` and `cargo fmt`; CI is the proof.
