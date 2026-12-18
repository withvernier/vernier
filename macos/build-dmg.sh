#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
MACOS_DIR="$ROOT_DIR/macos"
APP_BUNDLE="$MACOS_DIR/build/Vernier.app"
DIST_DIR="$ROOT_DIR/dist"
VERSION="${VERSION:-$(git -C "$ROOT_DIR" describe --tags --always --dirty 2>/dev/null || echo dev)}"
ARCH="$(uname -m)"
DMG_NAME="Vernier-${VERSION}-${ARCH}.dmg"
DMG_PATH="$DIST_DIR/$DMG_NAME"
SIGN_IDENTITY="${DEVELOPER_ID:-}"
NOTARY_PROFILE="${NOTARY_PROFILE:-}"

if [[ ! -d "$APP_BUNDLE" ]]; then
  bash "$MACOS_DIR/build-app.sh"
fi

mkdir -p "$DIST_DIR"
STAGE_DIR="$(mktemp -d)"
trap 'rm -rf "$STAGE_DIR"' EXIT

echo "[1/3] Staging DMG layout (Vernier.app + Applications symlink)..."
cp -PR "$APP_BUNDLE" "$STAGE_DIR/Vernier.app"
ln -s /Applications "$STAGE_DIR/Applications"

echo "[2/3] Creating compressed UDZO disk image..."
rm -f "$DMG_PATH"
hdiutil create \
  -volname "Vernier" \
  -srcfolder "$STAGE_DIR" \
  -ov \
  -format UDZO \
  -imagekey zlib-level=9 \
  "$DMG_PATH" >/dev/null

if [[ -n "$SIGN_IDENTITY" ]]; then
  echo "[3/3] Signing DMG with Developer ID..."
  codesign --force --timestamp --sign "$SIGN_IDENTITY" "$DMG_PATH"
  if [[ -n "$NOTARY_PROFILE" ]]; then
    xcrun notarytool submit "$DMG_PATH" --keychain-profile "$NOTARY_PROFILE" --wait
    xcrun stapler staple "$DMG_PATH"
  fi
else
  echo "[3/3] Computing SHA-256 checksum..."
fi

(cd "$DIST_DIR" && shasum -a 256 "$DMG_NAME" > "${DMG_NAME}.sha256")
echo "Done: $DMG_PATH ($(du -sh "$DMG_PATH" | awk '{print $1}'))"
cat "${DMG_PATH}.sha256"
