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
cp "$HERE/sync-app.sh" "$HERE/build-dmg.sh" "$REPO/macos/"
cp "$HERE/scripts/"{app-destination,build-common,build-extensions,bundle-llama,extract-app-intents,swift-sources}.sh "$REPO/macos/scripts/"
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
if [[ -n "${CODESIGN_ALL_LOG:-}" ]]; then
  printf '%s\n' "$*" >> "$CODESIGN_ALL_LOG"
fi
if [[ -n "${CODESIGN_LOG:-}" && "$1" == --force ]]; then
  printf '%s\n' "${@: -1}" >> "$CODESIGN_LOG"
fi
if [[ -n "${CODESIGN_FAIL_ONCE_STATE:-}" && "$1" == --force && "$2" == --sign && "$3" == "-" ]]; then
  if [[ ! -f "$CODESIGN_FAIL_ONCE_STATE" ]]; then
    : > "$CODESIGN_FAIL_ONCE_STATE"
    echo "${@: -1}: internal error in Code Signing subsystem" >&2
    exit 1
  fi
fi
if [[ -n "${CODESIGN_ALWAYS_FAIL:-}" && "$1" == --force ]]; then
  echo "${@: -1}: internal error in Code Signing subsystem" >&2
  exit 1
fi
if [[ -n "${CODESIGN_FAKE_DEV_LOG:-}" && "$1" == --force && "$*" == *"--options runtime"* ]]; then
  printf '%s\n' "$*" >> "$CODESIGN_FAKE_DEV_LOG"
  exit 0
fi
if [[ "$1" == -dv && "$2" == "$VERNIER_APP_DST" && -n "${FIXTURE_TEAM:-}" ]]; then
  echo "TeamIdentifier=$FIXTURE_TEAM" >&2
  exit
fi
exec /usr/bin/codesign "$@"
SH
cat > "$TMP/tools/xattr" <<'SH'
#!/bin/bash
if [[ -n "${XATTR_LOG:-}" ]]; then
  printf '%s\n' "$*" >> "$XATTR_LOG"
fi
exec /usr/bin/xattr "$@"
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
grep -F "Vernier target changed before swap" "$TMP/concurrent"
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

test_build_common_helpers() {
  (
    source "$REPO/macos/scripts/build-common.sh"
    [[ "$SWIFT_TARGET" == "$(uname -m)-apple-macosx14.0" ]]
    [[ " ${VERNIER_SWIFT_FRAMEWORK_ARGS[*]} " == *" -framework AppKit "* ]]
    [[ " ${VERNIER_SWIFT_FRAMEWORK_ARGS[*]} " == *" -framework AuthenticationServices "* ]]

    validate_semver_version "v1.2.3"
    validate_semver_version "1.2.3-rc.1"
    validate_semver_version "0.0.0-dev.abc123"
    for bad_ver in "" "not-a-version" "1.2" "v1.2.3+meta"; do
      if validate_semver_version "$bad_ver" >/dev/null 2>&1; then
        echo "Expected validate_semver_version to reject: $bad_ver" >&2
        exit 1
      fi
    done

    validate_build_number ""
    validate_build_number "42"
    validate_build_number "1.2.3"
    for bad_build in "abc" "1.2-rc" ".1"; do
      if validate_build_number "$bad_build" >/dev/null 2>&1; then
        echo "Expected validate_build_number to reject: $bad_build" >&2
        exit 1
      fi
    done

    local tree="$TMP/macho-tree"
    mkdir -p "$tree/sub"
    printf 'int deep_fn(void) { return 1; }\n' | cc -dynamiclib -x c - -o "$tree/sub/libdeep.dylib"
    printf 'int top_fn(void) { return 2; }\n' | cc -dynamiclib -x c - -o "$tree/libtop.dylib"
    printf 'int main(void) { return 0; }\n' | cc -x c - -o "$tree/runner"
    printf '#!/bin/sh\necho non-macho\n' > "$tree/script.sh"
    chmod +x "$tree/script.sh"
    printf 'b13050\n' > "$tree/.llama-version"

    local log="$TMP/bottom-up.log"
    : > "$log"
    SIGN_IDENTITY=- CODESIGN_LOG="$log" sign_macho_tree_bottom_up "$tree"

    local deep_line top_line bin_line
    deep_line="$(grep -nFx "$tree/sub/libdeep.dylib" "$log" | cut -d: -f1)"
    top_line="$(grep -nFx "$tree/libtop.dylib" "$log" | cut -d: -f1)"
    bin_line="$(grep -nFx "$tree/runner" "$log" | cut -d: -f1)"
    [[ -n "$deep_line" && -n "$top_line" && -n "$bin_line" ]]
    (( deep_line < top_line && top_line < bin_line ))
    if grep -Fq "script.sh" "$log" || grep -Fq ".llama-version" "$log"; then
      echo "Non-Mach-O file should not be passed to codesign" >&2
      cat "$log" >&2
      exit 1
    fi
    codesign --verify --strict "$tree/sub/libdeep.dylib" "$tree/libtop.dylib" "$tree/runner"

    # Ad-hoc sign_item clears extended attributes, strips prior signature best-effort,
    # and retries once on transient Code Signing subsystem failure.
    local adhoc_bin="$TMP/adhoc-retry-bin"
    printf 'int main(void) { return 0; }\n' | cc -x c - -o "$adhoc_bin"
    xattr -w com.vernier.test_attr "stale-xattr" "$adhoc_bin"
    [[ "$(xattr -p com.vernier.test_attr "$adhoc_bin")" == "stale-xattr" ]]

    local cs_all="$TMP/adhoc-codesign-all.log"
    local xa_log="$TMP/adhoc-xattr.log"
    local fail_once="$TMP/adhoc-fail-once.state"
    : > "$cs_all"
    : > "$xa_log"
    rm -f "$fail_once"

    CODESIGN_ALL_LOG="$cs_all" XATTR_LOG="$xa_log" CODESIGN_FAIL_ONCE_STATE="$fail_once" \
      sign_item "$adhoc_bin" "-"

    if xattr -p com.vernier.test_attr "$adhoc_bin" >/dev/null 2>&1; then
      echo "Expected xattr -cr to strip com.vernier.test_attr before ad-hoc signing" >&2
      exit 1
    fi
    [[ "$(grep -cFx -- "-cr $adhoc_bin" "$xa_log")" -eq 2 ]]
    [[ "$(grep -cFx -- "--remove-signature $adhoc_bin" "$cs_all")" -eq 2 ]]
    [[ "$(grep -cFx -- "--force --sign - $adhoc_bin" "$cs_all")" -eq 2 ]]
    # Verify exact sequence: remove-signature -> force sign (fail) -> remove-signature -> force sign (ok)
    [[ "$(sed -n '1p' "$cs_all")" == "--remove-signature $adhoc_bin" ]]
    [[ "$(sed -n '2p' "$cs_all")" == "--force --sign - $adhoc_bin" ]]
    [[ "$(sed -n '3p' "$cs_all")" == "--remove-signature $adhoc_bin" ]]
    [[ "$(sed -n '4p' "$cs_all")" == "--force --sign - $adhoc_bin" ]]
    codesign --verify --strict "$adhoc_bin"

    # Persistent failure fails after exactly 1 retry (2 force-sign attempts total).
    local cs_fail_log="$TMP/adhoc-codesign-fail.log"
    : > "$cs_fail_log"
    if CODESIGN_ALL_LOG="$cs_fail_log" CODESIGN_ALWAYS_FAIL=1 sign_item "$adhoc_bin" "-" >/dev/null 2>&1; then
      echo "Expected sign_item to fail when codesign fails persistently" >&2
      exit 1
    fi
    [[ "$(grep -cFx -- "--force --sign - $adhoc_bin" "$cs_fail_log")" -eq 2 ]]

    # Non-ad-hoc Developer ID path does not strip xattrs/signatures or retry ad-hoc logic.
    local dev_bin="$TMP/dev-id-bin"
    cp "$adhoc_bin" "$dev_bin"
    xattr -w com.vernier.test_attr "keep-for-dev" "$dev_bin"
    local cs_dev_all="$TMP/dev-codesign-all.log"
    local xa_dev_log="$TMP/dev-xattr.log"
    local dev_fake_log="$TMP/dev-fake.log"
    : > "$cs_dev_all"
    : > "$xa_dev_log"
    : > "$dev_fake_log"
    CODESIGN_ALL_LOG="$cs_dev_all" XATTR_LOG="$xa_dev_log" CODESIGN_FAKE_DEV_LOG="$dev_fake_log" \
      sign_item "$dev_bin" "Developer ID Application: Fixture (ABCDEFGHIJ)"
    [[ ! -s "$xa_dev_log" ]]
    ! grep -Fq -- "--remove-signature" "$cs_dev_all"
    [[ "$(grep -cF -- "--options runtime --timestamp --sign Developer ID Application: Fixture (ABCDEFGHIJ) $dev_bin" "$dev_fake_log")" -eq 1 ]]
    [[ "$(xattr -p com.vernier.test_attr "$dev_bin")" == "keep-for-dev" ]]
  )

  if VERSION="bad-ver" sync_fixture >"$TMP/bad-ver.out" 2>&1; then
    echo "Expected sync-app.sh to reject invalid VERSION" >&2
    exit 1
  fi
  grep -F "Invalid version: bad-ver" "$TMP/bad-ver.out" >/dev/null

  if BUILD_NUMBER="bad-build" sync_fixture >"$TMP/bad-build.out" 2>&1; then
    echo "Expected sync-app.sh to reject invalid BUILD_NUMBER" >&2
    exit 1
  fi
  grep -F "Invalid build number: bad-build" "$TMP/bad-build.out" >/dev/null

  if VERSION="bad-release" bash "$REPO/macos/build-dmg.sh" >"$TMP/bad-dmg.out" 2>&1; then
    echo "Expected build-dmg.sh to reject invalid VERSION" >&2
    exit 1
  fi
  grep -F "Invalid release version: bad-release" "$TMP/bad-dmg.out" >/dev/null
}

test_llama_stamp_and_bottom_up_signing() {
  local llama_src="$TMP/llama-src"
  mkdir -p "$llama_src/lib" "$llama_src/v1" "$llama_src/v2"
  cc -dynamiclib -install_name "$llama_src/lib/libfake_llama.dylib" -x c - -o "$llama_src/lib/libfake_llama.dylib" <<'C'
int fake_llama_tag(void) { return 42; }
C
  cc -x c - -x none "$llama_src/lib/libfake_llama.dylib" -o "$llama_src/v1/llama-server" <<'C'
#include <stdio.h>
int fake_llama_tag(void);
int main(void) { printf("v1-%d\n", fake_llama_tag()); return 0; }
C
  cc -x c - -x none "$llama_src/lib/libfake_llama.dylib" -o "$llama_src/v2/llama-server" <<'C'
#include <stdio.h>
int fake_llama_tag(void);
int main(void) { printf("v2-%d\n", fake_llama_tag()); return 0; }
C

  local expected_ver
  expected_ver="$(bash "$REPO/macos/scripts/bundle-llama.sh" --print-version)"
  [[ -n "$expected_ver" ]]

  # Initial bundling writes .llama-version and signs .dylib before llama-server.
  local llama_log="$TMP/llama-sign.log"
  : > "$llama_log"
  BUNDLE_LLAMA=1 VRN_LLAMA_SERVER_BIN="$llama_src/v1/llama-server" CODESIGN_LOG="$llama_log" sync_fixture
  [[ "$("$APP/Contents/Helpers/llama/llama-server")" == "v1-42" ]]
  [[ "$(cat "$APP/Contents/Helpers/llama/.llama-version")" == "$expected_ver" ]]
  codesign --verify --deep --strict "$APP"

  local dylib_line server_line
  dylib_line="$(grep -n '/Helpers/llama/libfake_llama\.dylib$' "$llama_log" | tail -n 1 | cut -d: -f1)"
  server_line="$(grep -n '/Helpers/llama/llama-server$' "$llama_log" | tail -n 1 | cut -d: -f1)"
  [[ -n "$dylib_line" && -n "$server_line" && "$dylib_line" -lt "$server_line" ]]

  # Matching .llama-version skips re-bundling.
  BUNDLE_LLAMA=1 VRN_LLAMA_SERVER_BIN="$llama_src/v2/llama-server" sync_fixture
  [[ "$("$APP/Contents/Helpers/llama/llama-server")" == "v1-42" ]]

  # Bumping LLAMA_VERSION invalidates the stale stamp and updates llama-server.
  sed -i '' "s/^LLAMA_VERSION=.*/LLAMA_VERSION=\"b99999\"/" "$REPO/macos/scripts/bundle-llama.sh"
  [[ "$(bash "$REPO/macos/scripts/bundle-llama.sh" --print-version)" == "b99999" ]]
  BUNDLE_LLAMA=1 VRN_LLAMA_SERVER_BIN="$llama_src/v2/llama-server" sync_fixture
  [[ "$("$APP/Contents/Helpers/llama/llama-server")" == "v2-42" ]]
  [[ "$(cat "$APP/Contents/Helpers/llama/.llama-version")" == "b99999" ]]
  codesign --verify --deep --strict "$APP"

  # Missing .llama-version stamp on a legacy bundle triggers re-bundling.
  rm -f "$APP/Contents/Helpers/llama/.llama-version" "$APP/Contents/Resources/.llama-version"
  codesign --force --sign - "$APP"
  BUNDLE_LLAMA=1 VRN_LLAMA_SERVER_BIN="$llama_src/v1/llama-server" sync_fixture
  [[ "$("$APP/Contents/Helpers/llama/llama-server")" == "v1-42" ]]
  [[ "$(cat "$APP/Contents/Helpers/llama/.llama-version")" == "b99999" ]]
  [[ "$(cat "$APP/Contents/Resources/.llama-version")" == "b99999" ]]
  [[ -L "$APP/Contents/Helpers/llama/.llama-version" ]]
  codesign --verify --deep --strict "$APP"

  # Symlinked Helpers/llama must be rejected without touching the symlink target.
  mkdir -p "$TMP/llama-victim"
  cp "$APP/Contents/Helpers/llama/llama-server" "$TMP/llama-victim/llama-server"
  printf 'b99999\n' > "$TMP/llama-victim/.llama-version"
  printf 'untouched' > "$TMP/llama-victim/sentinel.txt"
  rm -rf "$APP/Contents/Helpers/llama"
  ln -s "$TMP/llama-victim" "$APP/Contents/Helpers/llama"
  codesign --force --sign - "$APP"
  if BUNDLE_LLAMA=1 VRN_LLAMA_SERVER_BIN="$llama_src/v2/llama-server" sync_fixture >"$TMP/symlink-llama.out" 2>&1; then
    echo "Expected sync-app.sh to reject symlinked Helpers/llama" >&2
    exit 1
  fi
  [[ -L "$APP/Contents/Helpers/llama" ]]
  [[ "$(cat "$TMP/llama-victim/sentinel.txt")" == "untouched" ]]

  # Ensure no leftover staging directories remain after syncs.
  [[ -z "$(find "$TMP" -maxdepth 1 -name '.vernier-sync.*')" ]]
}

test_build_common_helpers
test_llama_stamp_and_bottom_up_signing
echo "PASS signed target protection, Shortcuts metadata, runtime preservation, direct/detached swaps, build-common, and llama stamp"
