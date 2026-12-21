#!/usr/bin/env bash
# Regression tests for macOS installer destination validation, TOCTOU-safe swaps,
# exclusive initial installs, and unsafe rm target guards.
set -euo pipefail

MACOS_DIR="$(cd "$(dirname "$0")/.." && pwd)"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/vrn-install-test.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT
TMP="$(cd "$TMP" && pwd -P)"

REPO="$TMP/repo"
mkdir -p "$REPO/macos/scripts" "$REPO/macos/build" "$TMP/tools"
cp "$MACOS_DIR/install-app.sh" "$REPO/macos/install-app.sh"
cp "$MACOS_DIR/scripts/app-destination.sh" "$REPO/macos/scripts/app-destination.sh"
cp "$MACOS_DIR/scripts/bundle-postgres.sh" "$REPO/macos/scripts/bundle-postgres.sh"
cp "$MACOS_DIR/scripts/bundle-llama.sh" "$REPO/macos/scripts/bundle-llama.sh"

source "$REPO/macos/scripts/app-destination.sh"

make_bundle() {
  local dir="$1" bundle_id="$2" marker="$3"
  rm -rf "$dir"
  mkdir -p "$dir/Contents/MacOS" "$dir/Contents/Helpers" "$dir/Contents/Resources"
  cat > "$dir/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleIdentifier</key>
  <string>${bundle_id}</string>
</dict>
</plist>
PLIST
  printf '#!/bin/sh\necho "%s"\n' "$marker" > "$dir/Contents/MacOS/Vernier"
  printf '#!/bin/sh\necho "%s"\n' "$marker" > "$dir/Contents/Helpers/vrn-desk"
  chmod +x "$dir/Contents/MacOS/Vernier" "$dir/Contents/Helpers/vrn-desk"
  printf '%s' "$marker" > "$dir/Contents/Resources/marker.txt"
}

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

assert_fails() {
  local label="$1"
  shift
  if "$@" >"$TMP/last.out" 2>&1; then
    cat "$TMP/last.out" >&2
    fail "expected failure for: $label"
  fi
}

make_bundle "$REPO/macos/build/Vernier.app" "dev.vernier.desk" "v1"

# 1. Refuse foreign .app (different CFBundleIdentifier) without modifying it.
mkdir -p "$TMP/case1"
make_bundle "$TMP/case1/Foreign.app" "com.example.foreign" "foreign"
printf 'keep-foreign' > "$TMP/case1/Foreign.app/Contents/Resources/sentinel.txt"
foreign_id="$(stat -f '%d:%i' "$TMP/case1/Foreign.app")"
assert_fails "foreign bundle install" env VERNIER_APP_DST="$TMP/case1/Foreign.app" \
  bash "$REPO/macos/install-app.sh" --no-launch
[[ "$(stat -f '%d:%i' "$TMP/case1/Foreign.app")" == "$foreign_id" ]] || fail "case 1 changed foreign bundle inode"
[[ "$(cat "$TMP/case1/Foreign.app/Contents/Resources/sentinel.txt")" == "keep-foreign" ]] || fail "case 1 modified foreign bundle"
echo "PASS 1: foreign .app rejected and left intact"

# 2. Refuse symlink as $APP_DST and keep symlink target intact.
mkdir -p "$TMP/case2/victim" "$TMP/case2/dst"
printf 'victim-data' > "$TMP/case2/victim/keep.txt"
ln -s "$TMP/case2/victim" "$TMP/case2/dst/Vernier.app"
assert_fails "symlink to dir destination" env VERNIER_APP_DST="$TMP/case2/dst/Vernier.app" \
  bash "$REPO/macos/install-app.sh" --no-launch
[[ -L "$TMP/case2/dst/Vernier.app" ]] || fail "case 2 removed symlink"
[[ "$(cat "$TMP/case2/victim/keep.txt")" == "victim-data" ]] || fail "case 2 touched symlink target"

make_bundle "$TMP/case2/real-vernier.app" "dev.vernier.desk" "real-target"
ln -s "$TMP/case2/real-vernier.app" "$TMP/case2/dst/LinkToValid.app"
assert_fails "symlink to valid bundle destination" env VERNIER_APP_DST="$TMP/case2/dst/LinkToValid.app" \
  bash "$REPO/macos/install-app.sh" --no-launch
[[ -L "$TMP/case2/dst/LinkToValid.app" ]] || fail "case 2 removed valid-bundle symlink"
[[ "$(cat "$TMP/case2/real-vernier.app/Contents/Resources/marker.txt")" == "real-target" ]] || fail "case 2 modified valid symlink target"
echo "PASS 2: symlink APP_DST rejected and target left intact"

# 3. Refuse degenerate and invalid destination paths.
for bad_path in "" "Vernier.app" "./Vernier.app" "/.app" "/Vernier.app" "/tmp/.app" "/tmp/..app" "/tmp/.hidden.app" "/tmp/sub/../../Vernier.app" "/tmp/Vernier.app/"; do
  assert_fails "resolve_app_destination($bad_path)" resolve_app_destination "$bad_path"
done
echo "PASS 3: degenerate paths rejected"

# 4. Simulate TOCTOU replacement before atomic_swap_vernier_bundle and during install-app.sh.
mkdir -p "$TMP/case4"
make_bundle "$TMP/case4/Vernier.app" "dev.vernier.desk" "orig"
make_bundle "$TMP/case4/staged.app" "dev.vernier.desk" "staged-new"
orig_id="$(stat -f '%d:%i' "$TMP/case4/Vernier.app")"
mv "$TMP/case4/Vernier.app" "$TMP/case4/moved-orig.app"
mkdir -p "$TMP/case4/Vernier.app"
printf 'foreign-toctou' > "$TMP/case4/Vernier.app/sentinel.txt"
replaced_id="$(stat -f '%d:%i' "$TMP/case4/Vernier.app")"
assert_fails "atomic_swap_vernier_bundle TOCTOU mismatch" \
  atomic_swap_vernier_bundle "$TMP/case4/Vernier.app" "$TMP/case4/staged.app" "$orig_id"
[[ "$(stat -f '%d:%i' "$TMP/case4/Vernier.app")" == "$replaced_id" ]] || fail "case 4 altered replaced directory"
[[ "$(cat "$TMP/case4/Vernier.app/sentinel.txt")" == "foreign-toctou" ]] || fail "case 4 lost foreign sentinel"
[[ "$(cat "$TMP/case4/staged.app/Contents/Resources/marker.txt")" == "staged-new" ]] || fail "case 4 corrupted staged bundle"

# End-to-end TOCTOU during stop_bundle_processes inside install-app.sh.
mkdir -p "$TMP/case4-e2e"
make_bundle "$TMP/case4-e2e/Vernier.app" "dev.vernier.desk" "orig-e2e"
cat > "$TMP/tools/lsof" <<'SH'
#!/bin/bash
if [[ ! -e "$VERNIER_APP_DST.swapped" ]]; then
  mv "$VERNIER_APP_DST" "$VERNIER_APP_DST.swapped"
  mkdir -p "$VERNIER_APP_DST"
  printf 'raced-foreign' > "$VERNIER_APP_DST/sentinel.txt"
  stat -f '%d:%i' "$VERNIER_APP_DST" > "$VERNIER_APP_DST.id"
fi
exit 1
SH
chmod +x "$TMP/tools/lsof"
assert_fails "install-app.sh end-to-end TOCTOU" \
  env PATH="$TMP/tools:$PATH" VERNIER_APP_DST="$TMP/case4-e2e/Vernier.app" \
  bash "$REPO/macos/install-app.sh" --no-launch
[[ "$(stat -f '%d:%i' "$TMP/case4-e2e/Vernier.app")" == "$(cat "$TMP/case4-e2e/Vernier.app.id")" ]] || fail "case 4 e2e overwrote raced target"
[[ "$(cat "$TMP/case4-e2e/Vernier.app/sentinel.txt")" == "raced-foreign" ]] || fail "case 4 e2e damaged raced target"
rm -f "$TMP/tools/lsof"
echo "PASS 4: TOCTOU swap rejected and foreign directory preserved"

# 5. Simulate race during initial install (target appears before RENAME_EXCL).
mkdir -p "$TMP/case5"
make_bundle "$TMP/case5/staged.app" "dev.vernier.desk" "fresh-staged"
mkdir -p "$TMP/case5/Vernier.app"
printf 'appeared-during-install' > "$TMP/case5/Vernier.app/sentinel.txt"
race_id="$(stat -f '%d:%i' "$TMP/case5/Vernier.app")"
assert_fails "atomic_install_new_bundle EEXIST on existing dir" \
  atomic_install_new_bundle "$TMP/case5/Vernier.app" "$TMP/case5/staged.app"
grep -F "EEXIST" "$TMP/last.out" >/dev/null || fail "case 5 missing EEXIST diagnostic"
[[ "$(stat -f '%d:%i' "$TMP/case5/Vernier.app")" == "$race_id" ]] || fail "case 5 modified existing directory"
[[ "$(cat "$TMP/case5/Vernier.app/sentinel.txt")" == "appeared-during-install" ]] || fail "case 5 damaged existing directory"
[[ ! -e "$TMP/case5/Vernier.app/staged.app" ]] || fail "case 5 nested staged.app inside existing directory"
[[ -d "$TMP/case5/staged.app" ]] || fail "case 5 removed staged.app on EEXIST"

ln -s "/nonexistent/dangling-target" "$TMP/case5/Dangling.app"
assert_fails "atomic_install_new_bundle EEXIST on dangling symlink" \
  atomic_install_new_bundle "$TMP/case5/Dangling.app" "$TMP/case5/staged.app"
[[ -L "$TMP/case5/Dangling.app" ]] || fail "case 5 removed dangling symlink"
echo "PASS 5: RENAME_EXCL rejected raced target without nesting or deletion"

# 6. Verify reject_unsafe_rm_target and bundle script guards.
mkdir -p "$TMP/case6/real-dir"
ln -s "$TMP/case6/real-dir" "$TMP/case6/link-dir"
for unsafe_rm in "" "/" "//" "$HOME" "$HOME/" "." ".." "/tmp" "/Applications" "single" "$TMP/case6/link-dir" "$TMP/case6/link-dir/"; do
  assert_fails "reject_unsafe_rm_target($unsafe_rm)" reject_unsafe_rm_target "$unsafe_rm"
done
reject_unsafe_rm_target "$TMP/case6/real-dir" || fail "case 6 rejected valid existing directory"
reject_unsafe_rm_target "$TMP/case6/nonexistent-child" || fail "case 6 rejected valid nonexistent target"

assert_fails "bundle-postgres.sh rejects /" bash "$REPO/macos/scripts/bundle-postgres.sh" "/"
assert_fails "bundle-postgres.sh rejects symlink" bash "$REPO/macos/scripts/bundle-postgres.sh" "$TMP/case6/link-dir"
assert_fails "bundle-llama.sh rejects HOME" bash "$REPO/macos/scripts/bundle-llama.sh" "$HOME"
assert_fails "bundle-llama.sh rejects symlink" bash "$REPO/macos/scripts/bundle-llama.sh" "$TMP/case6/link-dir"
echo "PASS 6: reject_unsafe_rm_target blocks unsafe targets and allows valid targets"

# 7. Positive scenario: clean install followed by atomic update of Vernier.app.
mkdir -p "$TMP/case7"
DST="$TMP/case7/Vernier App.app"
make_bundle "$REPO/macos/build/Vernier.app" "dev.vernier.desk" "v1"
VERNIER_APP_DST="$DST" bash "$REPO/macos/install-app.sh" --no-launch >/dev/null
verify_vernier_bundle "$DST"
[[ "$(cat "$DST/Contents/Resources/marker.txt")" == "v1" ]] || fail "case 7 clean install wrong content"
[[ -z "$(find "$TMP/case7" -maxdepth 1 -name '.vernier-install.*')" ]] || fail "case 7 left staging dir after install"
v1_id="$(stat -f '%d:%i' "$DST")"

make_bundle "$REPO/macos/build/Vernier.app" "dev.vernier.desk" "v2"
VERNIER_APP_DST="$DST" bash "$REPO/macos/install-app.sh" --no-launch >/dev/null
verify_vernier_bundle "$DST"
[[ "$(cat "$DST/Contents/Resources/marker.txt")" == "v2" ]] || fail "case 7 update wrong content"
[[ "$(stat -f '%d:%i' "$DST")" != "$v1_id" ]] || fail "case 7 update did not swap bundle"
[[ -z "$(find "$TMP/case7" -maxdepth 1 -name '.vernier-install.*')" ]] || fail "case 7 left staging dir after update"
echo "PASS 7: clean install and atomic update succeeded"

echo "ALL TESTS PASSED"
