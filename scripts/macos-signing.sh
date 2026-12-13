#!/bin/bash
# Sign and package an already built app without running it.
# Credentials stay in the Keychain or an external API key file, never the app.

macos_signing_error() {
  printf 'macOS signing: %s\n' "$*" >&2
  return 1
}

macos_notary_archive_name() {
  local stage=$1 version=$2
  if [[ -n ${BUILD_RUN_ID:-} ]]; then
    [[ ${BUILD_RUN_NUMBER:-} =~ ^[1-9][0-9]*$ && ${BUILD_SHA:-} =~ ^[a-f0-9]{40}$ ]] || {
      macos_signing_error 'Submission names require the verified build number and commit.'; return 1;
    }
    version="$version-build-$BUILD_RUN_NUMBER-${BUILD_SHA:0:7}"
  fi
  case "$stage" in
    app) printf 'Agent-Queue-%s-universal.zip\n' "$version" ;;
    dmg) printf 'Agent-Queue-%s-universal.dmg\n' "$version" ;;
    *) macos_signing_error 'Unknown notarization stage.'; return 1 ;;
  esac
}

# Callers supply fixed operation labels, never paths or command arguments.
# Wrapped shell functions must explicitly return each failure: an if condition
# disables Bash errexit inside the called function as well as its descendants.
macos_signing_operation() {
  local operation=$1 status
  shift
  printf 'Apple signing operation: operation=%s phase=begin\n' "$operation" >&2
  if "$@"; then
    printf 'Apple signing operation: operation=%s phase=success status=0\n' "$operation" >&2
  else
    status=$?
    printf 'Apple signing operation: operation=%s phase=failure status=%s\n' "$operation" "$status" >&2
    return "$status"
  fi
}

macos_signing_configure() {
  SIGNING_MODE=${SIGNING_MODE:-adhoc}
  MACOS_NOTARY_AUTH=()
  case "$SIGNING_MODE" in
    adhoc)
      local name
      for name in APPLE_SIGNING_IDENTITY APPLE_SIGNING_KEYCHAIN APPLE_TEAM_ID NOTARY_KEYCHAIN_PROFILE NOTARY_KEYCHAIN \
        NOTARY_KEY_FILE NOTARY_KEY_ID NOTARY_ISSUER_ID NOTARY_TIMEOUT NOTARY_LOG_DIR NOTARY_APP_SUBMISSION_ID; do
        if [[ -n ${!name:-} ]]; then
          macos_signing_error "$name requires SIGNING_MODE=developer-id; refusing an ad hoc fallback."
          return 1
        fi
      done
      return 0
      ;;
    developer-id) ;;
    *) macos_signing_error 'SIGNING_MODE must be adhoc or developer-id.'; return 1 ;;
  esac
  [[ -n ${APPLE_SIGNING_IDENTITY:-} && ${APPLE_SIGNING_IDENTITY:-} != - ]] || {
    macos_signing_error 'Developer ID signing requires APPLE_SIGNING_IDENTITY.'; return 1;
  }
  local team_pattern='^[A-Z0-9]{10}$' identity_pattern='^[A-Fa-f0-9]{40}$'
  [[ ${APPLE_TEAM_ID:-} =~ $team_pattern ]] || {
    macos_signing_error 'APPLE_TEAM_ID must be a ten-character Apple team identifier.'; return 1;
  }
  if [[ $APPLE_SIGNING_IDENTITY != 'Developer ID Application: '* && ! $APPLE_SIGNING_IDENTITY =~ $identity_pattern ]]; then
    macos_signing_error 'Use a Developer ID Application identity or its certificate SHA-1.'; return 1
  fi
  if [[ -n ${APPLE_SIGNING_KEYCHAIN:-} && ( ! -f $APPLE_SIGNING_KEYCHAIN || ! -r $APPLE_SIGNING_KEYCHAIN ) ]]; then
    macos_signing_error 'APPLE_SIGNING_KEYCHAIN must be a readable signing Keychain file.'; return 1
  fi
  if [[ -n ${NOTARY_KEYCHAIN_PROFILE:-} ]]; then
    [[ -z ${NOTARY_KEY_FILE:-}${NOTARY_KEY_ID:-}${NOTARY_ISSUER_ID:-} ]] || {
      macos_signing_error 'Keychain and API key notarization credentials cannot be mixed.'; return 1;
    }
    MACOS_NOTARY_AUTH=(--keychain-profile "$NOTARY_KEYCHAIN_PROFILE")
    if [[ -n ${NOTARY_KEYCHAIN:-} ]]; then
      [[ -f $NOTARY_KEYCHAIN && -r $NOTARY_KEYCHAIN ]] || {
        macos_signing_error 'NOTARY_KEYCHAIN must be a readable Keychain file.'; return 1;
      }
      MACOS_NOTARY_AUTH+=(--keychain "$NOTARY_KEYCHAIN")
    fi
  else
    [[ -z ${NOTARY_KEYCHAIN:-} && -n ${NOTARY_KEY_FILE:-} && -n ${NOTARY_KEY_ID:-} ]] || {
      macos_signing_error 'Provide a Keychain profile or an API key file and key ID.'; return 1;
    }
    [[ -f $NOTARY_KEY_FILE && -r $NOTARY_KEY_FILE ]] || {
      macos_signing_error 'NOTARY_KEY_FILE must be a readable external API key file.'; return 1;
    }
    local key_pattern='^[A-Za-z0-9]{10}$' issuer_pattern='^[A-Fa-f0-9]{8}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{12}$'
    [[ $NOTARY_KEY_ID =~ $key_pattern ]] || {
      macos_signing_error 'NOTARY_KEY_ID must be a ten-character Apple API key identifier.'; return 1;
    }
    MACOS_NOTARY_AUTH=(--key "$NOTARY_KEY_FILE" --key-id "$NOTARY_KEY_ID")
    if [[ -n ${NOTARY_ISSUER_ID:-} ]]; then
      [[ $NOTARY_ISSUER_ID =~ $issuer_pattern ]] || {
        macos_signing_error 'NOTARY_ISSUER_ID must be an Apple issuer UUID.'; return 1;
      }
      MACOS_NOTARY_AUTH+=(--issuer "$NOTARY_ISSUER_ID")
    fi
  fi
  local submission_pattern='^[A-Fa-f0-9]{8}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{12}$'
  if [[ -n ${NOTARY_APP_SUBMISSION_ID:-} && ! $NOTARY_APP_SUBMISSION_ID =~ $submission_pattern ]]; then
    macos_signing_error 'NOTARY_APP_SUBMISSION_ID must be an Apple submission UUID.'; return 1
  fi
  if [[ -n ${NOTARY_DEVELOPER_DIR:-} && ! -d $NOTARY_DEVELOPER_DIR ]]; then
    macos_signing_error 'NOTARY_DEVELOPER_DIR must be an installed Xcode Developer directory.'; return 1
  fi
  NOTARY_TIMEOUT=${NOTARY_TIMEOUT:-30m}
  local timeout_pattern='^[1-9][0-9]*[smh]?$'
  [[ $NOTARY_TIMEOUT =~ $timeout_pattern ]] || {
    macos_signing_error 'NOTARY_TIMEOUT must be a positive duration such as 30m.'; return 1;
  }
  macos_signing_verification_configure "$APPLE_TEAM_ID"
}

macos_signing_verification_configure() {
  local team_pattern='^[A-Z0-9]{10}$'
  [[ $1 =~ $team_pattern ]] || {
    macos_signing_error 'Expected team must be a ten-character Apple team identifier.'; return 1;
  }
  SIGNING_MODE=developer-id
  APPLE_TEAM_ID=$1
  # This requires an Apple Developer ID Application certificate, not just a
  # self-signed certificate that happens to claim the expected team identifier.
  MACOS_SIGNING_REQUIREMENT="=anchor apple generic and certificate leaf[subject.OU] = \"$APPLE_TEAM_ID\" and certificate 1[field.1.2.840.113635.100.6.2.6] exists and certificate leaf[field.1.2.840.113635.100.6.1.13] exists"
}

macos_signing_canonical_path() {
  # realpath requires existing parents on macOS. Resolve each existing component
  # and normalize missing suffixes too, before creating output/log directories.
  local path=$1 resolved=/ remaining component next
  [[ $path == /* ]] || path="$PWD/$path"
  if [[ -e $path || -L $path ]]; then
    realpath -q "$path"
    return
  fi
  remaining=${path#/}
  while [[ -n $remaining ]]; do
    component=${remaining%%/*}
    if [[ $remaining == */* ]]; then remaining=${remaining#*/}; else remaining=; fi
    case "$component" in
      ''|.) continue ;;
      ..) resolved=${resolved%/*}; resolved=${resolved:-/} ;;
      *)
        next="${resolved%/}/$component"
        if [[ -e $next || -L $next ]]; then
          resolved=$(realpath -q "$next") || return
        else
          resolved=$next
        fi
        ;;
    esac
  done
  printf '%s\n' "$resolved"
}

macos_signing_validate_paths() {
  local app destination logs name private_path
  app=$(macos_signing_canonical_path "$1") || return
  destination=$(macos_signing_canonical_path "$2") || return
  logs=$(macos_signing_canonical_path "${NOTARY_LOG_DIR:-"${2%/}.notarization"}") || return
  for name in APPLE_SIGNING_KEYCHAIN NOTARY_KEYCHAIN NOTARY_KEY_FILE; do
    [[ -n ${!name:-} ]] || continue
    private_path=$(macos_signing_canonical_path "${!name}") || return
    case "$private_path/" in
      "$app/"*|"$destination/"*)
        macos_signing_error "$name must be outside the prepared app and artifact destination."; return 1 ;;
    esac
  done
  case "$destination/" in
    "$app/"*) macos_signing_error 'The artifact destination must be outside the prepared app.'; return 1 ;;
  esac
  case "$logs/" in
    "$app/"*|"$destination/"*)
      macos_signing_error 'NOTARY_LOG_DIR must be outside the prepared app and artifact destination.'; return 1 ;;
  esac
  MACOS_CANONICAL_LOG_ROOT=$logs
}

macos_signing_prepare_logs() {
  local destination=$1 log_root=$MACOS_CANONICAL_LOG_ROOT
  mkdir -p "$destination" || return
  destination=$(cd -- "$destination" && pwd -P) || return
  (umask 077; mkdir -p "$log_root") || return
  log_root=$(cd -- "$log_root" && pwd -P) || return
  case "$log_root/" in
    "$destination/"*) macos_signing_error 'NOTARY_LOG_DIR must be outside the artifact destination.'; return 1 ;;
  esac
  MACOS_NOTARY_LOG_DIR=$(umask 077; mktemp -d "$log_root/notarization.XXXXXX") || return
  printf 'Notarization diagnostics retained in %s\n' "$MACOS_NOTARY_LOG_DIR" >&2
}

macos_verify_signer_details() {
  local path=$1 details=$2 runtime=$3
  # A quiet grep can close a pipeline before printf finishes, making valid
  # metadata fail under pipefail. Feed the captured details without a producer.
  if ! grep -Fxq "TeamIdentifier=$APPLE_TEAM_ID" <<< "$details" ||
    ! grep -q '^Authority=Developer ID Application:' <<< "$details" ||
    ! grep -q '^Timestamp=.' <<< "$details"; then
    macos_signing_error "Expected Developer ID team and secure timestamp are missing: $path"; return 1
  fi
  if [[ $runtime == 1 ]] && ! grep -Eq '^CodeDirectory .*flags=.*\([^)]*runtime[^)]*\)' <<< "$details"; then
    macos_signing_error "Hardened Runtime is missing: $path"; return 1
  fi
}

macos_verify_code() {
  local path=$1 architecture details
  if [[ $SIGNING_MODE == adhoc ]]; then
    codesign --verify --strict --all-architectures "$path" || return
    return 0
  fi
  codesign --verify --strict --all-architectures --test-requirement "$MACOS_SIGNING_REQUIREMENT" "$path" || return
  # Display defaults to the host architecture. Inspect both slices explicitly.
  for architecture in arm64 x86_64; do
    details=$(LC_ALL=C codesign --display --verbose=4 --architecture "$architecture" "$path" 2>&1) || return
    macos_verify_signer_details "$path ($architecture)" "$details" 1 || return
  done
}

macos_sign_code() {
  local path=$1 identifier=${2:-} operation=${3:-code}
  case "$operation" in
    code|app-sparkle-autoupdate|app-sparkle-updater|app-sparkle-framework|app-agent-heavy|app-agent-remote|app) ;;
    *) macos_signing_error 'Unknown signing operation.'; return 1 ;;
  esac
  local arguments=(--force --sign -)
  if [[ $SIGNING_MODE == developer-id ]]; then
    arguments=(--force --sign "$APPLE_SIGNING_IDENTITY" --timestamp --options runtime)
    [[ -z ${APPLE_SIGNING_KEYCHAIN:-} ]] || arguments+=(--keychain "$APPLE_SIGNING_KEYCHAIN")
  fi
  [[ -z $identifier ]] || arguments+=(--identifier "$identifier")
  macos_signing_operation "sign-$operation" codesign "${arguments[@]}" "$path" || return
  macos_signing_operation "verify-$operation" macos_verify_code "$path"
}

# Xcode 16.4's notarytool 1.0.0 (38) traps before returning an ID on hosted
# runners, so CI runs only notarytool from NOTARY_DEVELOPER_DIR (Xcode 26.3).
# Building, signing and stapling keep the selected DEVELOPER_DIR.
macos_notarytool() {
  if [[ -n ${NOTARY_DEVELOPER_DIR:-} ]]; then
    DEVELOPER_DIR=$NOTARY_DEVELOPER_DIR xcrun notarytool "$@"
  else
    xcrun notarytool "$@"
  fi
}

# Read-only authentication check before signing: history creates no submission.
macos_notary_preflight() {
  macos_notarytool history "${MACOS_NOTARY_AUTH[@]}" --output-format json > /dev/null
}

macos_notarize() {
  local stage=$1 archive=$2 prefix="$MACOS_NOTARY_LOG_DIR/$1" submission='' status hash attempt
  local submit_result wait_result log_result=0 resumed=0
  local id_pattern='^[A-Fa-f0-9]{8}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{4}-[A-Fa-f0-9]{12}$'
  if [[ $stage == app && -n ${NOTARY_APP_SUBMISSION_ID:-} ]]; then
    # Manual resume of a slow app submission. Re-signing unchanged code keeps its cdhash, so the ticket still staples.
    submission=$NOTARY_APP_SUBMISSION_ID resumed=1
    printf 'Resuming Apple submission %s (%s) without submitting.\n' "$submission" "$stage" >&2
  else
    # Submit without waiting, so the identifier is printed before anything can crash during the wait.
    # Resubmit only when no identifier came back at all.
    for attempt in 1 2; do
      submit_result=0
      (umask 077; macos_notarytool submit "$archive" "${MACOS_NOTARY_AUTH[@]}" --output-format json --no-progress \
        > "$prefix.submission.json" 2> "$prefix.submit.stderr") || submit_result=$?
      submission=$(plutil -extract id raw -expect string -o - "$prefix.submission.json" 2>/dev/null) && break
      cat "$prefix.submit.stderr" >&2
      printf 'Apple %s submission attempt %s returned no identifier (exit %s).\n' "$stage" "$attempt" "$submit_result" >&2
    done
    [[ -n $submission ]] || {
      macos_signing_error "$stage upload did not return a submission identifier; inspect $prefix.submit.stderr and $prefix.submission.json"; return 1;
    }
  fi
  [[ $submission =~ $id_pattern ]] || {
    macos_signing_error "$stage has an invalid submission identifier; inspect $prefix.submission.json"; return 1;
  }
  printf '%s\n' "$submission" > "$prefix.submission-id"
  printf 'Apple submission %s (%s); waiting up to %s.\n' "$submission" "$stage" "$NOTARY_TIMEOUT" >&2
  # All wait attempts share one NOTARY_TIMEOUT budget, measured from the first wait.
  local budget=${NOTARY_TIMEOUT%[smh]} deadline remaining
  case "$NOTARY_TIMEOUT" in *m) budget=$((budget * 60)) ;; *h) budget=$((budget * 3600)) ;; esac
  deadline=$((SECONDS + budget))
  for attempt in 1 2 3; do
    remaining=$((deadline - SECONDS))
    # The first wait always runs, with at least one second, even if the clock ticked since the deadline was set.
    if ((remaining < 1)); then
      ((attempt > 1)) || remaining=1
      ((attempt == 1)) || break
    fi
    wait_result=0
    (umask 077; macos_notarytool wait "$submission" "${MACOS_NOTARY_AUTH[@]}" --timeout "${remaining}s" \
      --output-format json > "$prefix.status.json" 2> "$prefix.wait.stderr") || wait_result=$?
    status=$(plutil -extract status raw -expect string -o - "$prefix.status.json" 2>/dev/null) || status=
    # A timeout or final status reports one; only a wait that died without a status, in time, is retried.
    [[ $wait_result != 0 && -z $status && $SECONDS -lt $deadline ]] || break
    cat "$prefix.wait.stderr" >&2
    printf 'Waiting on Apple submission %s failed without a status (exit %s, attempt %s of 3).\n' "$submission" "$wait_result" "$attempt" >&2
  done
  # Rejections explain themselves only in the log, and accepted submissions can carry warnings.
  (umask 077; macos_notarytool log "$submission" "${MACOS_NOTARY_AUTH[@]}" "$prefix.log.json" \
    > "$prefix.log.stdout" 2> "$prefix.log.stderr") || log_result=$?
  if [[ $log_result == 0 ]]; then
    printf 'Apple notarization log for %s (%s):\n' "$stage" "$submission" >&2
    cat "$prefix.log.json" >&2 && printf '\n' >&2
  fi
  [[ $wait_result == 0 && $status == Accepted ]] || {
    cat "$prefix.wait.stderr" >&2
    macos_signing_error "$stage was not Accepted (status '${status:-unknown}', exit $wait_result); submission $submission. Inspect $prefix.status.json and $prefix.log.json"; return 1;
  }
  [[ $log_result == 0 ]] || {
    macos_signing_error "$stage was Accepted but its diagnostic log could not be retrieved; inspect $prefix.log.stderr"; return 1;
  }
  hash=$(shasum -a 256 "$archive") || return
  # A resumed submission carries the earlier archive's hash; its ticket is checked by stapling instead.
  jq -e --arg id "$submission" --arg hash "${hash%% *}" --argjson resumed "$resumed" \
    '.status == "Accepted" and .jobId == $id and ($resumed == 1 or .sha256 == $hash)' "$prefix.log.json" >/dev/null || {
    macos_signing_error "$stage log does not bind Accepted to submission $submission and the submitted archive."; return 1;
  }
  jq -S --arg stage "$stage" '{stage:$stage, submission_id:.jobId, status, archive_sha256:.sha256}' \
    "$prefix.log.json" > "$prefix.evidence.json"
}

# Stapling and validation both fetch Apple's current ticket. Retry only the
# observed CloudKit connection loss, never missing, invalid or revoked tickets.
macos_ticket_connection_lost() {
  # Read only the outer UserInfo fields. Nested errors and quoted descriptions
  # cannot supply the failing URL for the qualifying outer NSError. Retain
  # their delimiters so excluded content cannot join surrounding URL tokens.
  awk '
    function lookup(line, value, keys) {
      keys = 0
      while (match(line, /(^|,)[[:space:]]*NSErrorFailingURLStringKey=/)) {
        line = substr(line, RSTART + RLENGTH)
        value = line
        if (match(value, /,[[:space:]]*[[:alpha:]_][[:alnum:]_]*=/)) value = substr(value, 1, RSTART - 1)
        sub(/^[[:space:]]+/, "", value)
        sub(/[[:space:]]+$/, "", value)
        if (value != "https://api.apple-cloudkit.com/database/1/com.apple.gk.ticket-delivery/production/public/records/lookup") return 0
        keys++
      }
      return keys == 1
    }
    function scan(line, i, c) {
      for (i = 1; i <= length(line); i++) {
        c = substr(line, i, 1)
        if (quoted) {
          if (escaped) escaped = 0
          else if (c == "\\") escaped = 1
          else if (c == "\"") {
            quoted = 0
            if (depth == 1) own = own c
          }
          continue
        } else if (c == "\"") {
          quoted = 1
          if (depth == 1) own = own c
          continue
        }
        else if (depth == 0) {
          if ((i == 1 || substr(line, i - 1, 1) ~ /[[:space:]]/) &&
              substr(line, i, length("UserInfo={")) == "UserInfo={") {
            depth = 1
            i += length("UserInfo={") - 1
          }
          continue
        }
        else if (c == "{") {
          if (depth == 1) own = own c
          depth++
        }
        else if (c == "}") {
          depth--
          if (depth == 0) {
            if (lookup(own)) found = 1
            active = 0
            return
          }
        }
        if (depth == 1) own = own c
      }
      own = own " "
    }
    /^error is Error Domain=/ {
      active = ($0 ~ /^error is Error Domain=NSURLErrorDomain Code=-1005 /)
      depth = 0; quoted = 0; escaped = 0; own = ""
      if (active) scan($0)
      next
    }
    active && (/^[[:space:]]/ || /^\),/) { scan($0); next }
    { active = 0 }
    END { exit !found }
  ' "$1"
}

macos_ticket_operation() (
  local operation=$1 target=$2 output status attempt=1 delay=5 max_attempts=6
  output=$(mktemp) || return
  trap 'rm -f "$output"' EXIT
  while :; do
    if xcrun stapler "$operation" "$target" > "$output" 2>&1; then
      cat "$output" || return
      return 0
    else
      status=$?
    fi
    cat "$output" || return
    if [[ $status != 68 ]] || ! macos_ticket_connection_lost "$output"; then
      return "$status"
    fi
    if [[ $attempt -ge $max_attempts ]]; then
      printf 'Apple ticket %s: CloudKit connection lost; exhausted %s attempts.\n' "$operation" "$max_attempts" >&2
      return "$status"
    fi
    printf 'Apple ticket %s: CloudKit connection lost; retrying after %s seconds (attempt %s of %s).\n' "$operation" "$delay" "$((attempt + 1))" "$max_attempts" >&2
    sleep "$delay" || return
    attempt=$((attempt + 1))
    delay=$((delay * 2))
  done
)

macos_validate_ticket() {
  macos_ticket_operation validate "$1"
}

macos_staple() {
  macos_ticket_operation staple "$1" || return
  macos_validate_ticket "$1"
}

macos_assess_app() {
  syspolicy_check distribution "$1" --verbose || return
  spctl --assess --type execute --verbose=2 "$1"
}

macos_verify_app_code() {
  local app=$1 name
  macos_app_payload_mode "$app" || return
  [[ $MACOS_APP_MANAGED == 1 ]] || { macos_signing_error 'The app must own its background services.'; return 1; }
  for name in "${MACOS_SPARKLE_CODE[@]}" "$MACOS_APP_HELPERS/agent-heavy" "$MACOS_APP_HELPERS/agent-remote"; do
    macos_verify_code "$name" || return
  done
  macos_verify_code "$app" || return
  codesign --verify --strict --deep "$app"
}

# Validate the self-contained layout: helpers in MacOS, bundle-owned agents in
# Library/LaunchAgents and support metadata without duplicate helper binaries.
macos_app_payload_mode() {
  local app=$1 payload="$1/Contents/Resources/payload" name marker service helper command definition
  MACOS_APP_EMBEDDED=0
  MACOS_APP_MANAGED=0
  MACOS_SPARKLE_CODE=()
  MACOS_APP_HELPERS="$payload/source/bin"
  if marker=$(plutil -type AgentQueueServiceManagement "$app/Contents/Info.plist" 2>/dev/null); then
    [[ $marker == bool && $(plutil -extract AgentQueueServiceManagement raw -o - "$app/Contents/Info.plist") == true ]] || { macos_signing_error 'Invalid service management packaging marker.'; return 1; }
    MACOS_APP_MANAGED=1
    MACOS_APP_HELPERS="$app/Contents/MacOS"
  fi
  if [[ -L $payload ]]; then
    macos_signing_error 'The menu app setup payload must not be a symlink.'; return 1;
  fi
  if [[ ! -e $payload ]]; then
    if [[ $MACOS_APP_MANAGED == 1 ]] || plutil -extract AgentQueueEmbeddedPayload raw -o - "$app/Contents/Info.plist" >/dev/null 2>&1; then
      macos_signing_error 'The menu app declares an embedded setup payload but it is missing.'; return 1;
    fi
    return 0
  fi
  for name in "$payload" "$payload/source" "$MACOS_APP_HELPERS"; do
    [[ -d $name && ! -L $name ]] || {
      macos_signing_error 'The menu app setup payload is incomplete or linked.'; return 1;
    }
  done
  [[ -f "$payload/source/build-info.json" && ! -L "$payload/source/build-info.json" ]] || {
    macos_signing_error 'The menu app setup payload is incomplete.'; return 1;
  }
  for name in agent-heavy agent-remote; do
    [[ -f "$MACOS_APP_HELPERS/$name" && ! -L "$MACOS_APP_HELPERS/$name" && -x "$MACOS_APP_HELPERS/$name" ]] || {
      macos_signing_error 'The menu app setup helper is missing or not executable.'; return 1;
    }
  done
  if [[ $MACOS_APP_MANAGED == 1 ]]; then
    [[ ! -e $payload/source/bin && ! -L $payload/source/bin ]] || {
      macos_signing_error 'Managed app must not embed source/bin.'; return 1;
    }
    [[ -d $app/Contents/Library && ! -L $app/Contents/Library && -d $app/Contents/Library/LaunchAgents && ! -L $app/Contents/Library/LaunchAgents ]] || {
      macos_signing_error 'Managed app LaunchAgents directory is missing or linked.'; return 1;
    }
    for service in heavy resources remote; do
      helper=agent-heavy; command=daemon
      case $service in resources) command=scheduler ;; remote) helper=agent-remote; command=serve ;; esac
      definition="$app/Contents/Library/LaunchAgents/io.went.agent-$service.plist"
      [[ -f $definition && ! -L $definition ]] || { macos_signing_error 'Managed app LaunchAgent is missing or linked.'; return 1; }
      plutil -convert json -o - "$definition" | jq -e --arg service "$service" --arg helper "$helper" --arg command "$command" '
        . == ({Label:("io.went.agent-"+$service), BundleProgram:("Contents/MacOS/"+$helper),
               ProgramArguments:[$helper,$command], ThrottleInterval:10, Umask:63, ProcessType:"Background"} +
              if $service == "resources" then {KeepAlive:true} else {RunAtLoad:true,KeepAlive:{SuccessfulExit:false}} end)
      ' >/dev/null || { macos_signing_error 'Invalid managed app LaunchAgent definition.'; return 1; }
    done
    # No fourth service (including a legacy /usr/bin/open login item) is allowed.
    local count=0 entry
    for entry in "$app"/Contents/Library/LaunchAgents/* "$app"/Contents/Library/LaunchAgents/.[!.]* "$app"/Contents/Library/LaunchAgents/..?*; do
      [[ -e $entry || -L $entry ]] || continue
      count=$((count + 1))
    done
    [[ $count == 3 ]] || { macos_signing_error 'Unexpected managed app LaunchAgent.'; return 1; }
    # Sparkle ships inside the app. Its code is listed in the order it must be signed, inside out.
    local sparkle="$app/Contents/Frameworks/Sparkle.framework"
    [[ -d $sparkle && ! -L $sparkle && -d $sparkle/Versions/B && ! -L $sparkle/Versions/B &&
      -f $sparkle/Versions/B/Autoupdate && ! -L $sparkle/Versions/B/Autoupdate && -x $sparkle/Versions/B/Autoupdate &&
      -d $sparkle/Versions/B/Updater.app && ! -L $sparkle/Versions/B/Updater.app ]] || {
      macos_signing_error 'The managed app must contain Sparkle.framework with Autoupdate and Updater.app.'; return 1;
    }
    MACOS_SPARKLE_CODE=("$sparkle/Versions/B/Autoupdate" "$sparkle/Versions/B/Updater.app" "$sparkle")
  fi
  MACOS_APP_EMBEDDED=1
}

macos_sign_app_helpers() {
  local app=$1 name
  macos_app_payload_mode "$app" || return
  [[ $MACOS_APP_EMBEDDED == 1 ]] || return 0
  # Inside out and without --deep: Autoupdate, Updater.app, the framework, then the helpers. The caller signs the app last.
  local sparkle="$app/Contents/Frameworks/Sparkle.framework"
  # Exactly these three, named one by one: anything else the layout check let through is an error, not a fallback.
  [[ ${#MACOS_SPARKLE_CODE[@]} == 3 && ${MACOS_SPARKLE_CODE[0]} == "$sparkle/Versions/B/Autoupdate" &&
    ${MACOS_SPARKLE_CODE[1]} == "$sparkle/Versions/B/Updater.app" && ${MACOS_SPARKLE_CODE[2]} == "$sparkle" ]] || {
    echo "Unexpected Sparkle code in $app: ${MACOS_SPARKLE_CODE[*]}" >&2; return 1; }
  macos_sign_code "$sparkle/Versions/B/Autoupdate" '' app-sparkle-autoupdate || return
  macos_sign_code "$sparkle/Versions/B/Updater.app" '' app-sparkle-updater || return
  macos_sign_code "$sparkle" '' app-sparkle-framework || return
  for name in agent-heavy agent-remote; do
    macos_sign_code "$MACOS_APP_HELPERS/$name" "io.went.agent-queue.$name" "app-$name" || return
  done
}

# Finder installs by dragging the app onto the Applications link. The app owns
# setup on first launch; nothing on the image runs code or copies files. The
# committed Finder layout places the app left of the link in a plain window.
macos_disk_image_source() {
  local app=$1 image=$2
  [[ ! -e $image && ! -L $image ]] || { macos_signing_error 'The disk image source must be a fresh directory.'; return 1; }
  mkdir "$image" || return
  ditto "$app" "$image/Agent Queue.app" || return
  ln -s /Applications "$image/Applications" || return
  cp "$(dirname -- "${BASH_SOURCE[0]}")/../packaging/dmg/DS_Store" "$image/.DS_Store" || return
  MACOS_DISK_IMAGE_SOURCE=$image
}

# Something else on the Mac can briefly hold hdiutil's temporary volume, which
# fails its internal detach. Only that error is retried, on a fresh volume.
macos_create_disk_image() (
  local source=$1 image=$2 output=$3 status attempt=1 delay=5 max_attempts=3
  set -o pipefail
  while :; do
    if hdiutil create -verbose -nospotlight -fs HFS+ -volname 'Agent Queue' \
      -srcfolder "$source" -ov -format UDZO "$image" 2>&1 | tee "$output"; then
      return 0
    else
      status=$?
    fi
    grep -Fqx 'hdiutil: create failed - Resource busy' "$output" || return "$status"
    if [[ $attempt -ge $max_attempts ]]; then
      printf 'Disk image creation: Resource busy; exhausted %s attempts.\n' "$max_attempts" >&2
      return "$status"
    fi
    rm -f "$image" || return
    printf 'Disk image creation: Resource busy; retrying after %s seconds (attempt %s of %s).\n' "$delay" "$((attempt + 1))" "$max_attempts" >&2
    sleep "$delay" || return
    attempt=$((attempt + 1))
    delay=$((delay * 2))
  done
)

macos_verify_app_distribution() {
  local app=$1
  macos_verify_app_code "$app" || return
  macos_validate_ticket "$app" || return
  macos_assess_app "$app"
}

macos_verify_disk_image_code() {
  local image=$1 details
  codesign --verify --strict --test-requirement "$MACOS_SIGNING_REQUIREMENT" "$image" || return
  details=$(LC_ALL=C codesign --display --verbose=4 "$image" 2>&1) || return
  macos_verify_signer_details "$image" "$details" 0
}

macos_verify_disk_image() {
  local image=$1
  macos_verify_disk_image_code "$image" || return
  macos_validate_ticket "$image" || return
  spctl --assess --type open --context context:primary-signature --verbose=2 "$image" || return
  hdiutil verify "$image"
}

macos_package_app() (
  # The packaging worker owns only this temporary directory. Notary diagnostics
  # live elsewhere and survive failures, including Apple's first-time delays.
  local app=$1 destination=$2 version=$3 build_dmg=${BUILD_DMG:-1}
  local version_pattern='^[A-Za-z0-9][A-Za-z0-9.+_-]*$' staging base notary_archive
  [[ $version =~ $version_pattern && ( $build_dmg == 0 || $build_dmg == 1 ) ]] || {
    macos_signing_error 'Provide a filename-safe version and BUILD_DMG=0 or 1.'; return 1;
  }
  [[ -d $app && -f $app/Contents/MacOS/agent-heavy && -f $app/Contents/MacOS/agent-remote ]] || {
    macos_signing_error 'The prepared app and its bundled helpers are required.'; return 1;
  }
  if [[ $SIGNING_MODE == developer-id ]]; then
    macos_signing_validate_paths "$app" "$destination" || return
  fi
  staging=$(mktemp -d) || return
  trap 'rm -rf "$staging"' EXIT
  base="Agent-Queue-$version-universal"
  if [[ $SIGNING_MODE == developer-id ]]; then
    macos_signing_prepare_logs "$destination" || return
    macos_signing_operation notary-authentication macos_notary_preflight || return
  fi
  macos_sign_app_helpers "$app" || return
  macos_sign_code "$app" '' app || return
  if [[ $SIGNING_MODE == developer-id ]]; then
    notary_archive="$staging/$(macos_notary_archive_name app "$version")"
    ditto -c -k --sequesterRsrc --keepParent "$app" "$notary_archive" || return
    macos_notarize app "$notary_archive" || return
    rm "$notary_archive" || return
    macos_staple "$app" || return
    macos_assess_app "$app" || return
  fi
  macos_verify_app_code "$app" || return
  ditto -c -k --sequesterRsrc --keepParent "$app" "$staging/$base.zip" || return
  if [[ $build_dmg == 1 ]]; then
    macos_disk_image_source "$app" "$staging/image" || return
    sync || return
    macos_create_disk_image "$MACOS_DISK_IMAGE_SOURCE" "$staging/$base.dmg" "$staging/hdiutil-create.log" || return
    if [[ $SIGNING_MODE == developer-id ]]; then
      local image_signing_arguments=(--force --sign "$APPLE_SIGNING_IDENTITY" --timestamp --identifier io.went.agent-queue.disk-image)
      [[ -z ${APPLE_SIGNING_KEYCHAIN:-} ]] || image_signing_arguments+=(--keychain "$APPLE_SIGNING_KEYCHAIN")
      macos_signing_operation sign-dmg codesign "${image_signing_arguments[@]}" "$staging/$base.dmg" || return
      macos_signing_operation verify-dmg macos_verify_disk_image_code "$staging/$base.dmg" || return
      macos_notarize dmg "$staging/$base.dmg" || return
      macos_staple "$staging/$base.dmg" || return
      macos_verify_disk_image "$staging/$base.dmg" || return
    else
      hdiutil verify "$staging/$base.dmg" || return
    fi
  fi
  # No intermediate or unnotarized artifacts are published. Hash the final
  # stapled bytes, and only then copy the completed assets into the destination.
  (cd "$staging" && shasum -a 256 "$base.zip" > "$base.zip.sha256") || return
  if [[ $build_dmg == 1 ]]; then
    (cd "$staging" && shasum -a 256 "$base.dmg" > "$base.dmg.sha256") || return
  fi
  local evidence=()
  if [[ $SIGNING_MODE == developer-id ]]; then
    # Public record that Apple accepted each submission, bound to the final stapled bytes.
    local stage asset hash stages=(app)
    [[ $build_dmg == 0 ]] || stages+=(dmg)
    for stage in "${stages[@]}"; do
      [[ -f $MACOS_NOTARY_LOG_DIR/$stage.evidence.json ]] || { macos_signing_error "Missing $stage notarization evidence."; return 1; }
      asset="$base.zip"; [[ $stage == app ]] || asset="$base.dmg"
      hash=$(cd "$staging" && shasum -a 256 "$asset") || return
      jq -S --arg hash "${hash%% *}" '. + {completed_sha256:$hash}' "$MACOS_NOTARY_LOG_DIR/$stage.evidence.json" \
        > "$staging/$stage.evidence.json" || return
    done
    jq -S -s --arg team "$APPLE_TEAM_ID" --arg version "$version" '{schema:2, team:$team, version:$version, stages:.}' \
      "$staging"/*.evidence.json > "$staging/apple-notarization.json" || return
    evidence=("$staging/apple-notarization.json")
  fi
  mkdir -p "$destination" || return
  mv "$staging/$base.zip" "$staging/$base.zip.sha256" ${evidence[@]+"${evidence[@]}"} "$destination/" || return
  if [[ $build_dmg == 1 ]]; then
    mv "$staging/$base.dmg" "$staging/$base.dmg.sha256" "$destination/" || return
  fi
  printf 'Built %s\n' "$destination/$base.zip"
)

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
  set -euo pipefail
  case "${1:-}" in
    package)
      [[ $# == 4 ]] || { printf 'Usage: macos-signing.sh package APP DESTINATION VERSION\n' >&2; exit 2; }
      macos_signing_configure
      macos_package_app "$2" "$3" "$4"
      ;;
    verify-app)
      [[ $# == 3 ]] || { printf 'Usage: macos-signing.sh verify-app APP EXPECTED_TEAM\n' >&2; exit 2; }
      macos_signing_verification_configure "$3"
      macos_verify_app_distribution "$2"
      ;;
    verify-dmg)
      [[ $# == 3 ]] || { printf 'Usage: macos-signing.sh verify-dmg DISK_IMAGE EXPECTED_TEAM\n' >&2; exit 2; }
      macos_signing_verification_configure "$3"
      macos_verify_disk_image "$2"
      ;;
    *) printf 'Usage: macos-signing.sh {package|verify-app|verify-dmg} ...\n' >&2; exit 2 ;;
  esac
fi
