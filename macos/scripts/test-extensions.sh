#!/usr/bin/env bash
set -euo pipefail

MACOS_DIR="$(cd "$(dirname "$0")/.." && pwd)"
SWIFT_TARGET="$(uname -m)-apple-macosx14.0"
BUILD_DIR="$(mktemp -d "${TMPDIR:-/tmp}/vrn-extensions.XXXXXX")"
trap 'rm -rf "$BUILD_DIR"' EXIT
CONTENTS="$BUILD_DIR/Vernier.app/Contents"
SIGN_IDENTITY=-
source "$MACOS_DIR/scripts/build-extensions.sh"
mkdir -p "$CONTENTS"
cp "$MACOS_DIR/Info.plist" "$CONTENTS/"
extension_entitlements "$BUILD_DIR/test.entitlements" "" 1
build_extension Widget "" "$BUILD_DIR/test.entitlements"
build_extension Share "" "$BUILD_DIR/test.entitlements"

group="ABCDEFGHIJ.dev.vernier.desk.shared"
for sandbox in 0 1; do
  extension_entitlements "$BUILD_DIR/release.entitlements" "$group" "$sandbox"
  [[ "$(/usr/libexec/PlistBuddy -c 'Print :com.apple.security.application-groups:0' "$BUILD_DIR/release.entitlements")" == "$group" ]]
done
widget="$CONTENTS/PlugIns/VernierWidget.appex"
if verify_extension_signature "$widget" "$group" 1 2>/dev/null; then
  echo "An ad-hoc signature passed the release team check" >&2
  exit 1
fi
plutil -replace CFBundleVersion -string 999 "$widget/Contents/Info.plist"
if verify_extension_signature "$widget" "" 1 2>/dev/null; then
  echo "Signature check accepted a modified Info.plist" >&2
  exit 1
fi
echo "PASS signed extensions, App Group entitlement generation and rejection of wrong team or modified bundle"

swiftc -warnings-as-errors -parse-as-library -target "$SWIFT_TARGET" \
  "$MACOS_DIR/Sources/VernierExtensionData.swift" "$MACOS_DIR/Sources/VernierExtensions.swift" \
  "$MACOS_DIR/Extensions/VernierShare.swift" "$MACOS_DIR/Tests/ExtensionTests.swift" \
  -o "$BUILD_DIR/tests"
"$BUILD_DIR/tests"
