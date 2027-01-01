#!/bin/bash
# Inside the container (scripts/test-linux-package.sh): install, launch, upgrade and remove the real package,
# as its package manager does, with the app running as an unprivileged user under a virtual display.
# Usage: test-linux-package-inner.sh deb|rpm|arch      Mounted: /src (this checkout) and /dist (the build output)
set -euo pipefail
kind=$1
build=$(sed -n 's/^BUILD=//p' /dist/build.env)
version=$(sed -n 's/^VERSION=//p' /dist/build.env)
next=$((build + 1))
user=tester
headless=xvfb
licenses=/usr/share/licenses/agent-queue
home=/home/$user
# The longest any one package-manager command may take, and how long dnf and apt wait on a stalled download before they give up on it.
pm_limit=600
apt_bound=(-o Acquire::http::Timeout=30 -o Acquire::https::Timeout=30 -o Acquire::Retries=2)
dnf_bound=(--setopt=timeout=30 --setopt=retries=2)
step() { printf '\n== %s\n' "$*"; }
fail() { printf 'FAILED: %s\n' "$*" >&2; diagnostics; exit 1; }
diagnostics() {
  pgrep -a -f 'agent-(queue|heavy|remote)|Xvfb' >&2 || true
  tail -n 40 /tmp/app.log >&2 2>/dev/null || true
  tail -n 20 /tmp/weston.log >&2 2>/dev/null || true
  tail -q -n 20 /tmp/pm-*.log >&2 2>/dev/null || true
}
# shellcheck source=scripts/package-manager-bound.sh
source /src/scripts/package-manager-bound.sh
as_user() { runuser -u "$user" -- env HOME="$home" "$@"; }
# Polls a condition until the deadline: a slow machine waits longer, a broken one fails with what was seen.
until_true() {
  local what=$1 seconds=$2 end=$((SECONDS + $2))
  shift 2
  until "$@"; do
    ((SECONDS < end)) || fail "gave up after ${seconds}s waiting for $what"
    sleep 0.2
  done
}

step "Runtime packages for ${kind}"
case $kind in
  deb)
    export DEBIAN_FRONTEND=noninteractive
    pm 'apt-get update' "$pm_limit" apt-get "${apt_bound[@]}" update -qq
    pm 'installing the runtime packages' "$pm_limit" apt-get "${apt_bound[@]}" install -y -qq --no-install-recommends xvfb xauth dbus procps util-linux ca-certificates ;;
  rpm)
    # EL10 dropped the Xorg server: no Xvfb in BaseOS, AppStream, CRB or EPEL 10. EPEL 10 ships weston, whose
    # headless backend is the virtual display there, with the app on the Wayland backend.
    # shellcheck disable=SC1091
    . /etc/os-release
    if [[ ${PLATFORM_ID:-} == platform:el10 ]]; then
      headless=weston
      pm 'installing epel-release' "$pm_limit" dnf "${dnf_bound[@]}" install -y -q epel-release
      pm 'installing the runtime packages' "$pm_limit" dnf "${dnf_bound[@]}" install -y -q weston dbus-daemon procps-ng util-linux shadow-utils
    else
      pm 'installing the runtime packages' "$pm_limit" dnf "${dnf_bound[@]}" install -y -q xorg-x11-server-Xvfb xauth dbus-daemon procps-ng util-linux shadow-utils
    fi ;;
  arch)
    pm 'installing the runtime packages' "$pm_limit" pacman -Syu --noconfirm --needed base-devel namcap xorg-server-xvfb xorg-xauth dbus procps-ng util-linux shadow ;;
esac
licensefile=$licenses/LICENSE
[[ $kind != arch ]] || { licenses=/usr/share/licenses/agent-queue-bin; licensefile=$licenses/LICENSE; }
# Debian policy's copyright file lives in the package's doc directory.
[[ $kind != deb ]] || { licenses=/usr/share/doc/agent-queue; licensefile=$licenses/copyright; }
useradd -m -d "$home" -s /bin/bash "$user"
uid=$(id -u "$user")
# The daemon socket is at the fixed per-user path (ADR 0016); a login session has it, so the test makes it.
install -d -m 0700 -o "$user" "/run/user/$uid"

# The one file a glob names; a pull request build's version differs from a release's, so names are not rebuilt here.
only() { [[ $# -eq 1 && -e $1 ]] || fail "expected exactly one package, got: $*"; printf '%s\n' "$1"; }
package() { # install or upgrade to build $1; the next build is in packages-next
  local dir=/dist/packages
  [[ $1 == "$build" ]] || dir=/dist/packages-next
  case $kind in
    deb) pm "installing build $1 (deb)" "$pm_limit" apt-get "${apt_bound[@]}" install -y -qq --no-install-recommends "$(only "$dir"/agent-queue_*.deb)" ;;
    rpm) pm "installing build $1 (rpm)" "$pm_limit" dnf "${dnf_bound[@]}" install -y -q "$(only "$dir"/agent-queue-*.rpm)" ;;
    arch) pm "installing build $1 (pacman)" "$pm_limit" pacman -U --noconfirm "/build/$1/agent-queue-bin-${version}-$1-x86_64.pkg.tar.zst" ;;
  esac
}

if [[ $kind == arch ]]; then
  step 'The AUR package: PKGBUILD, makepkg, .SRCINFO and namcap'
  for n in "$build" "$next"; do
    mkdir -p "/build/$n"
    # The same payload under the next build's name stands for the next release.
    cp "/dist/agent-queue-$version-$build-linux-x86_64.tar.gz" "/build/$n/agent-queue-$version-$n-linux-x86_64.tar.gz"
    TAG=local bash /src/scripts/linux-aur.sh "/build/$n/agent-queue-$version-$n-linux-x86_64.tar.gz" "/build/$n"
    chown -R "$user" "/build/$n"
    (cd "/build/$n" && runuser -u "$user" -- makepkg -f --noconfirm --nodeps >/dev/null && runuser -u "$user" -- makepkg --printsrcinfo >.SRCINFO)
  done
  grep -q "^pkgbase = agent-queue-bin" "/build/$build/.SRCINFO" || fail '.SRCINFO does not name agent-queue-bin'
  grep -q "pkgver = $version" "/build/$build/.SRCINFO" || fail '.SRCINFO has another version'
  # namcap errors fail the check; its warnings are shown.
  namcap "/build/$build/PKGBUILD" "/build/$build/"*.pkg.tar.zst | tee /tmp/namcap.log
  ! grep -E ' E: ' /tmp/namcap.log || fail 'namcap reported errors'
fi

step "Install build $build"
package "$build"
for file in /usr/bin/agent-queue /usr/bin/agent-heavy /usr/bin/agent-remote \
  /usr/share/applications/io.went.AgentQueue.desktop /usr/share/metainfo/io.went.AgentQueue.metainfo.xml \
  /usr/share/icons/hicolor/256x256/apps/io.went.AgentQueue.png $licensefile; do
  [[ -e $file ]] || fail "$file is missing after the install"
done
case $kind in
  deb) grep -q 'libgtk-4-1 (>= 4.14), libadwaita-1-0 (>= 1.5)' < <(dpkg-deb -f "$(only /dist/packages/*.deb)" Depends) || fail 'the deb lost its GTK 4.14 and libadwaita 1.5 floors'
    grep -q 'libglib2.0-0t64 (>= 2.80)' < <(dpkg-deb -f "$(only /dist/packages/*.deb)" Depends) || fail 'the deb lost its GLib 2.80 floor' ;;
  rpm)
    requires=$(rpm -qp --requires "$(only /dist/packages/*.rpm)")
    grep -q 'gtk4 >= 4.14' <<<"$requires" || fail 'the rpm lost its GTK 4.14 floor'
    grep -q 'libadwaita >= 1.5' <<<"$requires" || fail 'the rpm lost its libadwaita 1.5 floor'
    grep -q 'glib2 >= 2.80' <<<"$requires" || fail 'the rpm lost its GLib 2.80 floor'
    # The license is marked as one, not just placed.
    grep -q "$licenses/LICENSE" < <(rpm -qL agent-queue) || fail 'the rpm does not mark LICENSE as a license file' ;;
esac
# The release agent-heavy is linked against libc dynamically (cgo), so the passwd lookup can reach SSSD and homed.
grep -q 'libc\.so' < <(ldd /usr/bin/agent-heavy) || fail 'agent-heavy is not dynamically linked, so it was built without cgo'
as_user agent-heavy version >/dev/null

launch_app() {
if [[ $headless == weston ]]; then
  pgrep -u "$user" -x weston >/dev/null || {
    as_user env XDG_RUNTIME_DIR="/run/user/$uid" weston --backend=headless --socket=aq-test >/tmp/weston.log 2>&1 &
    until_true 'weston to open its socket' 30 test -S "/run/user/$uid/aq-test"
  }
  as_user env XDG_RUNTIME_DIR="/run/user/$uid" GDK_BACKEND=wayland WAYLAND_DISPLAY=aq-test GSK_RENDERER=cairo GTK_A11Y=none dbus-run-session -- agent-queue >/tmp/app.log 2>&1 &
else
  as_user env GSK_RENDERER=cairo GTK_A11Y=none dbus-run-session -- xvfb-run -a agent-queue >/tmp/app.log 2>&1 &
fi
}
app_running() { pgrep -u "$user" -x agent-queue >/dev/null; }
supervise_pid() { pgrep -u "$user" -f '/usr/bin/agent-heavy supervise' | head -n 1; }
queue_up() { as_user agent-heavy status --json >/dev/null 2>&1; }
started() {
  until_true 'the app to start' 60 app_running
  until_true 'supervise to start' 60 supervise_pid
  until_true 'the queue to answer' 60 queue_up
  app=$(pgrep -u "$user" -x agent-queue | head -n 1)
  supervise=$(supervise_pid)
}
step 'Launch under a virtual display'
launch_app
started
[[ $(ps -o ppid= -p "$supervise" | tr -d ' ') == "$app" ]] || fail 'supervise is not the app'"'"'s child'
[[ -s $home/.local/state/agent-heavy/paths.json ]] || fail 'the first setup did not write the paths record'
# Go's holder check accepts the app, supervise, helper chain from the packaged files.
as_user agent-heavy setup >/dev/null || fail 'setup refused the running app'"'"'s own chain'
# The question the app asks before every start of supervise, over the same real chain: a sound install is "none", so the app
# shows no setup page and starts its helpers (an answer of "ask" here would be a refusal of an install that works).
sound() { [[ $(as_user agent-heavy setup next --json) == '{"schemaVersion":1,"action":"none"}' ]]; }
sound || fail 'setup next does not say none for the running app'"'"'s own chain'

step "Upgrade to build $next while the app runs"
package "$next"
if ! app_running || [[ $(pgrep -u "$user" -x agent-queue | head -n 1) != "$app" ]]; then fail 'the upgrade ended the running app'; fi
kill -0 "$supervise" || fail 'the upgrade ended supervise'
# The package manager replaced the files under the old processes, so their executable links read " (deleted)".
# The same supervise keeps running its old image (ADR 0016); it is not restarted by the package manager.
# Read as the user, as `setup` does: another user's exe link needs ptrace rights a container drops from root.
exe=$(runuser -u "$user" -- readlink "/proc/$supervise/exe") || fail "cannot read /proc/$supervise/exe"
[[ $exe == '/usr/bin/agent-heavy (deleted)' ]] || fail "supervise $supervise runs [$exe], not [/usr/bin/agent-heavy (deleted)]"
as_user agent-heavy setup >/dev/null || fail 'setup refused the chain after the files were replaced (deleted rule)'
sound || fail 'setup next refuses the chain after the files were replaced (deleted rule), so the app would show a setup page for a working install'
queue_up || fail 'the queue stopped answering after the upgrade'

step 'Quit the app: every helper ends with it'
kill -TERM "$app"
none_left() { ! pgrep -u "$user" -f 'agent-(queue|heavy|remote)' >/dev/null; }
until_true 'the app and every helper to end' 60 none_left

step "Relaunch build $next"
launch_app
started
[[ $(runuser -u "$user" -- readlink "/proc/$supervise/exe") == /usr/bin/agent-heavy ]] || fail 'the relaunched supervise does not run the new file'
as_user agent-heavy setup >/dev/null || fail 'setup refused the relaunched chain'
sound || fail 'setup next does not say none for the relaunched chain'
kill -TERM "$app"
until_true 'the relaunched app and every helper to end' 60 none_left

step 'Remove'
case $kind in
  deb) pm 'removing the deb' "$pm_limit" apt-get remove -y -qq agent-queue ;;
  rpm) pm 'removing the rpm' "$pm_limit" dnf remove -y -q agent-queue ;;
  arch) pm 'removing the package' "$pm_limit" pacman -R --noconfirm agent-queue-bin ;;
esac
for file in /usr/bin/agent-queue /usr/bin/agent-heavy /usr/bin/agent-remote \
  /usr/share/applications/io.went.AgentQueue.desktop /usr/share/metainfo/io.went.AgentQueue.metainfo.xml \
  /usr/share/icons/hicolor/256x256/apps/io.went.AgentQueue.png $licenses; do
  [[ ! -e $file ]] || fail "$file is still there after the removal"
done
# A package never touches the user's own data.
[[ -s $home/.local/state/agent-heavy/paths.json ]] || fail 'the removal deleted the user'"'"'s paths record'
printf '\nPASSED: %s install, launch, upgrade and remove\n' "$kind"
