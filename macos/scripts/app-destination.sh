#!/usr/bin/env bash
# Shared destination validation and process selection for install and sync.

resolve_app_destination() {
  local target="$1"
  case "$target" in
    /*.app) ;;
    *) echo "VERNIER_APP_DST must be an absolute path ending in .app" >&2; return 1 ;;
  esac
  if [[ -L "$target" || "$target" == *$'\n'* || "$target" == *$'\r'* ]]; then
    echo "Invalid Vernier app destination: $target" >&2
    return 1
  fi
  python3 - "$target" <<'PY'
import os
import sys
parent, name = os.path.split(sys.argv[1])
print(os.path.join(os.path.realpath(parent), name))
PY
}

verify_vernier_bundle() {
  local app="$1" path
  for path in "$app" "$app/Contents" "$app/Contents/MacOS" "$app/Contents/Helpers" "$app/Contents/Resources"; do
    if [[ -L "$path" || ! -d "$path" ]]; then
      echo "Expected a Vernier application bundle: $app" >&2
      return 1
    fi
  done
  local info="$app/Contents/Info.plist"
  local executable="$app/Contents/MacOS/Vernier"
  local desk="$app/Contents/Helpers/vrn-desk"
  if [[ -L "$info" || -L "$executable" || ! -x "$executable" || -L "$desk" || ! -x "$desk" ||
        "$(/usr/libexec/PlistBuddy -c 'Print CFBundleIdentifier' "$info" 2>/dev/null)" != dev.vernier.desk ]]; then
    echo "Expected a Vernier application bundle: $app" >&2
    return 1
  fi
}

bundle_process_ids() {
  local target="$1" status=0 result
  [[ -f "$target" ]] || return 0
  result="$(lsof -a -d txt -Fp -- "$target" 2>&1)" || status=$?
  if [[ "$status" == 1 && -z "$result" ]]; then return 0; fi
  if [[ "$status" != 0 ]]; then
    printf 'Unable to inspect processes for %s: %s\n' "$target" "$result" >&2
    return 1
  fi
  printf '%s\n' "$result" | sed -n 's/^p\([1-9][0-9]*\)$/\1/p'
}

wait_for_bundle_pid() {
  local target="$1" pid="$2" delay="$3" attempt ids
  [[ "$pid" =~ ^[1-9][0-9]*$ ]] || return 0
  for ((attempt=0; attempt<delay; attempt++)); do
    ids="$(bundle_process_ids "$target")" || return 1
    if ! grep -Fxq "$pid" <<<"$ids"; then return 0; fi
    sleep 0.1
  done
}

stop_bundle_processes() {
  local app="$1" app_bin="$1/Contents/MacOS/Vernier" desk_bin="$1/Contents/Helpers/vrn-desk"
  local target ids pid attempt
  wait_for_bundle_pid "$app_bin" "${2:-}" 40 || return 1
  wait_for_bundle_pid "$desk_bin" "${3:-}" 30 || return 1
  for target in "$app_bin" "$desk_bin"; do
    ids="$(bundle_process_ids "$target")" || return 1
    for pid in $ids; do
      kill -TERM "$pid" 2>/dev/null || true
    done
    for ((attempt=0; attempt<50 && ${#ids}>0; attempt++)); do
      sleep 0.1
      ids="$(bundle_process_ids "$target")" || return 1
    done
    if [[ -n "$ids" ]]; then
      printf 'The process for %s is still running; left %s in place\n' "$target" "$app" >&2
      return 1
    fi
  done
}
