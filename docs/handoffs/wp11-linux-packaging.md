# WP11: Linux packaging

Implements the WP11 row of the [cross-platform desktop spec](../specs/cross-platform-desktop.md) under [ADR 0016](../adr/0016-linux-packaging-and-updates.md). Nothing is published: no signing key exists, nothing goes to Pages and nothing goes to the AUR.

## What changed

- **Binaries.** `scripts/build-linux.sh` builds `agent-heavy` and `agent-remote` with cgo (`CGO_ENABLED=1`, checked with `go version -m`) and the Rust app with `cargo build --release --locked -j 2` on a native Linux x86_64 runner. The CI job runs on Ubuntu 24.04, so the app is linked against libadwaita 1.5, the oldest supported. The build number is linked into the Go binaries and embedded in the app (`AGENT_QUEUE_BUILD`). The script lays the files out as one staged tree (`dist/linux/tree`) with the modes they must have, and archives it as `agent-queue-VERSION-BUILD-linux-x86_64.tar.gz`.
- **Packages.** `scripts/package-linux.sh` runs the pinned nFPM v2.49.2 release binary (`scripts/nfpm.sh`: downloaded once, SHA-256 checked, no Go toolchain needed because v2.49.2 requires Go 1.27.4 and go.mod pins 1.26) over that tree with `packaging/linux/nfpm.yaml`: `/usr/bin/{agent-queue,agent-heavy,agent-remote}`, the desktop file, hicolor icons (`packaging/linux/icons`, cut from `native/Resources/AppIcon.icns`), the AppStream metainfo and the licenses under `/usr/share/licenses/agent-queue`. Dependencies: deb `libgtk-4-1 (>= 4.14)`, `libadwaita-1-0 (>= 1.5)`; rpm `gtk4 >= 4.14`, `libadwaita >= 1.5`. There are no maintainer scripts: dpkg and rpm file triggers owned by the icon, desktop and AppStream tooling react to the files, and nothing touches a user's session. Upgrade and remove are the package manager's own. Package versions are `VERSION-BUILD` (deb `0.1.0-5`, rpm release `5`), so a newer build always upgrades.
- **Linux setup.** `agent-heavy setup` writes the paths record (already there) and now refuses while a lifetime lock (`queue-daemon.lock`, `resource-controller.lock`, `remote/supervisor.lock`) is held by a process outside the app's chain. The chain is `/usr/bin/agent-queue`, then `agent-heavy supervise`, then the helper, from the packaged files, checked by `installLinuxAppOwnsHolder` through the existing `managedHeldByApp` (now `installer.appOwnsHolder` picks the Linux chain). Holders come from `/proc/*/fd` (`internal/backend/setup_guard_linux.go`). After a package upgrade the running processes' links read ` (deleted)`, which the chain accepts for the recorded path only. `agent-heavy install` stays macOS only (ADR 0016 writes no wrappers on Linux).
- **App.** Before every start of `supervise` the app runs `agent-heavy setup next --json` and, when Go says `install`, `agent-heavy setup`, until Go says `none`. A `wait` or `ask` answer is shown as the startup failure with Retry, as on the Mac (`linux/src/setup.rs`, `supervisor.rs`).
- **Repositories.** `scripts/linux-repo.sh` builds the apt repository (`apt-ftparchive`, signed `InRelease` and `Release.gpg`, SHA-512) and the dnf repository (`rpmsign` with SHA-512, `createrepo_c`, signed `repomd.xml.asc`) from a key file named by `SIGNING_KEY_FILE`, plus the client files (`agent-queue.sources`, `agent-queue.repo`) and the public key. `.github/workflows/linux-repositories.yml` runs it by hand from a main CI run's packages and keeps the result as an artifact. `scripts/linux-repo.sh test-key` makes the throwaway key the tests use.
- **AUR.** `scripts/linux-aur.sh` fills `packaging/linux/PKGBUILD.in` from the tarball. The Arch job builds it with `makepkg`, writes `.SRCINFO` with `makepkg --printsrcinfo`, runs `namcap` (errors fail, warnings are shown) and uploads `PKGBUILD` and `.SRCINFO` as the `aur-agent-queue-bin` artifact. Nothing is pushed.

## Tests

- `linux-packages`: build, package builds N and N+1, `desktop-file-validate` and `appstreamcli validate --pedantic`.
- `linux-package-tests` (Ubuntu 24.04, Ubuntu 26.04, Debian 13, Fedora 45, Arch, AlmaLinux 10, all pinned by digest): install (dependencies resolved by the package manager, floors present, `agent-heavy` dynamically linked), launch under Xvfb as an unprivileged user (app, `supervise` child, queue answers, paths record written, `agent-heavy setup` accepts the real chain), upgrade to N+1 while the app runs (app and `supervise` survive, `supervise` runs `/usr/bin/agent-heavy (deleted)`, `setup` still accepts the chain), quit (every helper ends), remove (files gone, the user's paths record stays). N+1 is the same payload packaged under the next build number.
- `linux-repo-tests` (Ubuntu 24.04, Ubuntu 26.04, Debian 13 with apt; Fedora 45, AlmaLinux 10 with dnf): throwaway keys, generated per job. A good repository installs. apt refuses metadata with a bad signature, no signature and another key's signature, and a package altered after the metadata was signed. dnf refuses the same three metadata cases and packages signed by another key, unsigned and altered after signing, under metadata the good key signed.
- Go: `TestSetupGuardRefusesAnUnownedHolder` (Linux only, listed in `scripts/linux-required-tests.txt`). Rust: `setup` answer parsing and two manager tests (`setup_runs_before_supervise_when_go_says_install`, `a_setup_wait_is_the_failure_and_launches_nothing`).

What the evidence does and does not cover: apt authenticates packages through the signed `Release` hash chain, not a signature on each `.deb`. "Missing signature" for apt is therefore the unsigned metadata case, and "bad signature" for a package is a package whose bytes no longer match the signed hashes. dnf checks each rpm's own signature (`gpgcheck=1`) as well as the metadata (`repo_gpgcheck=1`). The upgrade tests do not rebuild the binaries for N+1, so the build-number mismatch path (restart gate) is WP13's.

## Owner actions (nothing below was done)

1. **Create the signing key** (RSA 4096, SHA-512; ADR 0016). On a trusted machine, no passphrase because the scripts read an unprotected key from a CI secret:
   ```sh
   export GNUPGHOME=$(mktemp -d)
   gpg --batch --pinentry-mode loopback --passphrase '' --quick-generate-key 'Agent Queue repository <ID-YOU-CHOOSE>' rsa4096 sign never
   gpg --batch --pinentry-mode loopback --passphrase '' --armor --export-secret-keys > repo-key.asc
   gpg --armor --export > agent-queue.asc
   ```
   Store the secret as the environment secret `LINUX_REPO_SIGNING_KEY` in a GitHub environment named `linux-repositories` (add required reviewers), then delete `repo-key.asc` and the temporary `GNUPGHOME`. Keep the public `agent-queue.asc`; it is also written next to the repositories on every run. Never paste the private key into chat or the repository.
2. **Pages.** Pages deploys from the GitHub Actions source (no branch). Serving `/apt`, `/rpm`, `/agent-queue.asc` and `/agent-queue.gpg` needs the delivery job to add the generated repositories to the site. Decide between that and a dedicated host before it is built. The site assembler in `internal/pages` currently refuses files over 8 MiB and more than 64 MiB in total, which a package and its previous release exceed, so those limits move with the decision (ADR 0016 sets the 1 GB budget and keeping the current and previous release). If you want a branch-based Pages source instead, say so: it changes the delivery job, not these scripts.
3. **Release assets.** The tarball, deb and rpm are CI artifacts of a main run, not release assets. Publishing them (and the AUR `source` URL, which points at the release asset of the build's tag) needs `scripts/distribution-publish.sh` and the artifact verification in `scripts/distribution-source.sh` to carry the Linux files. That is the next step after the key exists.
4. **AUR access.** Create an AUR account, add a dedicated SSH public key to it, register `agent-queue-bin` (`git clone ssh://aur@aur.archlinux.org/agent-queue-bin.git`, which creates the empty package), and store the private key as `AUR_SSH_PRIVATE_KEY` in the release environment. The release step then copies `PKGBUILD` and `.SRCINFO` from the `aur-agent-queue-bin` artifact, commits and pushes.

## Using the repositories once published

```sh
# apt
sudo install -d -m 0755 /etc/apt/keyrings
curl -fsSL https://dunky13.github.io/agent-job-queue/agent-queue.gpg | sudo tee /etc/apt/keyrings/agent-queue.gpg >/dev/null
curl -fsSL https://dunky13.github.io/agent-job-queue/apt/agent-queue.sources | sudo tee /etc/apt/sources.list.d/agent-queue.sources >/dev/null
sudo apt update && sudo apt install agent-queue
# dnf
sudo curl -fsSL -o /etc/yum.repos.d/agent-queue.repo https://dunky13.github.io/agent-job-queue/rpm/agent-queue.repo
sudo dnf install agent-queue
```

## Risks

- None of the container jobs ran locally (the Docker VM disk is full); CI is the first run. Expect to tune package names or messages per distribution.
- `namcap` may report errors on first run; the job fails on them by design.
- nFPM packs a tree given by absolute path or by variable with no files, so `nfpm.yaml` names `./tree` and the script runs it in the output directory.
- A pull request build has no release build number, so `build-linux.sh` numbers it by `GITHUB_RUN_NUMBER`; only main pushes carry the release number. Those builds are never published.
