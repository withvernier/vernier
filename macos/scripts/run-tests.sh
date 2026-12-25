#!/usr/bin/env bash
if [ -z "${BASH_VERSION:-}" ] || [ -n "${POSIXLY_CORRECT:-}" ]; then
  echo "macos/scripts/run-tests.sh requires bash (run: bash macos/scripts/run-tests.sh)" >&2
  exit 2
fi
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
MACOS_DIR="$ROOT_DIR/macos"
export VERNIER_L10N_XCSTRINGS_PATH="$MACOS_DIR/Resources/Localizable.xcstrings"
ARCH="$(uname -m)"
SWIFT_TARGET="${ARCH}-apple-macosx14.0"

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/vrn-macos-tests.XXXXXX")"
cleanup() {
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT

DESK_BIN="$TMP_DIR/desk-process-tests"
swiftc \
  -parse-as-library \
  -warnings-as-errors \
  -target "$SWIFT_TARGET" \
  "$MACOS_DIR/Sources/DeskProcessHelpers.swift" \
  "$MACOS_DIR/Sources/LegacyDataMigrator.swift" \
  "$MACOS_DIR/Tests/TestSupport.swift" \
  "$MACOS_DIR/Tests/DeskProcessTests.swift" \
  -o "$DESK_BIN"

"$DESK_BIN"

STARTUP_BIN="$TMP_DIR/desk-startup-tests"
swiftc \
  -parse-as-library \
  -warnings-as-errors \
  -target "$SWIFT_TARGET" \
  "$MACOS_DIR/Sources/DeskStartupReadiness.swift" \
  "$MACOS_DIR/Tests/DeskStartupTests.swift" \
  -o "$STARTUP_BIN"

"$STARTUP_BIN"

source "$MACOS_DIR/scripts/swift-sources.sh"
SWIFT_SOURCES=()
while IFS= read -r src; do
  [[ -n "$src" ]] && SWIFT_SOURCES+=("$src")
done < <(list_swift_sources "$MACOS_DIR/Sources")
if [[ ${#SWIFT_SOURCES[@]} -eq 0 ]]; then
  echo "ERROR: no Swift source files found in $MACOS_DIR/Sources" >&2
  exit 1
fi

swiftc \
  -D VERNIER_EXTENSIONS \
  -parse-as-library \
  -warnings-as-errors \
  -enable-testing \
  -emit-module \
  -emit-library \
  -module-name VernierShell \
  -target "$SWIFT_TARGET" \
  -framework AppKit \
  -framework WebKit \
  -framework UserNotifications \
  -framework CryptoKit \
  -framework Security \
  -framework AuthenticationServices \
  "${SWIFT_SOURCES[@]}" \
  -emit-module-path "$TMP_DIR/VernierShell.swiftmodule" \
  -o "$TMP_DIR/libVernierShell.dylib"

RECENTS_BIN="$TMP_DIR/recent-documents-tests"
swiftc \
  -parse-as-library \
  -warnings-as-errors \
  -target "$SWIFT_TARGET" \
  -I "$TMP_DIR" \
  -L "$TMP_DIR" \
  -lVernierShell \
  -Xlinker -rpath -Xlinker "$TMP_DIR" \
  -framework AppKit \
  "$MACOS_DIR/Tests/TestSupport.swift" \
  "$MACOS_DIR/Tests/RecentDocumentsTests.swift" \
  -o "$RECENTS_BIN"

"$RECENTS_BIN" "$MACOS_DIR/Info.plist"

NOTIFICATIONS_BIN="$TMP_DIR/window-notifications-tests"
swiftc \
  -parse-as-library \
  -warnings-as-errors \
  -target "$SWIFT_TARGET" \
  -I "$TMP_DIR" \
  -L "$TMP_DIR" \
  -lVernierShell \
  -Xlinker -rpath -Xlinker "$TMP_DIR" \
  -framework AppKit \
  -framework WebKit \
  "$MACOS_DIR/Tests/TestSupport.swift" \
  "$MACOS_DIR/Tests/WindowNotificationsTests.swift" \
  -o "$NOTIFICATIONS_BIN"

"$NOTIFICATIONS_BIN"

FOLDER_BRIDGE_BIN="$TMP_DIR/folder-bridge-tests"
swiftc \
  -parse-as-library -warnings-as-errors -target "$SWIFT_TARGET" \
  -I "$TMP_DIR" -L "$TMP_DIR" -lVernierShell \
  -Xlinker -rpath -Xlinker "$TMP_DIR" -framework JavaScriptCore \
  "$MACOS_DIR/Tests/TestSupport.swift" \
  "$MACOS_DIR/Tests/FolderBridgeTests.swift" -o "$FOLDER_BRIDGE_BIN"
"$FOLDER_BRIDGE_BIN"

RUNTIME_BIN="$TMP_DIR/runtime-lifecycle-tests"
swiftc \
  -parse-as-library \
  -warnings-as-errors \
  -target "$SWIFT_TARGET" \
  -I "$TMP_DIR" \
  -L "$TMP_DIR" \
  -lVernierShell \
  -Xlinker -rpath -Xlinker "$TMP_DIR" \
  -framework AppKit \
  "$MACOS_DIR/Tests/TestSupport.swift" \
  "$MACOS_DIR/Tests/RuntimeLifecycleTests.swift" \
  -o "$RUNTIME_BIN"

"$RUNTIME_BIN"

L10N_BIN="$TMP_DIR/localization-tests"
swiftc \
  -parse-as-library \
  -warnings-as-errors \
  -target "$SWIFT_TARGET" \
  -I "$TMP_DIR" \
  -L "$TMP_DIR" \
  -lVernierShell \
  -Xlinker -rpath -Xlinker "$TMP_DIR" \
  -framework AppKit \
  -framework WebKit \
  "$MACOS_DIR/Tests/TestSupport.swift" \
  "$MACOS_DIR/Tests/LocalizationTests.swift" \
  -o "$L10N_BIN"

"$L10N_BIN" "$MACOS_DIR/Resources/Localizable.xcstrings" "$MACOS_DIR/Info.plist"

SPOTLIGHT_BIN="$TMP_DIR/spotlight-tests"
swiftc \
  -parse-as-library -warnings-as-errors -target "$SWIFT_TARGET" \
  -I "$TMP_DIR" -L "$TMP_DIR" -lVernierShell \
  -Xlinker -rpath -Xlinker "$TMP_DIR" -framework AppKit -framework WebKit \
  "$MACOS_DIR/Tests/TestSupport.swift" \
  "$MACOS_DIR/Tests/SpotlightTests.swift" -o "$SPOTLIGHT_BIN"
"$SPOTLIGHT_BIN"

SPOTLIGHT_APPEARANCE_BIN="$TMP_DIR/spotlight-appearance-tests"
swiftc \
  -parse-as-library -warnings-as-errors -target "$SWIFT_TARGET" \
  -I "$TMP_DIR" -L "$TMP_DIR" -lVernierShell \
  -Xlinker -rpath -Xlinker "$TMP_DIR" -framework AppKit -framework WebKit \
  "$MACOS_DIR/Tests/TestSupport.swift" \
  "$MACOS_DIR/Tests/SpotlightAppearanceTests.swift" -o "$SPOTLIGHT_APPEARANCE_BIN"
"$SPOTLIGHT_APPEARANCE_BIN"

REMOTE_BIN="$TMP_DIR/remote-mode-tests"
swiftc \
  -parse-as-library -warnings-as-errors -target "$SWIFT_TARGET" \
  -I "$TMP_DIR" -L "$TMP_DIR" -lVernierShell \
  -Xlinker -rpath -Xlinker "$TMP_DIR" \
  -framework AppKit -framework WebKit -framework Security -framework AuthenticationServices \
  "$MACOS_DIR/Tests/TestSupport.swift" \
  "$MACOS_DIR/Tests/RemoteModeTests.swift" -o "$REMOTE_BIN"
"$REMOTE_BIN"

URI_BIN="$TMP_DIR/vernier-uri-tests"
swiftc \
  -parse-as-library -warnings-as-errors -target "$SWIFT_TARGET" \
  -I "$TMP_DIR" -L "$TMP_DIR" -lVernierShell \
  -Xlinker -rpath -Xlinker "$TMP_DIR" \
  "$MACOS_DIR/Tests/TestSupport.swift" "$MACOS_DIR/Tests/VernierURITests.swift" -o "$URI_BIN"
"$URI_BIN" "$ROOT_DIR/internal/vernieruri/testdata/vectors.json"
