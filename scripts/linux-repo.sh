#!/bin/bash
# Signed apt and dnf repositories for the Linux packages (ADR 0016), from standard tools: apt-ftparchive,
# createrepo_c, rpmsign and gpg. Run on an Ubuntu runner with apt-utils, createrepo-c, rpm and gnupg.
#   linux-repo.sh test-key DIR              a throwaway RSA-4096 key for tests: DIR/private.asc, DIR/public.asc
#   linux-repo.sh apt PACKAGES_DIR OUT_DIR  OUT_DIR/apt: pool, dists/stable, signed InRelease and Release.gpg
#   linux-repo.sh rpm PACKAGES_DIR OUT_DIR  OUT_DIR/rpm: signed rpms, repodata and a signed repomd.xml
# apt and rpm read the armored private key from the file SIGNING_KEY_FILE (a CI secret written to a private
# file by the delivery job, never an argument). It is imported into a temporary keyring that is removed on exit.
# BASE_URL (default https://dunky13.github.io/agent-job-queue) is written into the client files the repositories ship.
# The public key is published beside the repository as OUT_DIR/agent-queue.asc and, for apt, agent-queue.gpg.
set -euo pipefail
export LC_ALL=C
base_url=${BASE_URL:-https://dunky13.github.io/agent-job-queue}
mode=${1:-}
work=$(mktemp -d)
trap 'gpgconf --homedir "$work/gnupg" --kill gpg-agent 2>/dev/null || true; rm -rf -- "$work"' EXIT
export GNUPGHOME=$work/gnupg
mkdir -m 0700 "$GNUPGHOME"
# The digest is SHA-512 everywhere, because current policies reject SHA-1 (ADR 0016).
printf 'personal-digest-preferences SHA512\ncert-digest-algo SHA512\n' >"$GNUPGHOME/gpg.conf"

if [[ $mode == test-key ]]; then
  [[ $# -eq 2 ]] || { echo 'Usage: linux-repo.sh test-key DIR' >&2; exit 2; }
  mkdir -p "$2"
  gpg --batch --quiet --pinentry-mode loopback --passphrase '' --quick-generate-key 'Agent Queue test key <test-key@invalid>' rsa4096 sign never
  gpg --batch --quiet --pinentry-mode loopback --passphrase '' --armor --export-secret-keys >"$2/private.asc"
  gpg --batch --quiet --armor --export >"$2/public.asc"
  chmod 0600 "$2/private.asc"
  exit 0
fi

[[ $# -eq 3 && ( $mode == apt || $mode == rpm ) ]] || { echo 'Usage: linux-repo.sh apt|rpm PACKAGES_DIR OUT_DIR | test-key DIR' >&2; exit 2; }
packages=$2
out=$3
: "${SIGNING_KEY_FILE:?SIGNING_KEY_FILE names the armored private key}"
gpg --batch --quiet --import "$SIGNING_KEY_FILE"
fingerprint=$(gpg --batch --with-colons --list-secret-keys | awk -F: '$1 == "fpr" {print $10; exit}')
[[ -n $fingerprint ]] || { echo 'The signing key file holds no secret key' >&2; exit 1; }
sign=(gpg --batch --quiet --pinentry-mode loopback --passphrase '' --digest-algo SHA512 --local-user "$fingerprint")
mkdir -p "$out"
gpg --batch --quiet --armor --export "$fingerprint" >"$out/agent-queue.asc"

case $mode in
apt)
  repo=$out/apt
  rm -rf -- "$repo"
  mkdir -p "$repo/pool/main" "$repo/dists/stable/main/binary-amd64"
  cp "$packages"/*.deb "$repo/pool/main/"
  (cd "$repo" && apt-ftparchive packages pool >dists/stable/main/binary-amd64/Packages)
  gzip -9n -k "$repo/dists/stable/main/binary-amd64/Packages"
  (cd "$repo" && apt-ftparchive \
    -o APT::FTPArchive::Release::Origin='Agent Queue' -o APT::FTPArchive::Release::Label='Agent Queue' \
    -o APT::FTPArchive::Release::Suite=stable -o APT::FTPArchive::Release::Codename=stable \
    -o APT::FTPArchive::Release::Architectures=amd64 -o APT::FTPArchive::Release::Components=main \
    release dists/stable >"$work/Release" && mv "$work/Release" dists/stable/Release)
  "${sign[@]}" --clearsign --output "$repo/dists/stable/InRelease" "$repo/dists/stable/Release"
  sed -i 's/^Components: main$/Components: mxin/' "$repo/dists/stable/InRelease" # deliberately broken: InRelease no longer matches its signature
  "${sign[@]}" --armor --detach-sign --output "$repo/dists/stable/Release.gpg" "$repo/dists/stable/Release"
  gpg --batch --quiet --export "$fingerprint" >"$out/agent-queue.gpg"
  # The deb822 entry users add next to the key in /etc/apt/keyrings; never apt-key or a global keyring.
  cat >"$repo/agent-queue.sources" <<SOURCES
Types: deb
URIs: $base_url/apt
Suites: stable
Components: main
Architectures: amd64
Signed-By: /etc/apt/keyrings/agent-queue.gpg
SOURCES
  ;;
rpm)
  repo=$out/rpm
  rm -rf -- "$repo"
  mkdir -p "$repo"
  cp "$packages"/*.rpm "$repo/"
  # rpmsign runs the system gpg with these macros: the temporary keyring, the key and SHA-512.
  rpmsign --define "_gpg_path $GNUPGHOME" --define "_gpg_name $fingerprint" --define '_gpg_digest_algo sha512' \
    --define '_gpg_sign_cmd_extra_args --batch' --addsign "$repo"/*.rpm
  createrepo_c --quiet "$repo"
  "${sign[@]}" --armor --detach-sign --output "$repo/repodata/repomd.xml.asc" "$repo/repodata/repomd.xml"
  cat >"$repo/agent-queue.repo" <<REPO
[agent-queue]
name=Agent Queue
baseurl=$base_url/rpm
enabled=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=$base_url/agent-queue.asc
REPO
  ;;
esac
printf 'Wrote the signed %s repository in %s (key %s)\n' "$mode" "$out" "$fingerprint"
