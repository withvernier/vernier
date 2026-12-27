#!/usr/bin/env bash
# Shared macOS build, version validation, Swift compilation, and signing helpers.

SEMVER_RE='^v?[0-9]+\.[0-9]+\.[0-9]+([.-][0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$'
BUILD_NUMBER_RE='^[0-9]+(\.[0-9]+)*$'
ARCH="${ARCH:-$(uname -m)}"
SWIFT_TARGET="${SWIFT_TARGET:-${ARCH}-apple-macosx14.0}"
VERNIER_SWIFT_FRAMEWORKS=(
  AppKit
  WebKit
  UserNotifications
  Security
  AuthenticationServices
)
VERNIER_SWIFT_FRAMEWORK_ARGS=(
  -framework AppKit
  -framework WebKit
  -framework UserNotifications
  -framework Security
  -framework AuthenticationServices
)

validate_semver_version() {
  local version="${1:-}" label="${2:-version}"
  if [[ -z "$version" || ! "$version" =~ $SEMVER_RE ]]; then
    echo "Invalid ${label}: ${version} (expected semver like v1.2.3 or 1.2.3-rc.1)" >&2
    return 1
  fi
}

validate_build_number() {
  local build_number="${1:-}"
  if [[ -n "$build_number" && ! "$build_number" =~ $BUILD_NUMBER_RE ]]; then
    echo "Invalid build number: ${build_number} (expected numeric CFBundleVersion like 42 or 1.2.3)" >&2
    return 1
  fi
}

validate_app_version_env() {
  APP_VERSION=""
  if [[ -n "${VERSION:-}" ]]; then
    validate_semver_version "$VERSION" "version" || return 1
    APP_VERSION="${VERSION#v}"
  fi
  validate_build_number "${BUILD_NUMBER:-}" || return 1
}

apply_bundle_version_plist() {
  local plist="${1:-}" app_version="${2:-}" build_number="${3:-}"
  if [[ -z "$plist" ]]; then
    echo "apply_bundle_version_plist requires a plist path" >&2
    return 1
  fi
  if [[ -n "$app_version" ]]; then
    /usr/bin/plutil -replace CFBundleShortVersionString -string "$app_version" "$plist"
  fi
  if [[ -n "$build_number" ]]; then
    /usr/bin/plutil -replace CFBundleVersion -string "$build_number" "$plist"
  fi
}

compile_vernier_swift_shell() {
  local output_bin="${1:-}"
  shift || true
  if [[ -z "$output_bin" || $# -eq 0 ]]; then
    echo "compile_vernier_swift_shell requires output path and Swift source files" >&2
    return 1
  fi
  local swift_jobs
  swift_jobs="$(sysctl -n hw.ncpu 2>/dev/null || echo 4)"
  swiftc \
    -O \
    -whole-module-optimization \
    -num-threads "$swift_jobs" \
    -D VERNIER_EXTENSIONS \
    -parse-as-library \
    -target "$SWIFT_TARGET" \
    "${VERNIER_SWIFT_FRAMEWORK_ARGS[@]}" \
    "$@" \
    -o "$output_bin"
}

_prepare_adhoc_codesign_target() {
  local target="$1"
  xattr -cr "$target" 2>/dev/null || true
  codesign --remove-signature "$target" >/dev/null 2>&1 || true
}

sign_item() {
  local target="${1:-}"
  local identity="${2:-${SIGN_IDENTITY:--}}"
  if [[ -z "$target" ]]; then
    echo "sign_item requires a target path" >&2
    return 1
  fi
  if [[ "$identity" == "-" ]]; then
    _prepare_adhoc_codesign_target "$target"
    if ! codesign --force --sign - "$target"; then
      echo "codesign ad-hoc failed for $target; retrying once..." >&2
      sleep 0.2
      _prepare_adhoc_codesign_target "$target"
      codesign --force --sign - "$target"
    fi
  else
    codesign --force --options runtime --timestamp --sign "$identity" "$target"
  fi
}

_list_macho_candidates_deepest_first() {
  local root="$1" mode="$2"
  python3 - "$root" "$mode" <<'PY'
import os
import stat
import sys

root, mode = sys.argv[1], sys.argv[2]
matches = []
for dirpath, _, filenames in os.walk(root, followlinks=False):
    for name in filenames:
        full = os.path.join(dirpath, name)
        try:
            st = os.lstat(full)
        except OSError:
            continue
        if not stat.S_ISREG(st.st_mode):
            continue
        is_lib = name.endswith((".dylib", ".so"))
        if mode == "libs":
            if is_lib:
                matches.append(full)
        elif mode == "bins":
            if not is_lib and (st.st_mode & 0o111) != 0:
                matches.append(full)

matches.sort(key=lambda p: (-p.count(os.sep), p))
out = sys.stdout.buffer
for p in matches:
    out.write(os.fsencode(p) + b"\0")
PY
}

sign_macho_tree_bottom_up() {
  local root="${1:-}"
  if [[ -z "$root" || ! -d "$root" ]]; then
    echo "Mach-O signing root directory not found: ${root:-<empty>}" >&2
    return 1
  fi
  local item
  # 1. Sign nested Mach-O shared libraries (.dylib / .so) deepest-first.
  while IFS= read -r -d '' item; do
    if file -b "$item" | grep -q "Mach-O"; then
      sign_item "$item"
    fi
  done < <(_list_macho_candidates_deepest_first "$root" libs)

  # 2. Sign nested Mach-O executables deepest-first after shared libraries.
  while IFS= read -r -d '' item; do
    if file -b "$item" | grep -q "Mach-O"; then
      sign_item "$item"
    fi
  done < <(_list_macho_candidates_deepest_first "$root" bins)
}

relocate_llama_stamp() {
  local llama_dir="${1:-}" resources_dir="${2:-}"
  if [[ -z "$llama_dir" || -z "$resources_dir" ]]; then
    echo "relocate_llama_stamp requires llama_dir and resources_dir" >&2
    return 1
  fi
  local src_stamp="$llama_dir/.llama-version"
  local dst_stamp="$resources_dir/.llama-version"
  if [[ -f "$src_stamp" && ! -L "$src_stamp" ]]; then
    mkdir -p "$resources_dir"
    rm -f "$dst_stamp"
    mv "$src_stamp" "$dst_stamp"
    ln -s "../../Resources/.llama-version" "$src_stamp"
  fi
}

llama_stamp_matches() {
  local llama_dir="${1:-}" expected_version="${2:-}" resources_dir="${3:-}"
  [[ -n "$llama_dir" && -n "$expected_version" ]] || return 1
  [[ ! -L "$llama_dir" && -d "$llama_dir" ]] || return 1
  [[ ! -L "$llama_dir/llama-server" && -x "$llama_dir/llama-server" ]] || return 1
  local stamp_file="$llama_dir/.llama-version"
  if [[ -n "$resources_dir" ]]; then
    stamp_file="$resources_dir/.llama-version"
    [[ -L "$llama_dir/.llama-version" && "$(readlink "$llama_dir/.llama-version")" == "../../Resources/.llama-version" ]] || return 1
  fi
  [[ ! -L "$stamp_file" && -f "$stamp_file" ]] || return 1
  [[ "$(cat "$stamp_file")" == "$expected_version" ]]
}
