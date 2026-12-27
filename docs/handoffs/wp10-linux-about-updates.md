# WP10, Linux: About and updates

Fifth of the WP10 pull requests for Linux (one per parity row group, [spec](../specs/cross-platform-desktop.md) section 4; after [Queue](wp10-linux-queue.md), [System](wp10-linux-system.md), [Scheduling](wp10-linux-scheduling.md) and [Agents](wp10-linux-agents.md)). It ports the Mac's About and updates page (`QueueUpdatesSettings`, `native/Updates/AgentUpdates.swift`) to GTK 4 and libadwaita as **notify only**: the page shows the installed version and build and says when a newer build exists; the package manager installs ([ADR 0016](../adr/0016-linux-packaging-and-updates.md)). Go decides (ADR 0014), so this PR adds one small Go command.

## What changed

- **`agent-heavy update-check [--json] [--installed]`** (`internal/backend/update_check.go`). Go reads the Mac's signed feed, `https://dunky13.github.io/agent-job-queue/appcast.xml`, and believes it only when the EdDSA signature Sparkle wrote into it verifies with the Mac's public key (`UpdatePublicKey`, kept equal to `packaging/sparkle/public-ed-key.txt` by `TestUpdatePublicKeyIsTheMacs`; the same test pins the feed address to the Mac's `SUFeedURL`). The feed's one item must name a build and a release link that agree. The state is `unchecked` (`--installed`: no network), `untracked` (a build with no number compares nothing and fetches nothing), `current` or `available` (a strictly larger build number; a feed that lags a build just installed is current). Every failure is exit 125 with the reason on standard error and no state, so the shell cannot take a guess for an answer.
- **Why not `latest.json`.** The first draft read it. It carries no signature, and the constraint was to verify authenticity the way the Mac does, which is the signed appcast. `internal/pages` has a test that the feed the Pages job renders and signs is accepted by this check, so the two cannot drift.
- **Linked version.** The Linux Go binaries are now linked with `buildinfo.version` as well as the build (`scripts/build-linux.sh`), so Go can say which release is installed. An unlinked binary says no version and the page shows "Unknown version".
- **The page** (`linux/src/updates.rs`, wired in `ui.rs`): an **About** group with **Version** ("0.1.0 · build 6", the Mac's display) and the Mac's note for a build with no number; an **Updates** group with the notice "Agent Queue 0.1.0 · build 7 is available. Update it with your package manager." and **Open the releases page** (the release page Go named, through `GtkUriLauncher`), or "Agent Queue is up to date.", a progress line, **Check for Updates…** and the switch **Check for updates automatically**; a failure line under them. An untracked build shows the Mac's reason and link, and the button and switch are off.
- **Notification.** A scheduled check that finds a build newer than any notified sends one `GNotification` through `GApplication` (id `update-available`); the same build never sends another, a later build does, and a check that finds the build current withdraws it. A button press sends nothing: the person is looking at the answer. In background mode the notification is the only surface.
- **Words.** `aboutPage` in `native/tests/fixtures/ui-copy.json` holds the Mac's literals (checked against the Swift source by `TestQueueCopyIsTheMacsWords`); `linux/tests/words.rs` pins the Rust constants to it.

## Privacy and network behaviour, against the Mac's

| | Mac (Sparkle) | Linux |
|---|---|---|
| Endpoint | `SUFeedURL`, `appcast.xml` on Pages | the same file |
| Authenticity | `SURequireSignedFeed`, EdDSA with `SUPublicEDKey` | Go verifies the same signature with the same key before believing a build |
| Sent | one GET; no system profile (`SUSendProfileInfo` unset); Sparkle's own User-Agent | one GET, no query or cookie; User-Agent `agent-heavy-update-check/<build>` |
| Consent | Sparkle asks once (`SUEnableAutomaticChecks` unset) | the switch is off until the person turns it on |
| Frequency | every 24 hours after consent, and on **Check for Updates…** | at most every 24 hours, attempt time kept, and on the button; opening the page reads no network |
| Installs | Sparkle downloads, verifies and installs | never; the package manager does |

The last-attempt time, the switch and the newest notified build are kept in `$XDG_STATE_HOME/agent-queue/updates.json` (directory 0700, file 0600, written through a temporary file and a rename). A missing, unreadable or unrecognised file means checks off. Documented for users in [updates](../updates.md#linux).

## Decisions for the owner

- **Words only this platform has (pending owner review).** The Mac's Sparkle says these in its own dialogs, so they are not in the Mac's source or in `ui-copy.json`: "Agent Queue {} is available. Update it with your package manager." (ADR 0016's sentence), the notification body "Update it with your package manager.", "Agent Queue is up to date.", "Checking for updates…", "Reading the version…", "Could not check for updates. {}", "Check for updates automatically", its explanation, "Could not save this choice. {}" and "The update check returned an answer this app does not understand." `linux/tests/words.rs` pins them.
- **Consent.** ADR 0016 reads as an automatic check with no consent step; the Mac asks first. This port asks first (the switch is off), because the brief was to match the Mac's privacy. The cost: a person who never opens the page gets no notification. Alternatives: default on with the switch to turn it off, or a one-time prompt. Not decided here.
- **Notification of a build whose Linux packages are not published yet.** The feed is the Mac's, so a build can be announced before the deb, rpm and AUR packages carry it. WP13 owns the Linux release flow; until then the notice may precede the package.

## Tests

- Go (`internal/backend/update_check_test.go`): the key and feed address are the Mac's; a feed is trusted only when signed (another key, no key, unsigned, a tampered build or link, a wrong length, an oversize feed and trailing bytes are refused; so are signed feeds with two items, none, a build of zero or text, a link of another build or host); the decision by build number (older, equal, newer than the feed, untracked, installed only, a bad feed); one real TLS request (a plain GET with no query or cookie and the User-Agent, a 404, an oversize body, a plain `http` address refused); and `TestUpdateCheckContractGolden`, which writes and checks `update-check-{available,current,installed,untracked}-linux.json` from Go's own answers (regenerate with `go test -p 2 ./internal/backend -run '^TestUpdateCheckContractGolden$' -update`). `internal/pages` checks the published feed against this check; `internal/tooling` checks `aboutPage`.
- Rust unit tests (`linux/src/updates.rs`): strict parse and state-fits-fields, the Mac's display, when a check is due (a clock set back too), one notification per build, and the preference file (modes, restart, fail closed).
- `linux/tests/{client,contract,words}.rs`: the argv, Go's refusal in its words, the fixtures, the shared words.
- `linux/tests/gtk.rs` step 19 (`linux/tests/gtk/updates.rs`): the page in the Mac's order and words for each fixture; the announcement made once and not repeated on a redraw; the release link reaching the desktop with Go's address; and, through a controller stand-in, opening the page runs only `update-check --installed --json`, the button runs one check (a second press while it runs is ignored), the scheduled check sends one notification, the same build never again, a current build withdraws, an unreadable feed is told in Go's words and announced once and not retried until tomorrow, and a preference that cannot be saved is told and not made. The step counts GLib criticals and fails on any. Announcements go through `system::announce` only, via `Notice`, with its test-context guard.
- Captures (`scripts/linux-app-checks.sh`, uploaded by the `linux-app` jobs): `linux-updates-{available,current,installed,untracked}-*` and the "before" placeholder `linux-updates-before-*`, light and dark.

## Not done and not verified

- NOT PERFORMED: a real fetch of the live feed over the network (the tests use a local TLS server and Go's fixtures), a real notification on GNOME or KDE, a real package upgrade followed by the check, Orca, and a run on a machine with a linked release build (the unit tests use test binaries, which have no build number).
- The tray's update-available and update-waiting lines, **Restart to finish the update** and the gate run are WP13.
- No Mac pair for the captures: the Mac has no committed About and updates capture.
- `update-check` refuses on macOS and Windows (exit 125): those builds update themselves, and Windows has its own feed and key (ADR 0015).

## Next

1. WP13: the tray lines and Restart to finish the update on Linux; decide the consent default and when the Linux packages are published against the feed.
2. Windows: the page on NetSparkle core and its own feed (ADR 0015); this command is not its source.
