#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
MACOS_DIR="$ROOT_DIR/macos"
source "$MACOS_DIR/scripts/build-common.sh"
BUILD_DIR="$MACOS_DIR/build"
APP_BUNDLE="$BUILD_DIR/Vernier.app"
CONTENTS="$APP_BUNDLE/Contents"
MACOS_BIN="$CONTENTS/MacOS/Vernier"
HELPERS="$CONTENTS/Helpers"
RESOURCES="$CONTENTS/Resources"

BUNDLE_POSTGRES="${BUNDLE_POSTGRES:-1}"
BUNDLE_LLAMA="${BUNDLE_LLAMA:-1}"
BUNDLE_PLUGINS="${BUNDLE_PLUGINS:-1}"
OFFICIAL_PLUGINS_RAW="${OFFICIAL_PLUGINS:-office research jira telegram trace-import hindsight github confluence secret-scan mail}"
read -r -a OFFICIAL_PLUGINS_LIST <<< "$OFFICIAL_PLUGINS_RAW"
SIGN_IDENTITY="${DEVELOPER_ID:--}"

validate_app_version_env

should_bundle_plugins() {
  [[ "$BUNDLE_PLUGINS" == "1" ]] || return 1
  [[ -d "$ROOT_DIR/plugins" || -d "$ROOT_DIR/bin/plugins" ]] || return 1
}

plugins_built() {
  local plugin
  for plugin in "${OFFICIAL_PLUGINS_LIST[@]}"; do
    [[ -x "$ROOT_DIR/bin/plugins/$plugin/vrn-plugin-$plugin" ]] || return 1
    [[ -f "$ROOT_DIR/bin/plugins/$plugin/manifest.json" || -f "$ROOT_DIR/plugins/$plugin/manifest.json" ]] || return 1
  done
}

stage_official_plugins() {
  local plugin bin_src manifest_src
  [[ ! -L "$HELPERS/plugins" && ! -L "$RESOURCES/plugins" ]] || {
    echo "ERROR: refusing symlinked plugin staging directory" >&2
    exit 1
  }
  mkdir -p "$HELPERS/plugins" "$RESOURCES/plugins"
  for plugin in "${OFFICIAL_PLUGINS_LIST[@]}"; do
    bin_src="$ROOT_DIR/bin/plugins/$plugin/vrn-plugin-$plugin"
    manifest_src="$ROOT_DIR/bin/plugins/$plugin/manifest.json"
    if [[ ! -f "$manifest_src" ]]; then
      manifest_src="$ROOT_DIR/plugins/$plugin/manifest.json"
    fi
    if [[ ! -x "$bin_src" || ! -f "$manifest_src" ]]; then
      echo "ERROR: missing official plugin artifacts for $plugin (expected $bin_src and manifest.json)" >&2
      exit 1
    fi
    mkdir -p "$HELPERS/plugins/$plugin" "$RESOURCES/plugins/$plugin"
    install -m 755 "$bin_src" "$HELPERS/plugins/$plugin/vrn-plugin-$plugin"
    install -m 644 "$manifest_src" "$RESOURCES/plugins/$plugin/manifest.json"
  done
}

write_bundle_plugin_checksums() {
  local sums_file="$RESOURCES/plugins/SHA256SUMS" plugin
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

echo "[1/6] Ensuring Vernier Go binaries are built..."
if [[ ! -x "$ROOT_DIR/bin/vrn-desk" || ! -x "$ROOT_DIR/bin/vrn" || ! -x "$ROOT_DIR/bin/vrn-agent" ]]; then
  (cd "$ROOT_DIR" && make build-core)
fi
if should_bundle_plugins && ! plugins_built; then
  (cd "$ROOT_DIR" && OFFICIAL_PLUGINS="$OFFICIAL_PLUGINS_RAW" make build-plugins)
fi

echo "[2/6] Preparing macOS app icon..."
ICON_FILE="$MACOS_DIR/Resources/Vernier.icns"
if [[ ! -f "$ICON_FILE" ]]; then
  mkdir -p "$MACOS_DIR/Resources" "$BUILD_DIR"
  swift "$MACOS_DIR/scripts/generate-icon.swift" "$BUILD_DIR/Vernier.iconset"
  iconutil -c icns "$BUILD_DIR/Vernier.iconset" -o "$ICON_FILE"
  rm -rf "$BUILD_DIR/Vernier.iconset"
fi

echo "[3/6] Assembling Vernier.app bundle..."
rm -rf "$APP_BUNDLE"
mkdir -p "$CONTENTS/MacOS" "$HELPERS" "$RESOURCES"
cp "$MACOS_DIR/Info.plist" "$CONTENTS/Info.plist"
apply_bundle_version_plist "$CONTENTS/Info.plist" "$APP_VERSION" "${BUILD_NUMBER:-}"
cp "$ICON_FILE" "$RESOURCES/Vernier.icns"
if [[ -f "$MACOS_DIR/Resources/Localizable.xcstrings" ]]; then
  cp "$MACOS_DIR/Resources/Localizable.xcstrings" "$RESOURCES/Localizable.xcstrings"
fi
cp "$ROOT_DIR/bin/vrn-desk" "$HELPERS/vrn-desk"
cp "$ROOT_DIR/bin/vrn" "$HELPERS/vrn"
cp "$ROOT_DIR/bin/vrn-agent" "$HELPERS/vrn-agent"
chmod 755 "$HELPERS/vrn-desk" "$HELPERS/vrn" "$HELPERS/vrn-agent"

if should_bundle_plugins; then
  # Official plugin Mach-O binaries live under Contents/Helpers/plugins/<id>/
  # and metadata under Contents/Resources/plugins/ to avoid APFS collision with
  # Apple's reserved Contents/PlugIns (.appex) directory.
  stage_official_plugins
elif [[ "$BUNDLE_PLUGINS" != "1" ]]; then
  echo "Skipping bundled official plugins (BUNDLE_PLUGINS=0)."
else
  echo "Skipping bundled official plugins (no plugins/ or bin/plugins/ directory)."
fi

if [[ "$BUNDLE_POSTGRES" == "1" ]]; then
  echo "[4/6] Bundling relocatable PostgreSQL 17 runtime..."
  bash "$MACOS_DIR/scripts/bundle-postgres.sh" "$HELPERS/postgres"
  if [[ -d "$HELPERS/postgres/share" && ! -L "$HELPERS/postgres/share" ]]; then
    rm -rf "$RESOURCES/postgres-share"
    mv "$HELPERS/postgres/share" "$RESOURCES/postgres-share"
    ln -s "../../Resources/postgres-share" "$HELPERS/postgres/share"
  fi
else
  echo "[4/6] Skipping bundled PostgreSQL 17 (BUNDLE_POSTGRES=0; runtime resolver will use system/cached PG17)."
fi

if [[ "$BUNDLE_LLAMA" == "1" ]]; then
  echo "[4b/6] Bundling relocatable llama-server runtime..."
  bash "$MACOS_DIR/scripts/bundle-llama.sh" "$HELPERS/llama"
  relocate_llama_stamp "$HELPERS/llama" "$RESOURCES"
else
  echo "[4b/6] Skipping bundled llama-server (BUNDLE_LLAMA=0; runtime resolver will use system/cached llama-server)."
fi

echo "[5/6] Compiling native Swift 6 AppKit shell ($SWIFT_TARGET)..."
source "$MACOS_DIR/scripts/swift-sources.sh"
SWIFT_SOURCES=()
while IFS= read -r src; do
  [[ -n "$src" ]] && SWIFT_SOURCES+=("$src")
done < <(list_swift_sources "$MACOS_DIR/Sources")
if [[ ${#SWIFT_SOURCES[@]} -eq 0 ]]; then
  echo "ERROR: no Swift source files found in $MACOS_DIR/Sources" >&2
  exit 1
fi
compile_vernier_swift_shell "$MACOS_BIN" "${SWIFT_SOURCES[@]}"

if [[ -f "$MACOS_DIR/scripts/extract-app-intents.sh" ]]; then
  bash "$MACOS_DIR/scripts/extract-app-intents.sh" "$MACOS_BIN" "$RESOURCES" "$SWIFT_TARGET" "${SWIFT_SOURCES[@]}"
fi

echo "[6/6] Signing Vernier.app bottom-up (identity: $SIGN_IDENTITY)..."
sign_macho_tree_bottom_up "$HELPERS"
if should_bundle_plugins; then
  # Compute plugin checksums after Mach-O signing and before sealing the app bundle.
  write_bundle_plugin_checksums
fi

# 3. Sign nested extensions before sealing the host with the same App Group.
if [[ "$SIGN_IDENTITY" == "-" ]]; then
  echo "Local ad-hoc build: skipping Widget and Share (no App Group)."
  sign_item "$MACOS_BIN"
  sign_item "$APP_BUNDLE"
else
  source "$MACOS_DIR/scripts/build-extensions.sh"
  sign_with_extensions
fi

codesign --verify --deep --strict "$APP_BUNDLE"
if should_bundle_plugins; then
  (cd "$CONTENTS" && shasum -a 256 -c Resources/plugins/SHA256SUMS >/dev/null)
fi
if [[ "$BUNDLE_POSTGRES" == "1" ]]; then
  bash "$MACOS_DIR/scripts/test-bundle-postgres.sh" "$HELPERS/postgres"
fi

echo "Done: $APP_BUNDLE ($(du -sh "$APP_BUNDLE" | awk '{print $1}'))"
