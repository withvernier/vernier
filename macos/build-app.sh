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
SIGN_IDENTITY="${DEVELOPER_ID:--}"

validate_app_version_env

echo "[1/6] Ensuring Vernier Go binaries are built..."
if [[ ! -x "$ROOT_DIR/bin/vrn-desk" || ! -x "$ROOT_DIR/bin/vrn" || ! -x "$ROOT_DIR/bin/vrn-agent" ]]; then
  (cd "$ROOT_DIR" && make build)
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
if [[ "$BUNDLE_POSTGRES" == "1" ]]; then
  bash "$MACOS_DIR/scripts/test-bundle-postgres.sh" "$HELPERS/postgres"
fi

echo "Done: $APP_BUNDLE ($(du -sh "$APP_BUNDLE" | awk '{print $1}'))"
