#!/usr/bin/env bash
# Fast incremental sync for /Applications/Vernier.app during active development.
# Rebuilds WebUI + Go binaries + Swift shell and updates them in-place WITHOUT
# touching Contents/Helpers/postgres/ (~5 seconds end-to-end).
set -euo pipefail

SELF_SCRIPT="$(cd "$(dirname "$0")" && pwd)/$(basename "$0")"
ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
MACOS_DIR="$ROOT_DIR/macos"
APP_DST="${VERNIER_APP_DST:-/Applications/Vernier.app}"
BUNDLE_LLAMA="${BUNDLE_LLAMA:-1}"
SIGN_IDENTITY="${DEVELOPER_ID:--}"
ARCH="$(uname -m)"
SWIFT_TARGET="${ARCH}-apple-macosx14.0"

SKIP_BUILD=0
NO_LAUNCH=0
DETACHED_SWAP=0
APPLY_SWAP=0
STAGE_BIN=""
WAIT_PID="${VERNIER_WAIT_PID:-}"
WAIT_DESK_PID="${VERNIER_WAIT_DESK_PID:-}"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --skip-build) SKIP_BUILD=1; shift ;;
    --no-launch) NO_LAUNCH=1; shift ;;
    --detached-swap) DETACHED_SWAP=1; shift ;;
    --apply-swap) APPLY_SWAP=1; shift ;;
    --stage-bin)
      [[ $# -ge 2 ]] || { echo "ERROR: --stage-bin requires a path" >&2; exit 2; }
      STAGE_BIN="$2"; shift 2 ;;
    --app-dst)
      [[ $# -ge 2 ]] || { echo "ERROR: --app-dst requires a path" >&2; exit 2; }
      APP_DST="$2"; shift 2 ;;
    --wait-pid)
      [[ $# -ge 2 ]] || { echo "ERROR: --wait-pid requires a PID" >&2; exit 2; }
      WAIT_PID="$2"; shift 2 ;;
    --wait-desk-pid)
      [[ $# -ge 2 ]] || { echo "ERROR: --wait-desk-pid requires a PID" >&2; exit 2; }
      WAIT_DESK_PID="$2"; shift 2 ;;
    *)
      echo "ERROR: unknown argument: $1" >&2
      exit 2 ;;
  esac
done

is_positive_pid() {
  [[ "$1" =~ ^[1-9][0-9]*$ ]]
}

find_pids_by_exact_substring() {
  local needle="$1"
  ps -axo pid=,command= | awk -v target="$needle" -v self="$$" '
    {
      pid = $1
      if (pid == self) next
      sub(/^[[:space:]]*[0-9]+[[:space:]]+/, "", $0)
      if (index($0, target) > 0) print pid
    }
  '
}

wait_for_pid_exit() {
  local pid="$1"
  local grace_tenths="$2"
  local max_tenths="$3"
  local i=0
  is_positive_pid "$pid" || return 0
  while kill -0 "$pid" 2>/dev/null; do
    if (( i == grace_tenths )); then
      kill -TERM "$pid" 2>/dev/null || true
    elif (( i >= max_tenths )); then
      kill -KILL "$pid" 2>/dev/null || true
      break
    fi
    sleep 0.1
    (( i += 1 ))
  done
}

stop_bundle_processes() {
  local app_bin="$APP_DST/Contents/MacOS/Vernier"
  local desk_bin="$APP_DST/Contents/Helpers/vrn-desk"

  # 1. Wait for caller-reported PIDs (Vernier.app shuts down vrn-desk cleanly via applicationWillTerminate).
  if is_positive_pid "$WAIT_PID"; then
    wait_for_pid_exit "$WAIT_PID" 40 80
  fi
  if is_positive_pid "$WAIT_DESK_PID"; then
    wait_for_pid_exit "$WAIT_DESK_PID" 30 60
  fi

  # 2. Ensure no remaining Vernier.app or bundled vrn-desk processes still hold binaries open.
  local pid
  for target in "$app_bin" "$desk_bin"; do
    while IFS= read -r pid; do
      is_positive_pid "$pid" || continue
      kill -TERM "$pid" 2>/dev/null || true
    done < <(find_pids_by_exact_substring "$target")
  done

  local i=0
  while (( i < 50 )); do
    local alive=0
    for target in "$app_bin" "$desk_bin"; do
      if [[ -n "$(find_pids_by_exact_substring "$target")" ]]; then
        alive=1
        break
      fi
    done
    (( alive == 0 )) && break
    sleep 0.1
    (( i += 1 ))
  done

  for target in "$app_bin" "$desk_bin"; do
    while IFS= read -r pid; do
      is_positive_pid "$pid" || continue
      kill -KILL "$pid" 2>/dev/null || true
    done < <(find_pids_by_exact_substring "$target")
  done
}

sign_item() {
  local target="$1"
  if [[ "$SIGN_IDENTITY" == "-" ]]; then
    codesign --force --sign - "$target"
  else
    codesign --force --options runtime --timestamp --sign "$SIGN_IDENTITY" "$target"
  fi
}

install_binary_atomic() {
  local src="$1"
  local dst="$2"
  local tmp="${dst}.tmp.$$"
  cp "$src" "$tmp"
  chmod 755 "$tmp"
  mv -f "$tmp" "$dst"
}

swap_and_sign() {
  local stage_bin="$1"
  STAGE_BIN="$stage_bin"
  trap 'rm -f "${STAGE_BIN:-}"' EXIT

  stop_bundle_processes

  mkdir -p "$APP_DST/Contents/MacOS" "$APP_DST/Contents/Helpers" "$APP_DST/Contents/Resources"
  cp "$MACOS_DIR/Info.plist" "$APP_DST/Contents/Info.plist"
  cp "$MACOS_DIR/Resources/Vernier.icns" "$APP_DST/Contents/Resources/Vernier.icns"

  install_binary_atomic "$stage_bin" "$APP_DST/Contents/MacOS/Vernier"
  rm -f "$stage_bin"

  install_binary_atomic "$ROOT_DIR/bin/vrn-desk" "$APP_DST/Contents/Helpers/vrn-desk"
  install_binary_atomic "$ROOT_DIR/bin/vrn" "$APP_DST/Contents/Helpers/vrn"
  install_binary_atomic "$ROOT_DIR/bin/vrn-agent" "$APP_DST/Contents/Helpers/vrn-agent"

  if [[ "$BUNDLE_LLAMA" == "1" && ! -x "$APP_DST/Contents/Helpers/llama/llama-server" ]]; then
    bash "$MACOS_DIR/scripts/bundle-llama.sh" "$APP_DST/Contents/Helpers/llama"
    while IFS= read -r -d '' lib_path; do
      if file -b "$lib_path" | grep -q "Mach-O"; then
        sign_item "$lib_path"
      fi
    done < <(find "$APP_DST/Contents/Helpers/llama" -type f \( -name "*.dylib" -o -name "*.so" \) -print0)
    while IFS= read -r -d '' bin_path; do
      case "$bin_path" in
        *.dylib|*.so) continue ;;
      esac
      if file -b "$bin_path" | grep -q "Mach-O"; then
        sign_item "$bin_path"
      fi
    done < <(find "$APP_DST/Contents/Helpers/llama" -type f -perm -111 -print0)
  fi

  # Bottom-up signing: helpers -> main binary -> outer .app bundle (without --deep).
  sign_item "$APP_DST/Contents/Helpers/vrn-desk"
  sign_item "$APP_DST/Contents/Helpers/vrn"
  sign_item "$APP_DST/Contents/Helpers/vrn-agent"
  sign_item "$APP_DST/Contents/MacOS/Vernier"
  sign_item "$APP_DST"

  if [[ "$NO_LAUNCH" != "1" ]]; then
    open "$APP_DST"
  fi
}

if [[ "$APPLY_SWAP" == "1" ]]; then
  if [[ -z "$STAGE_BIN" || ! -f "$STAGE_BIN" ]]; then
    echo "ERROR: staged binary not found: $STAGE_BIN" >&2
    exit 1
  fi
  swap_and_sign "$STAGE_BIN"
  exit 0
fi

# If target Vernier.app does not exist yet, fall back to full install
if [[ ! -d "$APP_DST/Contents/MacOS" ]]; then
  echo "No existing $APP_DST found — running full macos-install..."
  (cd "$ROOT_DIR" && make macos-install)
  exit 0
fi

if [[ "$SKIP_BUILD" != "1" ]]; then
  echo "[1/4] Building WebUI + Go binaries..."
  (cd "$ROOT_DIR" && make web-build build)
fi

echo "[2/4] Compiling Swift 6 shell ($SWIFT_TARGET)..."
shopt -s nullglob
SWIFT_SOURCES=("$MACOS_DIR"/Sources/*.swift)
shopt -u nullglob
if [[ ${#SWIFT_SOURCES[@]} -eq 0 ]]; then
  echo "ERROR: no Swift source files found in $MACOS_DIR/Sources" >&2
  exit 1
fi

STAGE_BIN="$(mktemp -t vernier-shell)"
trap 'rm -f "$STAGE_BIN"' EXIT
swiftc \
  -O \
  -parse-as-library \
  -target "$SWIFT_TARGET" \
  -framework AppKit \
  -framework WebKit \
  -framework UserNotifications \
  "${SWIFT_SOURCES[@]}" \
  -o "$STAGE_BIN"

if [[ "$DETACHED_SWAP" == "1" ]]; then
  echo "[3/4] Scheduling detached in-place swap & relaunch for $APP_DST..."
  trap - EXIT
  python3 - "$SELF_SCRIPT" "$STAGE_BIN" "$APP_DST" "$NO_LAUNCH" "$WAIT_PID" "$WAIT_DESK_PID" <<'PY'
import subprocess, sys

self_script, stage_bin, app_dst, no_launch, wait_pid, wait_desk_pid = sys.argv[1:7]
cmd = [
    "/bin/bash",
    self_script,
    "--apply-swap",
    "--stage-bin",
    stage_bin,
    "--app-dst",
    app_dst,
]
if no_launch == "1":
    cmd.append("--no-launch")
if wait_pid:
    cmd.extend(["--wait-pid", wait_pid])
if wait_desk_pid:
    cmd.extend(["--wait-desk-pid", wait_desk_pid])

subprocess.Popen(
    cmd,
    stdin=subprocess.DEVNULL,
    stdout=subprocess.DEVNULL,
    stderr=subprocess.DEVNULL,
    start_new_session=True,
)
PY
  echo "Scheduled swap & relaunch for $APP_DST"
  exit 0
fi

echo "[3/4] Updating $APP_DST in-place (preserving bundled PostgreSQL)..."
echo "[4/4] Re-signing and launching $APP_DST..."
swap_and_sign "$STAGE_BIN"
echo "Synced: $APP_DST"
