#!/usr/bin/env bash
# No installed app, keychain identity or project data is used.
set -euo pipefail

HERE="$(cd "$(dirname "$0")/.." && pwd)"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/vrn-sync.XXXXXXXX")"
trap 'rm -rf "$TMP"' EXIT
TMP="$(cd "$TMP" && pwd -P)"
APP="$TMP/Target with spaces.app"
REPO="$TMP/source"
mkdir -p "$APP/Contents/"{MacOS,Helpers/postgres,Resources} "$REPO/"{bin,macos/{Sources,Resources,scripts}} "$TMP/tools"
cp "$HERE/sync-app.sh" "$REPO/macos/"
cp "$HERE/scripts/"{app-destination,build-extensions,extract-app-intents,swift-sources}.sh "$REPO/macos/scripts/"
cp "$HERE/Info.plist" "$REPO/macos/"
cp "$HERE/Info.plist" "$APP/Contents/"

printf 'icon' > "$REPO/macos/Resources/Vernier.icns"
mkdir -p "$REPO/macos/Sources/Nested"
cat > "$REPO/macos/Sources/Nested/Label.swift" <<'SWIFT'
let nestedLabel = "updated"
SWIFT
cat > "$REPO/macos/Sources/Fixture.swift" <<'SWIFT'
#if !VERNIER_EXTENSIONS
#error("Missing host extension support")
#endif
@main struct App {
    static func main() { print(nestedLabel) }
}
SWIFT
printf 'int main(void) { return 0; }\n' | cc -x c - -o "$APP/Contents/MacOS/Vernier"
cp "$APP/Contents/MacOS/Vernier" "$APP/Contents/Helpers/vrn-desk"
for item in vrn-desk vrn vrn-agent; do
  cp "$APP/Contents/Helpers/vrn-desk" "$REPO/bin/$item"
done
codesign --force --sign - "$APP/Contents/Helpers/vrn-desk"
cp "$APP/Contents/Helpers/vrn-desk" "$APP/Contents/Helpers/postgres/runtime"
cp "$APP/Contents/Helpers/postgres/runtime" "$TMP/runtime"
codesign --force --sign - "$APP"

# Only emulate the team name and an unavailable Xcode processor. All signing,
# verification, compilation, bundle copying, and swapping use macOS tools.
cat > "$TMP/tools/codesign" <<'SH'
#!/bin/bash
if [[ "$1" == -dv && "$2" == "$VERNIER_APP_DST" && -n "${FIXTURE_TEAM:-}" ]]; then
  echo "TeamIdentifier=$FIXTURE_TEAM" >&2
  exit
fi
exec /usr/bin/codesign "$@"
SH
cat > "$TMP/tools/xcrun" <<'SH'
#!/bin/bash
if [[ "$1" == --find && "$2" == appintentsmetadataprocessor ]]; then exit 1; fi
exec /usr/bin/xcrun "$@"
SH
chmod +x "$TMP/tools/"*
export PATH="$TMP/tools:$PATH" VERNIER_APP_DST="$APP" DEVELOPER_ID=- BUNDLE_LLAMA=0
unset VERNIER_WAIT_PID VERNIER_WAIT_DESK_PID
sync_fixture() {
  bash "$REPO/macos/sync-app.sh" --no-launch --skip-build "$@"
}
must_preserve() {
  local expected="$1" inode
  shift
  inode="$(stat -f '%d:%i' "$APP")"
  if sync_fixture "$@" >"$TMP/output" 2>&1; then
    echo "Expected refusal: $expected" >&2
    exit 1
  fi
  grep -F "$expected" "$TMP/output" || { cat "$TMP/output" >&2; exit 1; }
  [[ "$inode" == "$(stat -f '%d:%i' "$APP")" ]]
  codesign --verify --deep --strict "$APP"
}

FIXTURE_TEAM=ABCDEFGHIJ must_preserve "without DEVELOPER_ID" --detached-swap
mkdir "$APP/Contents/PlugIns"
codesign --force --sign - "$APP"
must_preserve "without DEVELOPER_ID"
rmdir "$APP/Contents/PlugIns"
mkdir "$APP/Contents/Resources/Metadata.appintents"
printf 'existing' > "$APP/Contents/Resources/Metadata.appintents/extract.actionsdata"
codesign --force --sign - "$APP"
must_preserve "retain Shortcuts metadata" --detached-swap
[[ "$(cat "$APP/Contents/Resources/Metadata.appintents/extract.actionsdata")" == existing ]]
rm -rf "$APP/Contents/Resources/Metadata.appintents"
codesign --force --sign - "$APP"
sync_fixture
[[ "$("$APP/Contents/MacOS/Vernier")" == updated ]]
codesign --verify --deep --strict "$APP"
cmp "$APP/Contents/Helpers/postgres/runtime" "$TMP/runtime"

# A stale detached worker must not overwrite a newer package.
stage="$(mktemp -d "$TMP/.vernier-sync.XXXXXXXX")"
cp -cR "$APP" "$stage/Vernier.app"
echo 'old' > "$stage/original"
must_preserve "changed since staging" --apply-swap "$stage"
rm -rf "$stage"

# Replace the target during process inspection, after the first inode check.
# The stale worker must detect the new bundle immediately before the exchange.
cat > "$TMP/tools/lsof" <<'SH'
#!/bin/bash
if [[ ! -e "$VERNIER_APP_DST.before" ]]; then
  mv "$VERNIER_APP_DST" "$VERNIER_APP_DST.before"
  cp -cR "$VERNIER_APP_DST.before" "$VERNIER_APP_DST"
  stat -f '%d:%i' "$VERNIER_APP_DST" > "$VERNIER_APP_DST.identity"
fi
exit 1
SH
chmod +x "$TMP/tools/lsof"
if sync_fixture > "$TMP/concurrent" 2>&1; then
  echo "Concurrent update was overwritten" >&2
  exit 1
fi
grep -F "changed since staging" "$TMP/concurrent"
[[ "$(stat -f '%d:%i' "$APP")" == "$(cat "$APP.identity")" ]]
rm -f "$TMP/tools/lsof"
inode="$(stat -f '%d:%i' "$APP")"
sync_fixture --detached-swap
for _ in {1..100}; do
  [[ "$inode" != "$(stat -f '%d:%i' "$APP")" ]] && break
  sleep 0.1
done
[[ "$inode" != "$(stat -f '%d:%i' "$APP")" ]]
codesign --verify --deep --strict "$APP"
cmp "$APP/Contents/Helpers/postgres/runtime" "$TMP/runtime"
echo "PASS signed target protection, Shortcuts metadata, runtime preservation, direct and detached swaps"
