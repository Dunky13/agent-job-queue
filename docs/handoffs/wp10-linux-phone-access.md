# WP10, Linux: Phone access and Permissions

Sixth group of the WP10 pull requests for Linux ([spec](../specs/cross-platform-desktop.md) section 4; after [Queue](wp10-linux-queue.md), [System](wp10-linux-system.md), [Scheduling](wp10-linux-scheduling.md), [Agents](wp10-linux-agents.md) and [About and updates](wp10-linux-about-updates.md)). It ports the Mac's Phone access page (`native/Settings/RemoteAccess.swift`) and Permissions page (`native/Settings/PermissionsSettings.swift`) to GTK 4 and libadwaita, and is the first screen to reveal a file (the parity row File reveal). Go decides (ADR 0014), so there are Go changes.

## What changed

- **Phone access** (`linux/src/phone.rs`, wired in `ui.rs`), in the Mac's order and words, as `AdwPreferencesGroup`s: **Remote access** (the switch **Allow phone access** with its state word and tone, the first-time note, Go's failure, the good news); **Phone sign-in** (the username Go names, **New password**, **Save password and enable** or **Update password**); **Connect from your phone** (the address with copy and **Open**, then the Mac's four steps, with **Show in Files** on the first); and, only here, **Firewall**.
- **Go decides.** `agent-remote status --json` is the page's one source; the shell asks `status`, `enable`, `disable` and `configure` (password as JSON on a private pipe, never in the argv) with the Mac's deadlines, parses strictly (`deny_unknown_fields`, and an answer that cannot be true is refused: serving while off, on with no password, an address before setup or not this service's) and shows Go's words. Go also decides the password: the button is on when there is text, and Go's "Use at least 4 characters. No special characters required." comes back if it refuses one (the Mac duplicates that rule in Swift and disables the button; see decisions). A failure never carries the password (`phone::redact`). After Go has recorded the choice the window tells the helper supervisor (`Control::PhoneAccess`), as the Mac's store does with `supervisor?.start(.remote)`.
- **Poll.** While the page is on screen the app reads the status every 5 seconds, as the Mac does; only the first read, with nothing yet to show, holds the page ("Loading status…"); an answer read before a change began is dropped.
- **Permissions** (`linux/src/permissions.rs`): the Mac's card title, then three rows with a state word and an explanation: **Notifications** (a service answers on the session bus: `org.freedesktop.Notifications` or GNOME Shell's `org.gtk.Notifications`, running or activatable), **Tray icon** (the host the tray already follows, told by `Shell::set_tray_host`) and **Background mode** (what closing the window means with and without an icon, ADR 0016). A link row opens the desktop's own page where it has one: `gnome-control-center notifications` or `systemsettings kcm_notifications` when the program is installed, and, on GNOME with no tray host, the AppIndicator extension page (ADR 0016). Nothing is claimed before the bus or the host has answered ("Checking…"). Whether the desktop actually shows a notification for this app is its own setting and is not read.

## Go changes

- `agent-remote status --json` gains `firewall` (`null` or `{"message", "commands"}`), built once in `statusDocument`; Linux fills it when enabled and firewalld or ufw is active (`hostFirewallAdvice`, the logic that already printed this advice on enable, now structured; the terminal text is unchanged). `null` on macOS and Windows. The Mac's decoder ignores unknown keys, and Windows has no reader of this status yet (`windows/AgentQueue.Core` only names the command), so no Windows contract changes; when its Phone access page lands it must take this field (`remote-status-*-linux.json` are the shape).
- **A packaged Linux install could not enable phone access.** `enable` wrote a launchd plist, called `/bin/launchctl` and refused a `/usr/bin` binary as an uncompleted bundle. `remotePaths.linuxApp` (set only outside test mode on Linux) makes the app the owner, as on a managed Mac: no definition, no launch tool, no wait for the service; `explainManagedEnable` says who starts it. macOS and Windows paths are unchanged.
- Fixtures `native/tests/fixtures/remote-status-{off,saved,ready,attention}-linux.json` are written by `TestStatusContractGolden` (regenerate: `go test -p 2 ./internal/remote -run '^TestStatusContractGolden$' -update`), from Go's own output (the cert path is under a fixed account name). `phonePage` and `permissionsPage` in `ui-copy.json` hold the Mac's literals (`TestQueueCopyIsTheMacsWords`).

## Decisions and words for the owner

- **Linux-only words (pending owner review).** Phone access: **Show in Files**, the first step ("Send the public root.crt to your phone over USB or your preferred file transfer. Use Show in Files below to find it."; the Mac's names Share certificate, Finder and AirDrop), "At least 4 characters. No special characters required." (the entry row takes no placeholder), **Address**, "Address copied", **Copy command**, "Command copied", **Firewall**, and the sentences Go writes for it. Permissions: every sentence except the card title, **Open Notification Settings**, **Open the extension page**, and the state words Available, Unavailable, Shown, Not available, In the tray, Notifications only, Checking….
- **Password gate.** The Mac disables the button until the password is acceptable (a Swift copy of Go's rule). Here the button needs text and Go's refusal is shown. Alternative: copy the rule into Rust (drift risk) or add a Go check command.
- **No share sheet.** Linux has none, so Share certificate is absent.
- **Needs attention while the service starts.** As on the Mac, enabled-but-not-running is reported as "Needs attention: Remote service is not running" until the service is up; the next poll clears it.

## Tests

- Go: `TestStatusContractGolden`, `TestLinuxFirewallAdvice`, `TestLinuxAppEnableRecordsTheChoiceAndStartsNothing`, `TestLinuxAppStartsItsOwnService`; the whole `internal/remote` suite.
- Rust: `phone.rs` and `permissions.rs` unit tests; `linux/tests/client.rs` (argv, password on standard input, Go's refusal in its words, `agent-remote` beside `agent-heavy`), `contract.rs`, `words.rs`; `linux/tests/gtk.rs` step 21 (`gtk/phone.rs`: order and words for each of Go's four answers, tones, accessible names, copy, open and reveal requests, the Mac's walkthrough through a controller stand-in) and step 22 (`gtk/permissions.rs`: five recorded sessions, the live bus probe with and without a service, the tray followed).
- Captures (`scripts/linux-app-checks.sh`, uploaded by the `linux-app` jobs, light and dark): `linux-phone-{ready,saved,off,attention}-*`, `linux-phone-before-*`, `linux-permissions-{gnome,gnome-tray,no-notifications,kde}-*`, `linux-permissions-before-*`.

## NOT PERFORMED

A real phone installing the certificate, a router or VPN, a real firewalld or ufw, a real notification on GNOME or KDE, a real tray host, `gnome-control-center` or `systemsettings` opening, the file manager showing the certificate, the real service started by the supervisor after `enable` on Linux (Go's tests prove the command, and the supervisor's own tests prove `phone-access`; the two were not run together), Orca.

## Next

1. Windows: the page on `agent-remote` and its firewall rule (one elevation); take `firewall` into its strict contract.
2. Decide the password gate and the Linux-only words above.
