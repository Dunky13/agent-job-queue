#!/bin/bash
# Build and test the Linux app on one distribution. Usage:
#   test-linux-app.sh native                 on this machine, which already has the packages
#   test-linux-app.sh debian:13|fedora:45|archlinux:latest   (each may carry @sha256:DIGEST)
# SCREENSHOTS=DIR also saves the fixture screenshots there. The host needs Go (the CI job installs it). A container installs its own GTK 4, libadwaita, Xvfb and Rust, then runs the checks as the
# checkout's owner, not as root.
set -euo pipefail
cd "$(dirname "$0")/.."

if [[ $# -ne 1 ]]; then
  printf 'Usage: %s native|debian:13|fedora:45|archlinux:latest\n' "$0" >&2
  exit 1
fi
image=$1
cache=${LINUX_APP_CACHE:-$PWD/.linux-app-cache}
# The Go backend test binary, built here with the host's Go for the host's architecture: it runs the same Main as
# agent-heavy and stands in for it in the acceptance tests (it alone takes a private HOME and state directory).
mkdir -p "$cache/bin"
CGO_ENABLED=0 GOOS=linux GOARCH=$(go env GOARCH) go test -p 2 -c -o "$cache/bin/backend.test" ./internal/backend
# The Mac's capture fixture, shifted so its elapsed times read as when the Mac screenshot was taken: the screenshots the
# parity evidence pairs with the Mac's main-window captures. SCREENSHOTS names where the PNGs go (CI uploads them).
go run -p 2 ./cmd/queue-tool shift-fixture --input docs/screenshots/native-fixture.json --output "$cache/bin/fixture.json"
# The same for Go's status of a Linux host (its meters, hogs and platform words), for the System captures.
go run -p 2 ./cmd/queue-tool shift-fixture --input native/tests/fixtures/status-linux.json --output "$cache/bin/fixture-linux.json"
# The same with the queue's limit at 2, the limit the recorded advice (native/tests/fixtures/learning-advice.json) is about, so the
# Queue page's advice hint shows in its capture. The queue's limit is the one `"legacyOccupied":false,"limit":N,` in the
# compact JSON the shift writes.
test "$(grep -o '"legacyOccupied":false,"limit":1,' "$cache/bin/fixture-linux.json" | wc -l)" -eq 1
sed 's/"legacyOccupied":false,"limit":1,/"legacyOccupied":false,"limit":2,/' "$cache/bin/fixture-linux.json" >"$cache/bin/fixture-linux-limit2.json"
screenshots=${SCREENSHOTS:-}
# Lints deny warnings only where the toolchain is the pinned one (linux/rust-toolchain.toml; the Debian 13 container installs
# it with rustup), so a newer clippy on Fedora or Arch cannot fail a build with no code change. The acceptance tests must run.
deny=
[[ $image == native || ${image%%@*} == debian:13 ]] && deny=1
if [[ $image == native ]]; then
  AGENT_QUEUE_SCREENSHOTS=$screenshots AGENT_QUEUE_TEST_BIN="$cache/bin" AGENT_QUEUE_DENY_WARNINGS=$deny AGENT_QUEUE_REQUIRE_APP=1 exec bash scripts/linux-app-checks.sh
fi
# The image may carry a digest (CI pins them); the part before it picks the package manager.
base=${image%%@*}
slug=${base//[:\/]/-}
case "$base" in debian:13|fedora:45|archlinux:latest) ;; *) printf 'Unsupported image: %s\n' "$image" >&2; exit 1 ;; esac

mkdir -p "$cache/cargo" "$cache/target-$slug"
# A container writes its screenshots through this mount; the files belong to the checkout's owner.
mkdir -p "${screenshots:-$cache/no-screenshots}"

# --init keeps the checks off PID 1. Package managers need root, so they run first; cargo and the
# GTK tests drop to the checkout's owner.
docker run --rm --init --tmpfs /tmp:size=768m,mode=1777,exec \
  -v "$PWD":/src \
  -v "$cache/cargo":/cargo \
  -v "$cache/bin":/heavybin:ro \
  -v "$cache/target-$slug":/target \
  -v "${screenshots:-$cache/no-screenshots}":/screenshots \
  -e HOST_UID="$(id -u)" -e HOST_GID="$(id -g)" -e AGENT_QUEUE_DENY_WARNINGS="$deny" -e SCREENSHOTS_DIR="${screenshots:+/screenshots}" \
  -w /src "$image" bash -euo pipefail -c '
    mkdir -p /target/apt/partial /target/dnf /target/pacman
    if command -v apt-get >/dev/null; then
      # Downloaded packages go to the bind-mounted target directory, not the small layer of the container.
      apt-get update -qq
      DEBIAN_FRONTEND=noninteractive apt-get -o Dir::Cache::archives=/target/apt install -y -qq --no-install-recommends \
        build-essential pkg-config libgtk-4-dev libadwaita-1-dev adwaita-icon-theme librsvg2-common xvfb x11-utils x11-xserver-utils xdotool dbus rustup ca-certificates util-linux procps
      # Debian 13 packages rustc 1.85.1, below the crate rust-version, so the pinned toolchain comes from rustup. The package is
      # rustup 1.27, which has no argument-less `rustup toolchain install` (1.28), so the channel is read here; cargo then picks
      # it up from rust-toolchain.toml in linux/. The toolchain lives in the cached /cargo.
      export RUSTUP_HOME=/cargo/rustup CARGO_HOME=/cargo
      rustup toolchain install "$(sed -En "s/^channel = .(.*)./\1/p" linux/rust-toolchain.toml)" --profile minimal --component clippy --component rustfmt --no-self-update
    elif command -v dnf >/dev/null; then
      dnf install -y -q --setopt=cachedir=/target/dnf gcc pkgconf-pkg-config gtk4-devel libadwaita-devel adwaita-icon-theme librsvg2 xorg-x11-server-Xvfb xdpyinfo xrandr xdotool dbus-daemon cargo rust rustfmt clippy ca-certificates util-linux shadow-utils procps-ng
    else
      pacman -Syu --noconfirm --needed --cachedir /target/pacman base-devel glib2-devel gtk4 libadwaita adwaita-icon-theme librsvg xorg-server-xvfb xorg-xdpyinfo xorg-xrandr xdotool dbus rust util-linux shadow procps-ng
    fi
    # What the distribution installed this run, so a package update that changes behaviour is visible in the log.
    echo "::group::Installed packages in $(. /etc/os-release; echo "$PRETTY_NAME")"
    if command -v rpm >/dev/null; then rpm -qa --qf "%{NAME} %{VERSION}-%{RELEASE}\n" | sort
    elif command -v dpkg-query >/dev/null; then dpkg-query -W -f="\${Package} \${Version}\n" | sort
    else pacman -Q | sort; fi
    echo "::endgroup::"
    {
      echo "rustc: $(rustc --version)"; echo "cargo: $(cargo --version)"
      echo "bash: $(bash --version | head -1)"; echo "coreutils: $(wc --version | head -1)"
    }
    groupadd -g "$HOST_GID" runner 2>/dev/null || true
    useradd -u "$HOST_UID" -g "$HOST_GID" -m -d /home/runner runner 2>/dev/null || true
    chown -R "$HOST_UID:$HOST_GID" /cargo /target
    exec setpriv --reuid="$HOST_UID" --regid="$HOST_GID" --init-groups env \
      HOME=/home/runner CARGO_HOME=/cargo RUSTUP_HOME=/cargo/rustup CARGO_TARGET_DIR=/target AGENT_QUEUE_TEST_BIN=/heavybin AGENT_QUEUE_SCREENSHOTS="${SCREENSHOTS_DIR:-}" AGENT_QUEUE_DENY_WARNINGS="$AGENT_QUEUE_DENY_WARNINGS" AGENT_QUEUE_REQUIRE_APP=1 CARGO_INCREMENTAL=0 \
      PATH=/usr/local/bin:/usr/bin:/bin bash scripts/linux-app-checks.sh
  '
