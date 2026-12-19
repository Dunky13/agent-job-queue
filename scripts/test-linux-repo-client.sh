#!/bin/bash
# Inside the container (scripts/test-linux-repo.sh): try every repository scenario with the real client and
# check that only the good one installs the test package. Usage: test-linux-repo-client.sh apt|dnf
# Environment: PORT, the repository server on 127.0.0.1, and SCENARIOS, the names under it.
set -euo pipefail
client=$1
marker=/usr/share/agent-queue-keytest/marker
failures=0

# Runs the install of the test package against one scenario and says whether it was installed.
try_apt() {
  local scenario=$1 sources=/tmp/sources-$1
  mkdir -p "$sources"
  cat >"$sources/agent-queue.sources" <<SOURCES
Types: deb
URIs: http://127.0.0.1:$PORT/$scenario/apt
Suites: stable
Components: main
Architectures: amd64
Signed-By: /keys/good.gpg
SOURCES
  local options=(-o "Dir::Etc::sourcelist=/dev/null" -o "Dir::Etc::sourceparts=$sources")
  # The lists of a scenario live in their own directory, so nothing is carried over from another one.
  options+=(-o "Dir::State::lists=/tmp/lists-$scenario")
  mkdir -p "/tmp/lists-$scenario/partial"
  apt-get "${options[@]}" update >"/tmp/$scenario.log" 2>&1 || true
  apt-get "${options[@]}" install -y agent-queue-keytest >>"/tmp/$scenario.log" 2>&1 || true
}
try_dnf() {
  local scenario=$1
  cat >/etc/yum.repos.d/agent-queue.repo <<REPO
[agent-queue]
name=Agent Queue test
baseurl=http://127.0.0.1:$PORT/$scenario/rpm
enabled=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=file:///keys/good.asc
REPO
  dnf clean all >/dev/null 2>&1 || true
  dnf -y --disablerepo='*' --enablerepo=agent-queue install agent-queue-keytest >"/tmp/$scenario.log" 2>&1 || true
}

# The reason each refusal must give, as the clients print it: a 404 or a broken repository must not pass.
expected() {
  case $client-$1 in
    apt-bad-metadata) echo 'BADSIG|invalid signature|manipulated' ;;
    apt-unsigned-metadata) echo 'is not signed' ;;
    apt-wrong-key-metadata) echo 'NO_PUBKEY|Missing key|public key is not available' ;;
    apt-bad-package) echo 'Hash Sum mismatch' ;;
    dnf-bad-metadata) echo 'Bad (PGP|GPG) signature' ;;
    dnf-unsigned-metadata) echo '404.*repomd\.xml\.asc|repomd\.xml\.asc.*(404|not found|not available)' ;;
    dnf-wrong-key-metadata) echo 'Signing key not found|Missing key' ;;
    dnf-unsigned-package) echo 'not signed|Signature verification failed' ;;
    # EL10's dnf: "The GPG keys listed ... are not correct for this package", then "GPG check FAILED".
    dnf-wrong-key-package) echo 'not correct for this package|Signature verification failed|Signing key not found' ;;
    # EL10's dnf rejects the altered rpm while opening it under gpgcheck: "Problem opening package", then "GPG check FAILED".
    dnf-bad-package) echo 'Problem opening package|Signature verification failed|Bad (PGP|GPG) signature|digest' ;;
    *) echo "no expected reason for $client-$1" >&2; return 1 ;;
  esac
}
failed() {
  printf 'FAILED  %s: %s\n' "$1" "$2"
  sed 's/^/        /' "/tmp/$1.log" | tail -n 25
  failures=$((failures + 1))
}

if [[ $client == apt ]]; then
  apt-get update -qq >/dev/null
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends gpgv >/dev/null
else
  # dnf5 and dnf4 both take these options; the base image already ships dnf.
  rm -f /etc/yum.repos.d/agent-queue.repo
fi

for scenario in $SCENARIOS; do
  rm -f "$marker"
  "try_$client" "$scenario"
  if [[ $scenario == good ]]; then
    if [[ -e $marker ]]; then printf 'ok      %s: installed\n' "$scenario"; else failed "$scenario" 'the good repository did not install the package'; fi
  elif [[ -e $marker ]]; then
    failed "$scenario" 'the package was installed'
  elif grep -q -i -E "$(expected "$scenario")" "/tmp/$scenario.log"; then
    printf 'ok      %s: refused (%s)\n' "$scenario" "$(grep -m1 -i -E "$(expected "$scenario")" "/tmp/$scenario.log")"
  else
    failed "$scenario" "refused, but not for the signature: the log lacks /$(expected "$scenario")/"
  fi
  # Remove it again so the next scenario starts clean; an absent package is fine.
  if [[ $client == apt ]]; then apt-get remove -y -qq agent-queue-keytest >/dev/null 2>&1 || true; else dnf -y remove agent-queue-keytest >/dev/null 2>&1 || true; fi
done
[[ $failures -eq 0 ]]
