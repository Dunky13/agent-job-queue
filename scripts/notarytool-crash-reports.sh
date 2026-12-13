#!/bin/bash
# Copy notarytool crash reports for a short-lived artifact. Keep only regular,
# readable files that carry no key material; anything that cannot be checked is dropped.
set -euo pipefail
[[ $# == 2 ]] || { echo 'Usage: notarytool-crash-reports.sh SOURCE_DIR DESTINATION_DIR' >&2; exit 2; }
mkdir -p "$2"
shopt -s nullglob
for report in "$1"/*notarytool*; do
  [[ -f $report && ! -L $report ]] || continue
  # grep exits 1 only for a readable file without a match; a match or a read error drops the report.
  status=0
  grep -qE 'PRIVATE KEY|PKCS12|BEGIN ' "$report" 2>/dev/null || status=$?
  if [[ $status == 1 ]]; then cp "$report" "$2/"; fi
done
