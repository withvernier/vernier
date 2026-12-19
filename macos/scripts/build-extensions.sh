#!/usr/bin/env bash
# Sourced by build-app.sh and the isolated extension smoke test.

signing_team() {
  codesign -dv "$1" 2>&1 | sed -n 's/^TeamIdentifier=//p'
}

extension_entitlements() {
  local file="$1" group="$2" sandbox="$3"
  plutil -create xml1 "$file"
  if [[ -n "$group" ]]; then
    /usr/libexec/PlistBuddy -c 'Add :com.apple.security.application-groups array' \
      -c "Add :com.apple.security.application-groups:0 string $group" "$file"
  fi
  if [[ "$sandbox" == 1 ]]; then
    /usr/libexec/PlistBuddy -c 'Add :com.apple.security.app-sandbox bool true' "$file"
  fi
}

verify_extension_signature() {
  local item="$1" group="$2" sandbox="$3"
  local actual="$BUILD_DIR/verified.entitlements"
  codesign --verify --strict "$item" || return 1
  codesign -d --xml --entitlements - "$item" >"$actual" || return 1
  if [[ -n "$group" ]]; then
    [[ "$(signing_team "$item")" == "${group%%.*}" ]] || { echo "Team mismatch: $item" >&2; return 1; }
    [[ "$(/usr/libexec/PlistBuddy -c 'Print :com.apple.security.application-groups:0' "$actual")" == "$group" ]] ||
      { echo "Missing App Group: $item" >&2; return 1; }
  fi
  if [[ "$sandbox" == 1 ]]; then
    [[ "$(/usr/libexec/PlistBuddy -c 'Print :com.apple.security.app-sandbox' "$actual")" == true ]] ||
      { echo "Missing sandbox: $item" >&2; return 1; }
  fi
}

build_extension() {
  local kind="$1" group="$2" entitlements="$3"
  local name="Vernier$kind" key version
  local bundle="$CONTENTS/PlugIns/$name.appex"
  local plist="$bundle/Contents/Info.plist"
  local -a options=(-application-extension -parse-as-library -O -target "$SWIFT_TARGET")
  mkdir -p "$bundle/Contents/MacOS"
  cp "$MACOS_DIR/Extensions/$kind-Info.plist" "$plist"
  for key in CFBundleVersion CFBundleShortVersionString; do
    version="$(plutil -extract "$key" raw "$CONTENTS/Info.plist")"
    plutil -replace "$key" -string "$version" "$plist"
  done
  plutil -lint "$plist"
  if [[ "$kind" == Share ]]; then
    options+=(-Xlinker -e -Xlinker _NSExtensionMain)
  fi
  swiftc "${options[@]}" -module-name "$name" \
    "$MACOS_DIR/Sources/VernierExtensionData.swift" "$MACOS_DIR/Extensions/$name.swift" \
    -o "$bundle/Contents/MacOS/$name"
  if [[ "$SIGN_IDENTITY" == "-" ]]; then
    # Smoke test in a disposable bundle only. No shared container entitlement.
    [[ -z "$group" ]] || return 1
    codesign --force --sign - --entitlements "$entitlements" "$bundle"
  else
    codesign --force --options runtime --timestamp --sign "$SIGN_IDENTITY" --entitlements "$entitlements" "$bundle"
  fi
  verify_extension_signature "$bundle" "$group" 1
}

sign_with_extensions() {
  local team group
  local host="$BUILD_DIR/host.entitlements" plugins="$BUILD_DIR/plugins.entitlements"
  team="$(signing_team "$HELPERS/vrn-desk")"
  if [[ ! "$team" =~ ^[A-Z0-9]{10}$ ]]; then
    echo "Expected a Developer ID signing team for Vernier extensions." >&2
    return 1
  fi
  group="$team.dev.vernier.desk.shared"
  extension_entitlements "$host" "$group" 0
  /usr/libexec/PlistBuddy -c 'Add :com.apple.security.device.audio-input bool true' "$host"
  extension_entitlements "$plugins" "$group" 1
  build_extension Widget "$group" "$plugins"
  build_extension Share "$group" "$plugins"
  codesign --force --options runtime --timestamp --sign "$SIGN_IDENTITY" --entitlements "$host" "$APP_BUNDLE"
  verify_extension_signature "$APP_BUNDLE" "$group" 0
}
