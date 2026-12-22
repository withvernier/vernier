#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
MACOS_DIR="$ROOT_DIR/macos"
APP_BUNDLE="$MACOS_DIR/build/Vernier.app"
DIST_DIR="$ROOT_DIR/dist"
SEMVER_RE='^v?[0-9]+\.[0-9]+\.[0-9]+([.-][0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$'
if [[ -z "${VERSION:-}" ]]; then
  _git_desc="$(git -C "$ROOT_DIR" describe --tags --dirty 2>/dev/null || true)"
  if [[ "$_git_desc" =~ $SEMVER_RE ]]; then
    VERSION="$_git_desc"
  else
    _git_sha="$(git -C "$ROOT_DIR" describe --always --dirty --exclude '*' 2>/dev/null || true)"
    if [[ -n "$_git_sha" ]]; then
      VERSION="0.0.0-dev.${_git_sha}"
    else
      VERSION="0.0.0-dev"
    fi
  fi
fi
if [[ ! "$VERSION" =~ $SEMVER_RE ]]; then
  echo "Invalid release version: $VERSION (expected semver like v1.2.3 or 1.2.3-rc.1)" >&2
  exit 1
fi
if [[ -n "${BUILD_NUMBER:-}" && ! "$BUILD_NUMBER" =~ ^[0-9]+(\.[0-9]+)*$ ]]; then
  echo "Invalid build number: $BUILD_NUMBER (expected numeric CFBundleVersion like 42 or 1.2.3)" >&2
  exit 1
fi
ARCH="$(uname -m)"
DMG_NAME="Vernier-${VERSION}-${ARCH}.dmg"
SIGN_IDENTITY="${DEVELOPER_ID:-}"
NOTARY_PROFILE="${NOTARY_PROFILE:-}"

RELEASE_PROFILE="${VERNIER_RELEASE_PROFILE:-local}"
case "$RELEASE_PROFILE" in
  local) ;;
  public)
    if [[ "$SIGN_IDENTITY" != "Developer ID Application: "* || -z "$NOTARY_PROFILE" ]]; then
      echo "Public macOS release requires DEVELOPER_ID and NOTARY_PROFILE" >&2
      exit 1
    fi ;;
  *) echo "VERNIER_RELEASE_PROFILE must be local or public" >&2; exit 2 ;;
esac

if [[ ! -d "$APP_BUNDLE" ]]; then
  VERSION="$VERSION" bash "$MACOS_DIR/build-app.sh"
fi

if [[ "$RELEASE_PROFILE" == public ]]; then
  codesign --verify --deep --strict "$APP_BUNDLE"
  codesign --display --verbose=4 "$APP_BUNDLE" 2>&1 | grep -Fx "Authority=$SIGN_IDENTITY" >/dev/null
fi

mkdir -p "$DIST_DIR"
WORK_DIR="$(mktemp -d "$DIST_DIR/.dmg.XXXXXX")"
trap 'rm -rf "$WORK_DIR"' EXIT
STAGE_DIR="$WORK_DIR/layout"
DMG_PATH="$WORK_DIR/$DMG_NAME"
mkdir "$STAGE_DIR"

echo "[1/3] Staging DMG layout (Vernier.app + Applications symlink)..."
cp -PR "$APP_BUNDLE" "$STAGE_DIR/Vernier.app"
ln -s /Applications "$STAGE_DIR/Applications"

echo "[2/3] Creating compressed UDZO disk image..."
hdiutil_status=0
for attempt in 1 2 3 4; do
  rm -f "$DMG_PATH"
  if hdiutil create \
    -volname "Vernier" \
    -srcfolder "$STAGE_DIR" \
    -ov \
    -format UDZO \
    -imagekey zlib-level=9 \
    "$DMG_PATH" >/dev/null; then
    hdiutil_status=0
    break
  else
    hdiutil_status=$?
    echo "hdiutil create attempt ${attempt}/4 failed (exit ${hdiutil_status})" >&2
    if [[ "$attempt" -lt 4 ]]; then
      sleep $((attempt * 3))
    fi
  fi
done
if [[ "$hdiutil_status" -ne 0 ]]; then
  echo "hdiutil create failed after 4 attempts (exit ${hdiutil_status})" >&2
  exit "$hdiutil_status"
fi

if [[ -n "$SIGN_IDENTITY" && "$SIGN_IDENTITY" != "-" ]]; then
  echo "[3/3] Signing DMG with Developer ID..."
  codesign --force --timestamp --sign "$SIGN_IDENTITY" "$DMG_PATH"
  if [[ -n "$NOTARY_PROFILE" ]]; then
    notary_args=(--keychain-profile "$NOTARY_PROFILE" --wait --output-format json)
    if [[ -n "${NOTARY_KEYCHAIN:-}" ]]; then notary_args+=(--keychain "$NOTARY_KEYCHAIN"); fi
    result="$(xcrun notarytool submit "$DMG_PATH" "${notary_args[@]}")"
    printf '%s' "$result" | python3 -c 'import json, sys; result = json.load(sys.stdin); sys.exit(0 if result.get("status") == "Accepted" else "Notarization was not accepted")'
    xcrun stapler staple "$DMG_PATH"
    xcrun stapler validate "$DMG_PATH"
  fi
else
  echo "[3/3] Computing SHA-256 checksum..."
fi

if [[ "$RELEASE_PROFILE" == public ]]; then
  codesign --verify --strict "$DMG_PATH"
  codesign --display --verbose=4 "$DMG_PATH" 2>&1 | grep -Fx "Authority=$SIGN_IDENTITY" >/dev/null
fi

(cd "$WORK_DIR" && shasum -a 256 "$DMG_NAME" > "${DMG_NAME}.sha256")
mv -f "$DMG_PATH" "${DMG_PATH}.sha256" "$DIST_DIR/"
echo "Done: $DIST_DIR/$DMG_NAME ($(du -sh "$DIST_DIR/$DMG_NAME" | awk '{print $1}'))"
cat "$DIST_DIR/${DMG_NAME}.sha256"
