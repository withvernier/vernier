#!/usr/bin/env bash
# Prepare and verify a sibling copy first, including its existing PostgreSQL runtime.
set -euo pipefail

SELF_SCRIPT="$(cd "$(dirname "$0")" && pwd)/$(basename "$0")"
ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
MACOS_DIR="$ROOT_DIR/macos"
APP_DST="${VERNIER_APP_DST:-/Applications/Vernier.app}"
BUNDLE_LLAMA="${BUNDLE_LLAMA:-1}"
BUNDLE_PLUGINS="${BUNDLE_PLUGINS:-1}"
OFFICIAL_PLUGINS_RAW="${OFFICIAL_PLUGINS:-office research jira telegram trace-import hindsight github confluence secret-scan mail}"
read -r -a OFFICIAL_PLUGINS_LIST <<< "$OFFICIAL_PLUGINS_RAW"
SIGN_IDENTITY="${DEVELOPER_ID:--}"
SKIP_BUILD=0
NO_LAUNCH=0
DETACHED_SWAP=0
BUILD_DIR=""
WAIT_PID="${VERNIER_WAIT_PID:-}"
WAIT_DESK_PID="${VERNIER_WAIT_DESK_PID:-}"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --skip-build) SKIP_BUILD=1; shift ;;
    --no-launch) NO_LAUNCH=1; shift ;;
    --detached-swap) DETACHED_SWAP=1; shift ;;
    --apply-swap) BUILD_DIR="${2:?Missing prepared directory}"; shift 2 ;;
    --app-dst) APP_DST="${2:?Missing destination}"; shift 2 ;;
    --wait-pid) WAIT_PID="${2:?Missing PID}"; shift 2 ;;
    --wait-desk-pid) WAIT_DESK_PID="${2:?Missing PID}"; shift 2 ;;
    *) echo "ERROR: unknown argument: $1" >&2; exit 2 ;;
  esac
done

source "$MACOS_DIR/scripts/build-common.sh"
source "$MACOS_DIR/scripts/app-destination.sh"
source "$MACOS_DIR/scripts/build-extensions.sh"
source "$MACOS_DIR/scripts/swift-sources.sh"
validate_app_version_env
APP_DST="$(resolve_app_destination "$APP_DST")"
PARENT="$(dirname "$APP_DST")"

cleanup_build_dir() {
  if [[ -n "${BUILD_DIR:-}" && -d "$BUILD_DIR" ]]; then
    reject_unsafe_rm_target "$BUILD_DIR" && rm -rf -- "$BUILD_DIR"
  fi
}

check_destination() {
  verify_vernier_bundle "$APP_DST"
  CURRENT_TEAM="$(signing_team "$APP_DST")"
  if [[ "$CURRENT_TEAM" != "not set" && ! "$CURRENT_TEAM" =~ ^[A-Z0-9]{10}$ ]]; then
    echo "Cannot determine the signing team of $APP_DST" >&2
    exit 1
  fi
  if [[ "$SIGN_IDENTITY" == "-" && ( "$CURRENT_TEAM" != "not set" || -d "$APP_DST/Contents/PlugIns" ) ]]; then
    echo "Refusing to replace signed Vernier or its extensions without DEVELOPER_ID." >&2
    exit 1
  fi
}

check_prepared() {
  local prepared="$BUILD_DIR/Vernier.app" team
  check_destination
  [[ "$(stat -f '%d:%i' "$APP_DST")" == "$(cat "$BUILD_DIR/original")" ]] || {
    echo "Vernier has changed since staging. Run the update again." >&2
    exit 1
  }
  verify_vernier_bundle "$prepared"
  codesign --verify --deep --strict "$prepared"
  if [[ -f "$prepared/Contents/Resources/plugins/SHA256SUMS" ]]; then
    (cd "$prepared/Contents" && shasum -a 256 -c Resources/plugins/SHA256SUMS >/dev/null)
  fi
  team="$(signing_team "$prepared")"
  if [[ "$CURRENT_TEAM" != "not set" && "$CURRENT_TEAM" != "$team" ]]; then
    echo "Refusing to change the signing team of Vernier." >&2
    exit 1
  fi
  if [[ "$SIGN_IDENTITY" != "-" ]]; then
    [[ "$team" =~ ^[A-Z0-9]{10}$ ]] || { echo "Missing Developer ID team." >&2; exit 1; }
    local group="$team.dev.vernier.desk.shared"
    verify_extension_signature "$prepared" "$group" 0
    verify_extension_signature "$prepared/Contents/PlugIns/VernierWidget.appex" "$group" 1
    verify_extension_signature "$prepared/Contents/PlugIns/VernierShare.appex" "$group" 1
  fi
  if [[ -d "$APP_DST/Contents/Resources/Metadata.appintents" &&
        ! -s "$prepared/Contents/Resources/Metadata.appintents/extract.actionsdata" ]]; then
    echo "Install full Xcode to retain Shortcuts metadata. Existing Vernier left intact." >&2
    exit 1
  fi
}

build_swift_shell() (
  local cache_dir="$MACOS_DIR/build" swift_sources swift_version sdk_path sdk_build processor bundle_id cache_key
  local xcode_version=""
  local archive="$cache_dir/sync-swift.tar" snapshot="$BUILD_DIR/swift-cache.tar" archive_tmp
  local sources=() artifacts=(MacOS/Vernier)
  swift_sources="$(list_swift_sources "$MACOS_DIR/Sources")"
  if [[ -z "$swift_sources" ]]; then
    echo "ERROR: no Swift source files found in $MACOS_DIR/Sources" >&2
    return 1
  fi
  while IFS= read -r src; do
    sources+=("$src")
  done <<< "$swift_sources"

  swift_version="$(swiftc --version 2>&1)"
  sdk_path="$(xcrun --sdk macosx --show-sdk-path)"
  sdk_build="$(xcrun --sdk macosx --show-sdk-build-version)"
  processor="$(xcrun --find appintentsmetadataprocessor 2>/dev/null || true)"
  bundle_id="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$CONTENTS/Info.plist")"
  if [[ -n "$processor" ]]; then
    xcode_version="$(xcodebuild -version)"
    artifacts+=(Resources/Metadata.appintents)
  fi
  cache_key="$(
    {
      printf '%s\n' "$SWIFT_TARGET" "$swift_version" "$sdk_path" "$sdk_build" "$processor" "$xcode_version" "$bundle_id" \
        "${SDKROOT:-}" "${TOOLCHAINS:-}" "${DEVELOPER_DIR:-}" "${SWIFT_EXEC:-}"
      shasum -a 256 "$SELF_SCRIPT" "$MACOS_DIR/scripts/build-common.sh" "$MACOS_DIR/scripts/extract-app-intents.sh" "${sources[@]}"
    } | shasum -a 256 | awk '{print $1}'
  )"

  # Take a snapshot so the key and artifacts come from the same atomic publication.
  if [[ -f "$archive" ]] && cp "$archive" "$snapshot" &&
     [[ "$(tar -xOf "$snapshot" swift.sha256)" == "$cache_key" ]] &&
     tar -xf "$snapshot" -C "$CONTENTS" "${artifacts[@]}" &&
     [[ -x "$MACOS_BIN" && ( -z "$processor" || -s "$RESOURCES/Metadata.appintents/extract.actionsdata" ) ]]; then
    echo "Swift shell and Shortcuts metadata inputs unchanged (skipping compilation)"
    return 0
  fi
  rm -rf "$MACOS_BIN" "$RESOURCES/Metadata.appintents"

  echo "Compiling the Swift shell and Shortcuts metadata..."
  compile_vernier_swift_shell "$MACOS_BIN" "${sources[@]}"
  bash "$MACOS_DIR/scripts/extract-app-intents.sh" "$MACOS_BIN" "$RESOURCES" "$SWIFT_TARGET" "${sources[@]}"

  if ! archive_tmp="$(mkdir -p "$cache_dir" && mktemp "$cache_dir/.sync-swift.XXXXXXXX")"; then
    echo "Warning: could not initialize the Swift build cache." >&2
    return 0
  fi
  trap 'rm -f "$archive_tmp"' EXIT
  printf '%s\n' "$cache_key" > "$BUILD_DIR/swift.sha256"
  if ! tar -cf "$archive_tmp" -C "$BUILD_DIR" swift.sha256 -C "$CONTENTS" "${artifacts[@]}" ||
     ! mv -f "$archive_tmp" "$archive"; then
    echo "Warning: could not publish the Swift build cache." >&2
  fi
)

apply_swap() {
  stop_bundle_processes "$APP_DST" "$WAIT_PID" "$WAIT_DESK_PID"
  # Both bundles are on the same volume. A failed exchange leaves the target untouched.
  atomic_swap_vernier_bundle "$APP_DST" "$BUILD_DIR/Vernier.app" "$(cat "$BUILD_DIR/original")"
  if [[ "$NO_LAUNCH" != "1" ]]; then
    env -u VRN_DESK_REPO -u VRN_DESK_URL open "$APP_DST"
  fi
}

if [[ -n "$BUILD_DIR" ]]; then
  # The detached worker only accepts our private sibling directory, never a loose binary.
  [[ "$BUILD_DIR" == "$PARENT"/.vernier-sync.???????? && -d "$BUILD_DIR" &&
     -O "$BUILD_DIR" && ! -L "$BUILD_DIR" && "$(dirname "$BUILD_DIR")" == "$PARENT" ]] || exit 2
  reject_unsafe_rm_target "$BUILD_DIR"
  check_prepared
  trap cleanup_build_dir EXIT
  apply_swap
  exit 0
fi

sync_official_plugins() {
  local plugin bin_src manifest_src sums_file="$RESOURCES/plugins/SHA256SUMS"
  [[ ! -L "$HELPERS/plugins" && ! -L "$RESOURCES/plugins" ]] || {
    echo "Refusing symlinked plugin directory inside bundle." >&2
    exit 1
  }
  if [[ "$BUNDLE_PLUGINS" != "1" ]]; then
    rm -rf "$HELPERS/plugins" "$RESOURCES/plugins"
    return 0
  fi
  if [[ ! -d "$ROOT_DIR/bin/plugins" && ! -d "$ROOT_DIR/plugins" ]]; then
    return 0
  fi
  rm -rf "$HELPERS/plugins" "$RESOURCES/plugins"
  mkdir -p "$HELPERS/plugins" "$RESOURCES/plugins"
  for plugin in "${OFFICIAL_PLUGINS_LIST[@]}"; do
    bin_src="$ROOT_DIR/bin/plugins/$plugin/vrn-plugin-$plugin"
    manifest_src="$ROOT_DIR/bin/plugins/$plugin/manifest.json"
    if [[ ! -f "$manifest_src" ]]; then
      manifest_src="$ROOT_DIR/plugins/$plugin/manifest.json"
    fi
    if [[ ! -x "$bin_src" || ! -f "$manifest_src" ]]; then
      echo "Missing official plugin artifacts for $plugin (run 'make build-plugins' or set BUNDLE_PLUGINS=0)." >&2
      exit 1
    fi
    mkdir -p "$HELPERS/plugins/$plugin" "$RESOURCES/plugins/$plugin"
    install -m 755 "$bin_src" "$HELPERS/plugins/$plugin/vrn-plugin-$plugin"
    install -m 644 "$manifest_src" "$RESOURCES/plugins/$plugin/manifest.json"
  done
  # Sign plugin Mach-O binaries bottom-up before generating sealed SHA256SUMS.
  sign_macho_tree_bottom_up "$HELPERS/plugins"
  (
    cd "$CONTENTS"
    {
      for plugin in "${OFFICIAL_PLUGINS_LIST[@]}"; do
        printf '%s\n' "Helpers/plugins/$plugin/vrn-plugin-$plugin"
        printf '%s\n' "Resources/plugins/$plugin/manifest.json"
      done
    } | LC_ALL=C sort | while IFS= read -r rel; do
      shasum -a 256 "$rel"
    done > "$sums_file"
  )
  chmod 644 "$sums_file"
}

if [[ ! -e "$APP_DST" ]]; then
  if [[ "$SKIP_BUILD" != 1 ]]; then
    (cd "$ROOT_DIR" && BUNDLE_LLAMA="$BUNDLE_LLAMA" BUNDLE_PLUGINS="$BUNDLE_PLUGINS" OFFICIAL_PLUGINS="$OFFICIAL_PLUGINS_RAW" make macos-app)
  fi
  export VERNIER_APP_DST="$APP_DST"
  if [[ "$NO_LAUNCH" == 1 ]]; then
    bash "$MACOS_DIR/install-app.sh" --no-launch
  else
    bash "$MACOS_DIR/install-app.sh"
  fi
  exit 0
fi

check_destination
if [[ -d "$APP_DST/Contents/Resources/Metadata.appintents" ]] &&
   ! xcrun --find appintentsmetadataprocessor >/dev/null 2>&1; then
  echo "Install full Xcode to retain Shortcuts metadata. Existing Vernier left intact." >&2
  exit 1
fi
if [[ "$SKIP_BUILD" != "1" ]]; then
  if [[ "$BUNDLE_PLUGINS" == "1" ]]; then
    (cd "$ROOT_DIR" && OFFICIAL_PLUGINS="$OFFICIAL_PLUGINS_RAW" make build-all)
  else
    (cd "$ROOT_DIR" && make build-core)
  fi
fi

BUILD_DIR="$(mktemp -d "$PARENT/.vernier-sync.XXXXXXXX")"
trap cleanup_build_dir EXIT
APP_BUNDLE="$BUILD_DIR/Vernier.app"
CONTENTS="$APP_BUNDLE/Contents"
HELPERS="$CONTENTS/Helpers"
RESOURCES="$CONTENTS/Resources"
MACOS_BIN="$CONTENTS/MacOS/Vernier"
stat -f '%d:%i' "$APP_DST" > "$BUILD_DIR/original"
# cp -c clones files on APFS and falls back to copying on other filesystems.
cp -cR "$APP_DST" "$APP_BUNDLE"
verify_vernier_bundle "$APP_BUNDLE"
rm -rf "$CONTENTS/PlugIns" "$RESOURCES/Metadata.appintents" "$CONTENTS/_CodeSignature"
rm -f "$MACOS_BIN" "$RESOURCES/Vernier.icns" "$RESOURCES/Localizable.xcstrings"
cp "$MACOS_DIR/Info.plist" "$CONTENTS/Info.plist"
apply_bundle_version_plist "$CONTENTS/Info.plist" "$APP_VERSION" "${BUILD_NUMBER:-}"
cp "$MACOS_DIR/Resources/Vernier.icns" "$RESOURCES/"
if [[ -f "$MACOS_DIR/Resources/Localizable.xcstrings" ]]; then
  cp "$MACOS_DIR/Resources/Localizable.xcstrings" "$RESOURCES/"
fi

build_swift_shell

for binary in vrn-desk vrn vrn-agent; do
  rm -f "$HELPERS/$binary"
  install -m 755 "$ROOT_DIR/bin/$binary" "$HELPERS/$binary"
  sign_item "$HELPERS/$binary"
done
sync_official_plugins
if [[ "$BUNDLE_LLAMA" == "1" ]]; then
  expected_llama_version="$(bash "$MACOS_DIR/scripts/bundle-llama.sh" --print-version)"
  if ! llama_stamp_matches "$HELPERS/llama" "$expected_llama_version" "$RESOURCES"; then
    [[ ! -L "$HELPERS/llama" ]] || exit 1
    bash "$MACOS_DIR/scripts/bundle-llama.sh" "$HELPERS/llama"
    relocate_llama_stamp "$HELPERS/llama" "$RESOURCES"
    sign_macho_tree_bottom_up "$HELPERS/llama"
  fi
fi
if [[ "$SIGN_IDENTITY" == "-" ]]; then
  sign_item "$MACOS_BIN"
  sign_item "$APP_BUNDLE"
else
  sign_with_extensions
fi
check_prepared

if [[ "$DETACHED_SWAP" == "1" ]]; then
  python3 - "$SELF_SCRIPT" "$BUILD_DIR" "$APP_DST" "$NO_LAUNCH" "$WAIT_PID" "$WAIT_DESK_PID" <<'PY'
import subprocess, sys
script, stage, target, no_launch, wait_pid, desk_pid = sys.argv[1:]
cmd = ["/bin/bash", script, "--apply-swap", stage, "--app-dst", target]
if no_launch == "1":
    cmd.append("--no-launch")
if wait_pid:
    cmd.extend(["--wait-pid", wait_pid])
if desk_pid:
    cmd.extend(["--wait-desk-pid", desk_pid])
subprocess.Popen(cmd, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                 stderr=subprocess.DEVNULL, start_new_session=True)
PY
  trap - EXIT
  echo "Scheduled verified update of $APP_DST"
  exit 0
fi

apply_swap
echo "Synced: $APP_DST"
