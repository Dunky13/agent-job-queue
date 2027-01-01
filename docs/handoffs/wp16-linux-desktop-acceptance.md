# WP16: the Linux app in real desktop sessions, and the accessibility pass

PR: the one that adds this file. Spec: [cross-platform desktop](../specs/cross-platform-desktop.md) 4.1 (its manual checklist, every row NOT PERFORMED until now), the Accessibility, Status icon, Notifications and Packaging rows, WP15 and WP16. ADRs: [0013](../adr/0013-native-desktop-app-per-platform.md) (D2, the tray and background mode), [0016](../adr/0016-linux-packaging-and-updates.md). Earlier "not verified" lists: the `wp10-linux-*` handoffs and [WP9](wp9-linux-app-scaffold.md).

## What this proves, and what it does not

The app was built from source in containers on an Apple Silicon Mac (arm64; no emulation, so not the x86_64 packages), installed through the package layout (`scripts/build-linux.sh`'s tree: desktop file, hicolor icons, metainfo, binaries under `/usr/bin`) and run in real compositors with their own D-Bus session, portals, AT-SPI and notification daemon. Input went through the compositor (Mutter's RemoteDesktop service, xdotool on X11); pictures are the compositor's own (GNOME Shell's Screenshot service, Spectacle, ImageMagick's `import`); the accessibility tree is AT-SPI's, and Orca 46 ran with its debug log.

It does not prove what needs a person at a real screen: GPU rendering (the sessions use software GL), the feel of a real pointer and keyboard, real audio (Orca's speech was read from its log, not heard), a login through GDM or SDDM (the session start is the scripts' and the autostart phase is `dex`, not `gnome-session`), a tray icon's look on a real panel theme other than the one each session draws, and any desktop other than those listed. A click on the KDE tray is the host's `Activate` call, not a pointer press (KWin has no headless input).

## Sessions

| Session | Distribution and arch | Versions | What runs |
|---|---|---|---|
| GNOME with the AppIndicator extension | Ubuntu 24.04 arm64 | GNOME Shell 46.0, Mutter 46.2, GTK 4.14.5, libadwaita 1.5.0 (the floor), Orca 46 | `gnome-shell --headless --wayland --virtual-monitor 1280x800` with `ubuntu-appindicators@ubuntu.com` |
| Stock GNOME (no tray host) | Ubuntu 24.04, and Fedora 45 arm64 | as above; Fedora: GNOME Shell 51.2, GTK 4.24.2, libadwaita 1.10.0 | the same, no extension |
| X11 | Ubuntu 24.04 | Xvfb and Openbox 3.6 | the X11 backend of GTK |
| KDE Plasma | Fedora 45 arm64 | Plasma 6.8 | `kwin_wayland --virtual` and `plasmashell` |

The session user is the image's uid 1000; the session bus starts with the desktop's variables (the portals pick their backend by them); `/run/systemd/seats` is removed and a bare system bus is started (without them GNOME Shell dies at startup). `scripts/linux-desktop/README.md` lists what was found the hard way.

## Results, by check and session

`P` performed and as expected, `F` performed and found a defect (fixed in this PR unless said), `NP` not performed, with why. Evidence is in the CI artifact `linux-desktop-session` (its pictures) and the local folder named in the PR; pictures are never in Git.

| Check | GNOME + AppIndicator (Ubuntu 24.04) | Stock GNOME (Ubuntu 24.04, Fedora 45) | X11 (Openbox) | KDE Plasma |
|---|---|---|---|---|
| Starts from its desktop file with the right name and icon | P: the window tracker says "Agent Queue", `io.went.AgentQueue.desktop`, icon `io.went.AgentQueue` | P on both | F: `WM_CLASS` was `agent-queue` and the desktop file had no `StartupWMClass`; fixed | KDE_TBD |
| A second launch brings the window forward | P: through the shell's launcher (an activation token) the window is focused even with another app focused; from a terminal (no token) GNOME shows "Agent Queue is ready" and the window asks for attention, which is GNOME's own rule | Ubuntu P | P: Openbox raises and focuses it | KDE_TBD |
| Start at login | P: the switch writes `~/.config/autostart/io.went.AgentQueue.desktop` (`Exec=/usr/bin/agent-queue --background`, `TryExec`); in the next session `dex` starts it: no window and one notification that it runs in the background; the launcher then opens the window. `gnome-session` itself was not run | NP | NP | NP |
| Tray icon appears | P: `org.kde.StatusNotifierItem`, registered with the extension's watcher | P: no icon and no watcher (background mode) | n.a. (no host) | KDE_TBD |
| The mark follows the state | P: `IconName` is `agent-queue-idle`, `-running`, `-draining`, `-paused` (and `Status` `NeedsAttention` for attention) as jobs start, drain and pause, and the top bar shows them | n.a. | n.a. | KDE_TBD |
| Primary click opens the window | F (platform): the AppIndicator extension opens the menu on a primary click; "Open window" in it opens the window, focused. Nothing to fix; the spec's wording is KDE's | n.a. | n.a. | KDE_TBD |
| Menu items | P: the status line, the top jobs, Open window, Settings…, the quit explanation and Quit; Open window opens the window focused; Quit ends the app and leaves the job | n.a. | n.a. | KDE_TBD |
| Closing the window keeps the app running | P | P | P | KDE_TBD |
| A failed job sends a notification; clicking it opens the app | n.a. (the tray is the signal) | P on both: one notification from "Agent Queue" (the job's title, "Failed (exit 7)"); clicking opens the Queue page with that job's detail, the window focused | NP: there is no notification service in a bare Openbox session; the Permissions page says so | n.a. |
| Jobs from a terminal show up, pause, resume, cancel | P: `agent-heavy run` from a terminal appears in the window; Pause (pointer), Resume (AT-SPI), `pause-job` and `resume-job` from the terminal agree; Cancel asks and ends the job (exit 130, no process left) | NP | NP | NP |
| Quit from the tray leaves running jobs alone | P: the app, `supervise` and the daemon end; the `sleep` job keeps running | NP | NP | KDE_TBD |
| Every page, light and dark, narrow and wide | P: 12 views per appearance (sheets `ulight`, `udark`) | P on Fedora (sheets `flight`, `fdark`) | NP | KDE_TBD |
| High contrast | P with `ADW_DEBUG_HIGH_CONTRAST` (Ubuntu 24.04's portal has no Settings interface in the container; the library's own switch stands in) | P on Fedora: the portal's contrast (`fhc`) | NP | NP |
| Text scaling 1.5 and 2 | F: see defect 3; P after the fix | P on Fedora | NP | NP |
| The system accent is followed (libadwaita 1.6 and later) | n.a. (1.5 has none) | P on Fedora (libadwaita 1.10): the accent set to pink through the desktop's setting recolors the meters and the switches while the window is open; the scheme follows the setting too | NP | NP |
| AT-SPI: every control has a name, a role and a state | F: see defect 2; P after the fix (`atspi.py audit`: 0 problems, also in CI) | P on Fedora | NP | KDE_TBD |
| Keyboard only, every page | F: see defects 4 and 6 | NP | NP | NP |
| Orca (debug log) | P, see below | NP | NP | NP |
| Reduced motion | NP as observed; by construction (below) | NP | NP | NP |
| A window that opens by itself (setup) and its focus | P: with an unsafe paths record the setup window opens by itself and has focus on Wayland (the main window opens behind it) | NP | NP | NP |
| The GTK critical when a window narrows twice on libadwaita 1.5 | not reproduced, see below | | | |

### Orca, what it would speak (debug log `SPEECH OUTPUT`)

- **A finished job's row:** "sleep for the desktop check, Succeeded, ran 10m, finished 4:02 AM, sleep for the desktop check, checks, Unknown project. not selected. Show details and output for job #0." Its buttons: "Open the log of job 0 push button." The row's title is spoken twice when a tag repeats it, and every row says "not selected" (GTK's list item).
- **A switch:** "Open Agent Queue at login not checked. not selected. Agent Queue starts its queue, resource scheduler and phone access while it runs, so jobs wait until it opens."
- **Each page change** speaks the new page's name and then "Latest 64 KB", a label of the closed job detail: the closed pane is still in the accessibility tree (see the list below).
- **A meter** (Memory and CPU) is a group named with its words ("Memory 1.56 GiB free") that is not focusable, so Orca speaks it only when a person reviews the page; its progress bar carries the value for review. Not walked with Orca.
- **An error and a changed result:** a job that fails while the window is open is not spoken at all (no announcement for a row that changes); the app announces errors and saved changes on the Scheduling, Agents, Learning and updates pages through GTK's announce, which GTK 4.14's AT-SPI backend sends as an `announcement` event that Orca 46 handles. Not triggered in the run.

## Defects found and fixed, each with a test that fails without the fix

1. **Learning group rows drew their chips over the next row's text.** The chips' flow box had `halign` start; its natural width is its widest child's, so it got that width and wrapped every chip onto a line of its own while its height had been measured for one line. It reproduced under Xvfb too. Test: `tests/gtk/learning.rs` asserts every flow box is as high as its width asks.
2. **Screen readers got "Cancel" and "Pause" for every row, and the drop-downs were named by their current choice.** A GtkButton, toggle, link button, drop-down or Adwaita row with a label is labelled by it through a `labelled-by` relation, which outranks the label property (GTK 4.14 on Ubuntu 24.04; the same widgets on newer GTK were not compared). `AccessibleName::accessible_name` clears the relation before it sets the name; its 36 callers use it. Tests: the harness fails for a labelled button or a drop-down with both a label property and the relation, and the desktop check (`atspi.py audit`) fails for two controls named alike.
3. **At text scale 1.5 and 2 the pages were cut off at the right edge, and the System page was cut off even at 360 px and the default text size.** The window's least width stayed 360 px while the pages needed 360 sp; it is 360 px times the text scale now (window, Queue page, setup window). The meters' headroom words, the swap brake's state and each app's numbers under "Using the most" wrap. Test: step 26 of the GTK harness puts every page, filled from the Mac's capture fixture and Go's recorded answers, in the narrowest window at scale 1, 1.5 and 2 and fails for a label or button past the window's right edge, naming what cannot be narrower.
4. **Tab went into six controls of the closed job detail.** libadwaita 1.5 keeps a closed overlay pane in the focus chain (the page behind an open pane was already inert). The pane is inert while it is closed, for the Queue's job detail and Learning's group pane. Test: Tab and Shift+Tab through the Queue page never put focus in the pane and never leave it nowhere.
5. **The empty list under "Using the most" was squeezed to half its icon, with its words gone**, on every machine that has room (the common state), on libadwaita 1.5: a status page's scroller reports a least height of about 54 px and a page taller than the window gives each child its least. Test: a reading with no hogs has the empty list as high as it needs.
6. **Ask agent ran past the window's edge in a narrow window** (its suggestion's words, with a long command in them, could not wrap). The shared label helper now breaks inside a word that is longer than the line. Test: with the suggestions showing, nothing of the dialog is past the edge of a 440 px window.
7. **On X11 the window was nobody's launcher's**: the desktop file had no `StartupWMClass`. It has it now. Test: the desktop file's `StartupWMClass` is the package name GTK uses as the class.
8. **The phone access switch's state word ("Available over HTTPS on your home LAN") did not wrap** and pushed the page past a 360 px window on the runners' fonts.
9. **The Queue page's Memory bar had no fill in high contrast**: the window drops its light and dark classes there, and the bar's default fill was `currentColor`, which on a progress node is the accent's foreground (white on a white track). Seen on Fedora 45 with the contrast setting on (and in the Ubuntu sheet). Test: the bars' default rule is not `currentColor` (a source-level guard; the picture is the evidence).
10. **A row's buttons lost their names after a narrow and back** (found by the review below): the buttons swap between icons and words as the page crosses 560 px, and setting the label again puts back the relation that names the button by it. The names are set again whenever a button's face changes, and the labelled-actions breakpoint is in sp so the icons still come at larger text. Test: after the compact round trip no button has both a label property and the relation.

The review of the branch (an independent reader of the diff, with no shared context) also asked for: a pane made focusable before it opens (libadwaita 1.7 and later move focus into an opening pane before the notification that made it focusable), the text-scale handlers holding their widget weakly, step 26 asserting the exact window width and waiting on it, and a test of Learning's pane open and closed. All four are in. It could not confirm, and nothing here confirms either: that `accessible_name` on every poll (phone, agents, permissions) does not make GTK 4.14's AT-SPI backend emit a name-changed event each time (the calls were there before; the relation reset is new), and whether the status pages on the Queue and Learning pages, which fill their page, have the System page's least-height problem (they show fine in the sheets).

## Found and not fixed

Product or design decisions, and things not root-caused: these go on the owner's list.

- **The closed job detail is still read by Orca** ("Latest 64 KB" at every page change): it stays in the accessibility tree while the pane is closed. `AccessibleState::Hidden` is not honored by GTK 4.14's AT-SPI backend. Hiding it needs the pane not shown after its slide-out, which libadwaita 1.5 does not let an app observe; a fix needs a decision on how (for example hiding the pane's content while no job is selected, and accepting that the slide shows an empty pane).
- **Tab on the Queue page stalled in the real session at two boundaries** (after "Drain queue" going forward, and from the top of the Finished list going backward): no focus change and no focus ring. The GTK harness (Xvfb) walks the same page in both directions without losing focus in 80 stops, so this may be the input rig (a new RemoteDesktop session per key) and was not root-caused. The keyboard walks of the other pages, the sidebar and the header were clean.
- **A job that fails while the window is open is not announced** to a screen reader (the row changes and nothing is spoken). Whether it should be is a product decision.
- **Every job row is read "not selected"** (GTK exposes the list item as selectable). Noise, not a wrong name.
- **The Permissions page says Background mode is "Notifications only" when no notification service is running** (no tray and no notifications: nothing shows a failure). The word and its description should say "Nothing" or "Window only" there.
- **A sidebar row is a tab stop, and focus selects the page**: Tab through the sidebar switches pages nine times. GNOME's own sidebars are one stop with arrow keys.
- **The Ask agent dialog is wider than the window at text scale 2 and 360 px** (its content width is fixed at 680 px).
- **The closed-window tooltip lingers**: a tooltip shown over a row stayed on screen while the tray menu was open.
- **A killed queue marks its running job "Succeeded, exit 0"** when the whole user's processes are ended at once (seen once when a session was stopped); not reproduced on purpose, it belongs to the queue's recovery, not the desktop app.

## The GTK critical when a window narrows twice on libadwaita 1.5

Not reproduced in a real session: the app (Learning page, a group open) was resized narrow, wide, narrow, wide, narrow, wide, narrow through the compositor on GNOME 46 with real AT-SPI and logged nothing. The harness's warnings (`gtk_widget_size_allocate(): attempt to allocate GtkBox with width -36`, 5 per run on Xvfb) are the 18 px margins of the job detail or a dialog page allocated no width while the split view collapses; they are not counted before the Learning step, as before. The `gtk_at_context_set_accessible_role` critical in the WP10 Learning handoff was not seen either; it may need the harness's test accessibility backend.

## Reduced motion

The app starts no animation of its own except `GtkSpinner`, and libadwaita's transitions; both follow `gtk-enable-animations`. On Fedora the portal reports `reduced-motion`. Not observed with the setting on.

## What CI runs, and its cost

Job `linux-desktop` (feeds `ci-required`): builds the Ubuntu 24.04 image (pinned by digest, about 100 s), builds the app in it (2 to 8 minutes, cached by `Cargo.lock`) and runs `scripts/linux-desktop/checks.sh` in GNOME Shell 46 with the AppIndicator extension: GNOME knows the window as the app of its desktop file, the tray has the mark and the menu, AT-SPI shows every control named and none named like another. Every wait is a condition with a bound. It runs beside the other Linux jobs; it adds one runner for about 8 to 12 minutes cold and 4 to 6 warm, and nothing to the others' wall time. The GTK harness got two steps and the new assertions (26 steps, about 20 s more).

What stays a script for a person (`scripts/linux-desktop.sh`, [README](../../scripts/linux-desktop/README.md)): the KDE and X11 sessions, stock GNOME's notification, Orca, the appearance matrix and the keyboard walk, because they need the queue, more memory than a runner should spend, or input that is not stable enough to assert.

## Not verified

- Anything on x86_64 (the packages), a real GPU, a login manager, real hardware input, audible speech.
- KDE Plasma's tray on a real panel, and Plasma's own taskbar entry for the app (photographed, not asserted).
- The other desktops (XFCE, Cinnamon, MATE, COSMIC, Budgie) and the tray hosts of other panels.
- Windows and macOS: untouched.
