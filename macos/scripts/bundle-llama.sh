#!/usr/bin/env bash
# Bundles a relocatable llama-server runtime into <dest-dir> (Contents/Helpers/llama).
# Priority:
#   1. Explicit VRN_LLAMA_SERVER_BIN local binary override
#   2. Cached official portable llama.cpp release in ~/.vernier/runtime/llama-<ver>-macos-<arch>
#   3. Download pinned official ggml-org/llama.cpp macOS release with verified SHA-256
#   4. Offline fallback to local PATH / Homebrew llama-server with @loader_path relocation
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
source "$SCRIPT_DIR/app-destination.sh"

LLAMA_VERSION="b13050"
if [[ "${1:-}" == "--print-version" ]]; then
  printf '%s\n' "$LLAMA_VERSION"
  exit 0
fi

DEST_DIR="${1:-}"
if [[ -z "$DEST_DIR" ]]; then
  echo "Usage: $0 <dest-llama-dir>" >&2
  exit 2
fi
reject_unsafe_rm_target "$DEST_DIR"

ARCH="$(uname -m)"
if [[ "$ARCH" == "arm64" ]]; then
  LLAMA_ARCH="arm64"
  LLAMA_SHA256="51365ed0daa69ac80f0ae42e93c6698fa4af14460e34c0088596faa1ef4c4bf6"
else
  LLAMA_ARCH="x64"
  LLAMA_SHA256="7fd1539105588aa07e9337836c5966b1d077cebe7d2111acfed14adbc3945192"
fi

CACHE_ROOT="${VRN_LLAMA_CACHE_DIR:-$HOME/.vernier/runtime}"
CACHED_LLAMA="$CACHE_ROOT/llama-${LLAMA_VERSION}-macos-${LLAMA_ARCH}"
MIRROR_BASE="${VRN_LLAMA_MIRROR_URL:-https://github.com/ggml-org/llama.cpp/releases/download}"
ASSET_NAME="llama-${LLAMA_VERSION}-bin-macos-${LLAMA_ARCH}.tar.gz"
ASSET_URL="${MIRROR_BASE%/}/${LLAMA_VERSION}/${ASSET_NAME}"

bundle_from_binary() {
  local src_bin="$1"
  local dest_dir="$2"
  local real_bin src_bin_dir src_prefix_lib

  real_bin="$(python3 -c 'import os, sys; print(os.path.realpath(sys.argv[1]))' "$src_bin")"
  src_bin_dir="$(dirname "$real_bin")"
  src_prefix_lib="$(cd "$src_bin_dir/.." 2>/dev/null && pwd)/lib"

  reject_unsafe_rm_target "$dest_dir"
  rm -rf -- "$dest_dir"
  mkdir -p "$dest_dir"
  cp -L "$real_bin" "$dest_dir/llama-server"
  chmod 755 "$dest_dir/llama-server"

  # Copy Metal shader libraries if shipped separately alongside the binary.
  local dir item base
  for dir in "$src_bin_dir" "$src_prefix_lib"; do
    [[ -d "$dir" ]] || continue
    shopt -s nullglob
    for item in "$dir"/*.metallib; do
      base="$(basename "$item")"
      if [[ ! -e "$dest_dir/$base" ]]; then
        cp -L "$item" "$dest_dir/$base"
        chmod 644 "$dest_dir/$base" 2>/dev/null || true
      fi
    done
    shopt -u nullglob
  done

  # Collect only transitive non-system Mach-O dylib dependencies of llama-server,
  # rewrite them to @loader_path, verify zero external deps, and ad-hoc re-sign modified Mach-Os.
  if command -v otool >/dev/null 2>&1 && command -v install_name_tool >/dev/null 2>&1; then
    python3 - "$dest_dir" "$src_bin_dir" "$src_prefix_lib" <<'PY'
import os, shutil, subprocess, sys

dest_dir, src_bin_dir, src_lib_dir = sys.argv[1], sys.argv[2], sys.argv[3]

def is_system_dep(dep):
    return dep.startswith(("/usr/lib/", "/System/"))

def otool_entries(path):
    out = subprocess.check_output(["otool", "-L", path], text=True, stderr=subprocess.DEVNULL)
    entries = []
    for line in out.splitlines()[1:]:
        dep = line.strip().split(" (", 1)[0]
        if dep:
            entries.append(dep)
    return entries

def otool_id(path):
    out = subprocess.check_output(["otool", "-D", path], text=True, stderr=subprocess.DEVNULL)
    lines = [ln.strip() for ln in out.splitlines()[1:] if ln.strip()]
    return lines[0] if lines else ""

def resolve_dep(dep, extra_dirs):
    base = os.path.basename(dep)
    if dep.startswith("@"):
        for d in (dest_dir, src_bin_dir, src_lib_dir, *extra_dirs):
            if d:
                cand = os.path.join(d, base)
                if os.path.exists(cand):
                    return cand
        return ""
    if os.path.exists(dep):
        return dep
    for d in (dest_dir, src_bin_dir, src_lib_dir, *extra_dirs):
        if d:
            cand = os.path.join(d, base)
            if os.path.exists(cand):
                return cand
    return ""

queue = [os.path.join(dest_dir, "llama-server")]
origin_dir = {queue[0]: src_bin_dir}
seen = set()
modified = set()

while queue:
    cur = queue.pop(0)
    if cur in seen or not os.path.isfile(cur):
        continue
    seen.add(cur)
    try:
        entries = otool_entries(cur)
    except Exception:
        continue
    os.chmod(cur, 0o755)
    cur_base = os.path.basename(cur)
    is_dylib = cur.endswith(".dylib")
    if is_dylib:
        cur_id = otool_id(cur)
        want_id = f"@loader_path/{cur_base}"
        if cur_id != want_id:
            subprocess.check_call(["install_name_tool", "-id", want_id, cur], stderr=subprocess.DEVNULL)
            modified.add(cur)
        # First otool -L entry on a dylib is its own install ID.
        deps = entries[1:] if entries and (entries[0] == cur_id or entries[0] == want_id) else entries
    else:
        deps = entries

    extra = [origin_dir.get(cur, "")]
    for dep in deps:
        if is_system_dep(dep):
            continue
        base = os.path.basename(dep)
        dst = os.path.join(dest_dir, base)
        if not os.path.exists(dst):
            src = resolve_dep(dep, extra)
            if not src:
                print(f"ERROR: unresolved dylib dependency '{dep}' for '{cur_base}'", file=sys.stderr)
                sys.exit(1)
            real_src = os.path.realpath(src)
            shutil.copy2(real_src, dst)
            os.chmod(dst, 0o755)
            origin_dir[dst] = os.path.dirname(real_src)
            queue.append(dst)
        want_ref = f"@loader_path/{base}"
        if dep != want_ref:
            subprocess.check_call(["install_name_tool", "-change", dep, want_ref, cur], stderr=subprocess.DEVNULL)
            modified.add(cur)

# Verify zero remaining non-system external dependencies across all bundled Mach-O files.
for path in sorted(seen):
    entries = otool_entries(path)
    is_dylib = path.endswith(".dylib")
    check_deps = entries[1:] if is_dylib else entries
    for dep in check_deps:
        if is_system_dep(dep):
            continue
        if not dep.startswith("@loader_path/"):
            print(f"ERROR: non-relocated dependency '{dep}' remains in '{os.path.basename(path)}'", file=sys.stderr)
            sys.exit(1)
        rel_target = os.path.join(dest_dir, dep[len("@loader_path/"):])
        if not os.path.isfile(rel_target):
            print(f"ERROR: missing bundled dependency '{dep}' referenced by '{os.path.basename(path)}'", file=sys.stderr)
            sys.exit(1)

# Ad-hoc re-sign modified Mach-O files bottom-up so standalone execution works on Apple Silicon.
if modified and shutil.which("codesign"):
    ordered = sorted((p for p in modified if p.endswith(".dylib"))) + sorted((p for p in modified if not p.endswith(".dylib")))
    for path in ordered:
        subprocess.check_call(["codesign", "--force", "--sign", "-", path], stderr=subprocess.DEVNULL)
PY
  fi

  printf '%s\n' "$LLAMA_VERSION" > "$dest_dir/.llama-version"
  chmod 644 "$dest_dir/.llama-version"
}

find_local_llama_bin() {
  if command -v llama-server >/dev/null 2>&1; then
    command -v llama-server
    return 0
  fi
  local cand
  for cand in /opt/homebrew/bin/llama-server /usr/local/bin/llama-server; do
    if [[ -x "$cand" ]]; then
      echo "$cand"
      return 0
    fi
  done
  return 1
}

# 1. Explicit local override via VRN_LLAMA_SERVER_BIN
if [[ -n "${VRN_LLAMA_SERVER_BIN:-}" ]]; then
  if [[ ! -x "$VRN_LLAMA_SERVER_BIN" ]]; then
    echo "ERROR: VRN_LLAMA_SERVER_BIN is set to '$VRN_LLAMA_SERVER_BIN', but it is not executable." >&2
    exit 1
  fi
  echo "  -> Bundling llama-server from VRN_LLAMA_SERVER_BIN ($VRN_LLAMA_SERVER_BIN)..."
  bundle_from_binary "$VRN_LLAMA_SERVER_BIN" "$DEST_DIR"
  exit 0
fi

# 2. Fast path: already cached official portable runtime
if [[ -x "$CACHED_LLAMA/llama-server" ]]; then
  echo "  -> Using cached portable llama.cpp $LLAMA_VERSION (macos-$LLAMA_ARCH)..."
  bundle_from_binary "$CACHED_LLAMA/llama-server" "$DEST_DIR"
  exit 0
fi

# 3. Download verified official llama.cpp macOS archive unless VRN_LLAMA_NO_DOWNLOAD=1
if [[ "${VRN_LLAMA_NO_DOWNLOAD:-0}" != "1" ]]; then
  echo "  -> Downloading verified portable llama.cpp $LLAMA_VERSION (macos-$LLAMA_ARCH)..."
  TMP_DIR="$(mktemp -d)"
  trap 'if [[ -n "${TMP_DIR:-}" && -d "$TMP_DIR" ]]; then reject_unsafe_rm_target "$TMP_DIR" && rm -rf -- "$TMP_DIR"; fi' EXIT
  ARCHIVE_PATH="$TMP_DIR/$ASSET_NAME"
  if curl -fsSL --retry 2 --connect-timeout 15 "$ASSET_URL" -o "$ARCHIVE_PATH"; then
    ACTUAL_SHA="$(shasum -a 256 "$ARCHIVE_PATH" | awk '{print $1}')"
    if [[ "$ACTUAL_SHA" != "$LLAMA_SHA256" ]]; then
      echo "ERROR: SHA-256 mismatch for $ASSET_NAME: got $ACTUAL_SHA, want $LLAMA_SHA256" >&2
      exit 1
    fi
    mkdir -p "$TMP_DIR/extracted"
    tar -xzf "$ARCHIVE_PATH" -C "$TMP_DIR/extracted"
    EXTRACTED_BIN="$(find "$TMP_DIR/extracted" -type f -name "llama-server" | head -n 1)"
    if [[ -z "$EXTRACTED_BIN" ]]; then
      echo "ERROR: llama-server binary not found inside $ASSET_NAME" >&2
      exit 1
    fi
    chmod 755 "$EXTRACTED_BIN"
    mkdir -p "$CACHE_ROOT"
    STAGE_CACHE="$CACHE_ROOT/.llama-${LLAMA_VERSION}-macos-${LLAMA_ARCH}.tmp.$$"
    reject_unsafe_rm_target "$STAGE_CACHE"
    rm -rf -- "$STAGE_CACHE"
    bundle_from_binary "$EXTRACTED_BIN" "$STAGE_CACHE"
    reject_unsafe_rm_target "$CACHED_LLAMA"
    rm -rf -- "$CACHED_LLAMA"
    mv "$STAGE_CACHE" "$CACHED_LLAMA"
    bundle_from_binary "$CACHED_LLAMA/llama-server" "$DEST_DIR"
    exit 0
  else
    echo "  -> Portable llama.cpp download unavailable; falling back to local llama-server relocation..."
  fi
fi

# 4. Offline fallback: relocate local PATH / Homebrew llama-server into DEST_DIR
LOCAL_BIN="$(find_local_llama_bin || true)"
if [[ -z "$LOCAL_BIN" ]]; then
  echo "ERROR: Cannot bundle llama-server (portable download failed and no local llama-server found; set VRN_LLAMA_SERVER_BIN or install llama.cpp)." >&2
  exit 1
fi

echo "  -> Relocating local llama-server from $LOCAL_BIN..."
bundle_from_binary "$LOCAL_BIN" "$DEST_DIR"
