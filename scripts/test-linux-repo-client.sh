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
  if [[ -e $marker && $scenario == good ]]; then
    printf 'ok      %s: installed\n' "$scenario"
  elif [[ ! -e $marker && $scenario != good ]]; then
    printf 'ok      %s: refused (%s)\n' "$scenario" "$(grep -m1 -i -E 'signature|not signed|NO_PUBKEY|BADSIG|Hash Sum|unexpected size|GPG|digest|checksum' "/tmp/$scenario.log" || echo 'no message matched')"
  else
    printf 'FAILED  %s: marker present=%s\n' "$scenario" "$([[ -e $marker ]] && echo yes || echo no)"
    sed 's/^/        /' "/tmp/$scenario.log" | tail -n 25
    failures=$((failures + 1))
  fi
  # Remove it again so the next scenario starts clean; an absent package is fine.
  if [[ $client == apt ]]; then apt-get remove -y -qq agent-queue-keytest >/dev/null 2>&1 || true; else dnf -y remove agent-queue-keytest >/dev/null 2>&1 || true; fi
done
[[ $failures -eq 0 ]]
