# Install, upgrade and remove

## Drag and drop

1. Use macOS 15 or later on an Apple Silicon or Intel Mac.
2. Download `Agent-Queue-<version>-universal.dmg` (or the ZIP) from the [homepage](https://dunky13.github.io/agent-job-queue/) or the [Releases](https://github.com/Dunky13/agent-job-queue/releases) page.
3. Open the DMG and drag **Agent Queue** onto **Applications**. To install for your account only, drop it in `~/Applications` instead.
4. Open Agent Queue from Applications. It sets itself up silently and appears in the menu bar.

The app is self-contained: the menu app, the `agent-heavy` and `agent-remote` command-line tools, the queue daemon, the resource controller and the HTTPS runtime all live inside `Agent Queue.app`. There is no installer and nothing is copied out of the bundle. On first launch the app creates its private data directories and adds `agent-heavy` and `agent-remote` wrappers to `~/.local/bin`. On every launch it then runs the queue itself: it starts and supervises the queue daemon, the resource controller and, when phone access is on, the phone-access service as its own child processes. Only the app's login item (open at login) is registered with macOS Service Management. Xcode, Go, Python, Pueue and Caddy are not required, and setup never uses `sudo`.

Opening the app immediately adds its menu-bar icon, which shows "Starting…" while setup finishes in the background and the queue comes up, on both first launch and upgrades. There is no setup wizard or progress window. Setup wording, diagnostics and **Retry** appear in the menu only if something actually fails. macOS may show a "Background Items Added" notification for the login item; approving it in **System Settings > General > Login Items** only decides whether Agent Queue opens at login and never delays the queue. Setup also unregisters any queue, resource or phone-access background services that older versions registered with macOS, including ones stuck waiting for approval. Only the explicit `--setup` diagnostic mode opens a recovery window.

To upgrade, choose **Check for Updates…** in the About window and let Sparkle install the new version (it drains the queue before the relaunch and releases the drain afterwards), or quit Agent Queue, drag the new version over the old one and choose **Replace**, then open it. Queue history, settings, credentials and certificates are kept. Running jobs keep going after you quit. A terminal attached to a job through `agent-heavy run` keeps retrying for about two minutes while the daemon is away. A quit, drag and reopen usually takes longer, so it then exits with status 125 ("may still be running", for jobs that are running or queued), unless the queue store shows that the job finished, in which case it reports the job's own exit status. Run `agent-heavy drain` first and the caller waits through the whole restart instead (see [Drain the queue](drain.md)). The new version records each running job's outcome and replays nothing. If jobs were running, its queue starts paused. Unlike a pause you choose, this pause never passes commands through (see [Queue heavy commands](usage.md#queue-heavy-commands)): new commands are queued, and queued jobs, with or without a caller attached, run after `agent-heavy resume` or `agent-heavy undrain`. If a queue daemon from an older version is still running, setup waits for its running and queued jobs to finish before replacing it. See [upgrade recovery](upgrade-recovery.md).

If you move the app between `/Applications` and `~/Applications`, delete or replace the old copy first. Setup refuses to adopt a second copy while the recorded one still exists.

To remove Agent Queue, finish queued and running jobs, then run this command and move the app to the Trash. It checks that the queue is drained, then quits the app, which stops its queue processes, and removes its login item. If jobs are still active it refuses and leaves the app running. If it refuses after quitting the app, open Agent Queue, then run the command again. If it cannot verify the login item, which can happen after an update that was never opened or a reset of macOS background items, quit the app, run `agent-heavy install --app-bundle "/Applications/Agent Queue.app"` to register the item again, then run the command again.

```sh
agent-heavy install --app-bundle "/Applications/Agent Queue.app" --unregister-services
```

Use the app's actual location if it differs. Private data under `~/.local/share/agent-heavy`, `~/.local/state/agent-heavy` and `~/.config/agent-heavy` is preserved. That includes a drain: if you ran `agent-heavy drain`, run `agent-heavy undrain` before you remove the app (or after a reinstall; it removes a stale drain file even without a daemon). Otherwise the preserved `drain.json` keeps new `agent-heavy run` calls waiting until it expires.

## Homebrew

Homebrew is no longer a supported install route and the cask is not updated. Install from the homepage, the DMG or the release page. If you installed with Homebrew earlier, nothing is required: the app keeps working and updates itself. Optionally run `brew untap dunky13/agent-job-queue`. Do not run `brew uninstall`, which deletes the app. See [Verified delivery through GitHub Pages](pages-delivery.md).

## Signing, Gatekeeper and endpoint security

Releases from the distribution workflow are Developer ID signed, notarized and stapled (app and DMG). Quarantine is never removed. Because the app runs only helpers that ship inside the signed app, as its own child processes, and registers only its own login item, endpoint security tools see a notarized app from Applications. Updates are the exception: Sparkle's `Autoupdate` helper, signed by the same team and bundled in the app, replaces the app in place when you accept an update. See [Apple signing and notarization](apple-signing.md) for verification details.

If macOS blocks a downloaded build you trust, open **System Settings > Privacy & Security**, choose **Open Anyway** next to **Agent Queue**, and confirm. Do not clear quarantine to work around a failed verification of a release advertised as notarized. See [Apple's opening instructions](https://support.apple.com/102445).

## Remove a pre-Go install

The Python and Pueue versions of Agent Queue cannot be upgraded. When this version finds one, setup stops with **Remove the old install, then reinstall** and changes nothing. It recognizes one by `~/.local/share/agent-heavy/agent_heavy.py`, saved Pueue state under `~/.local/state/agent-heavy/pueue/` or a `pueued` launch agent, in an account with no Agent Queue database or installation record. Installs from any Go build upgrade as usual, including those that moved a queue off Pueue earlier.

1. Let queued and running jobs finish, or cancel them. Stopping the old services ends running jobs. To list them: `pueue --config ~/.config/agent-heavy/pueue.yml status`.
2. Quit Agent Queue. In Terminal, stop the old services and remove their definitions:

   ```sh
   for label in io.went.agent-resources io.went.agent-heavy io.went.agent-remote io.went.agent-queue; do
     launchctl bootout "gui/$(id -u)/$label" 2>/dev/null
     rm -f "$HOME/Library/LaunchAgents/$label.plist"
   done
   ```

3. Move the old data aside and remove the old command wrappers. Nothing is deleted from the data folders, which hold job history, phone access settings and certificates. A folder that already has a `.pre-go` copy stays where it is:

   ```sh
   for folder in "$HOME/.local/share/agent-heavy" "$HOME/.local/state/agent-heavy" "$HOME/.config/agent-heavy"; do
     if [ -e "$folder" ] && [ ! -e "$folder.pre-go" ]; then mv "$folder" "$folder.pre-go"; fi
   done
   rm -f "$HOME/.local/bin/agent-heavy" "$HOME/.local/bin/agent-remote"
   ```

4. Move any old **Agent Queue** app in `/Applications` or `~/Applications` to the Trash.
5. Download the DMG, drag **Agent Queue** onto **Applications** and open it. Set up phone access and [agent integration](agents.md) again.

The new app does not read the `.pre-go` folders. Delete them once you no longer need them. Pueue, Python, uv and Caddy are no longer used by Agent Queue; keep or uninstall them as you like.

## Upgrading from the installer

Earlier releases shipped `Agent Job Queue Installer.app`, which installed `~/Applications/Agent Queue.app` and ran the services from that copy. That location stays recorded as the managed one, and setup refuses a new copy placed anywhere else (for example `/Applications` from the new DMG) while the recorded copy exists. Either:

- Quit Agent Queue, drag the new app over `~/Applications/Agent Queue.app` and choose **Replace**, then open it; or
- Stop the old services, move the old app to the Trash, then open the new app wherever you installed it:

  ```sh
  ~/.local/bin/agent-heavy install --app-bundle "$HOME/Applications/Agent Queue.app" --unregister-services
  ```

Users who installed the installer cask must use the second route: the old cask left `~/Applications/Agent Queue.app` in place, so run the command above, move that app to the Trash, then install the new app from the DMG and open it from Applications. Queue history, settings, credentials and certificates are kept. If jobs are queued or running, finish them first or see [upgrade recovery](upgrade-recovery.md).

## Version and updates

Choose **About and updates** from the queue's gear menu to see the running app and installed controller versions. **Check for Updates…** asks Sparkle to find, verify and install a published build in place; Sparkle asks once whether to check automatically. Before the relaunch the app drains the queue and releases only its own drain afterwards. Untracked and test-hook builds never check. `agent-heavy version` reports the installed version. Builds older than build 340 cannot update in place; install the DMG once instead (see [Installed version and updates](updates.md)). Details are in [Installed version and updates](updates.md).
