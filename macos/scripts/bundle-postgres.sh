#!/usr/bin/env bash
# Bundles a relocatable PostgreSQL 17 runtime into <target-dir> (Contents/Helpers/postgres).
# Prefers the pinned self-contained Zonky portable PostgreSQL 17.12.0 archive (same SHA-256 as internal/desk/pg_runtime.go).
# Falls back to relocating local Homebrew postgresql@17 dylibs via install_name_tool when offline.
set -euo pipefail

TARGET_DIR="${1:-}"
if [[ -z "$TARGET_DIR" ]]; then
  echo "Usage: $0 <target-postgres-dir>" >&2
  exit 2
fi

ARCH="$(uname -m)"
if [[ "$ARCH" == "arm64" ]]; then
  PG_PLATFORM="darwin-arm64v8"
  PG_SHA256="31fcf0b329fa909e050c1bc615bdb0fd6180add1043c2612f5acd5a086449c0b"
else
  PG_PLATFORM="darwin-amd64"
  PG_SHA256="aa639f96ffc1358a6191364835d93a8739289cee01d95ff1eab54ffe365625a8"
fi

PG_VERSION="17.12.0"
CACHE_ROOT="${VRN_PG_CACHE_DIR:-$HOME/.vernier/runtime}"
CACHED_PG="$CACHE_ROOT/pg-${PG_VERSION}-${PG_PLATFORM}"
MIRROR_BASE="${VRN_PG_MIRROR_URL:-https://repo1.maven.org/maven2/io/zonky/test/postgres}"
ARTIFACT_NAME="embedded-postgres-binaries-${PG_PLATFORM}-${PG_VERSION}.jar"
ARTIFACT_URL="${MIRROR_BASE}/embedded-postgres-binaries-${PG_PLATFORM}/${PG_VERSION}/${ARTIFACT_NAME}"

copy_relocatable_tree() {
  local src="$1"
  rm -rf "$TARGET_DIR"
  mkdir -p "$TARGET_DIR"
  cp -PR "$src/bin" "$TARGET_DIR/bin"
  cp -PR "$src/lib" "$TARGET_DIR/lib"
  cp -PR "$src/share" "$TARGET_DIR/share"
  # Keep only runtime tools Vernier actually needs to minimize DMG size
  if [[ -d "$TARGET_DIR/bin" ]]; then
    find "$TARGET_DIR/bin" -type f \
      ! -name "postgres" \
      ! -name "initdb" \
      ! -name "pg_ctl" \
      ! -name "pg_isready" \
      ! -name "pg_dump" \
      ! -name "pg_restore" \
      ! -name "psql" \
      ! -name "pg_config" \
      -delete 2>/dev/null || true
  fi
  find "$TARGET_DIR/lib" -name "*.a" -delete 2>/dev/null || true
  rm -rf "$TARGET_DIR/lib/pkgconfig" "$TARGET_DIR/lib/postgresql/bitcode" "$TARGET_DIR/share/doc" "$TARGET_DIR/share/man" "$TARGET_DIR/share/locale" 2>/dev/null || true
  # Deduplicate byte-identical versioned .dylib copies in portable archives into relative symlinks
  python3 - "$TARGET_DIR/lib" <<'PY'
import hashlib, os, sys
lib_dir = sys.argv[1]
by_hash = {}
for fn in sorted(os.listdir(lib_dir)):
    p = os.path.join(lib_dir, fn)
    if not fn.endswith(".dylib") or os.path.islink(p) or not os.path.isfile(p):
        continue
    h = hashlib.sha256(open(p, "rb").read()).hexdigest()
    by_hash.setdefault(h, []).append(fn)
for files in by_hash.values():
    if len(files) < 2:
        continue
    canonical = max(files, key=len)
    for fn in files:
        if fn == canonical:
            continue
        p = os.path.join(lib_dir, fn)
        os.unlink(p)
        os.symlink(canonical, p)
PY
  chmod +x "$TARGET_DIR/bin/"* 2>/dev/null || true
}

# 1. Fast path: already cached portable PG17 from vrn demo / previous build
if [[ -x "$CACHED_PG/bin/initdb" && -x "$CACHED_PG/bin/pg_ctl" && -x "$CACHED_PG/bin/postgres" ]]; then
  echo "  -> Using cached portable PostgreSQL $PG_VERSION ($PG_PLATFORM)..."
  copy_relocatable_tree "$CACHED_PG"
  exit 0
fi

# 2. Download verified portable PG17 archive unless VRN_PG_NO_DOWNLOAD=1
if [[ "${VRN_PG_NO_DOWNLOAD:-0}" != "1" ]]; then
  echo "  -> Downloading verified portable PostgreSQL $PG_VERSION ($PG_PLATFORM)..."
  TMP_DIR="$(mktemp -d)"
  trap 'rm -rf "$TMP_DIR"' EXIT
  JAR_PATH="$TMP_DIR/$ARTIFACT_NAME"
  if curl -fsSL --retry 2 --connect-timeout 15 "$ARTIFACT_URL" -o "$JAR_PATH"; then
    ACTUAL_SHA="$(shasum -a 256 "$JAR_PATH" | awk '{print $1}')"
    if [[ "$ACTUAL_SHA" != "$PG_SHA256" ]]; then
      echo "ERROR: SHA-256 mismatch for $ARTIFACT_NAME: got $ACTUAL_SHA, want $PG_SHA256" >&2
      exit 1
    fi
    unzip -q -j "$JAR_PATH" "*.txz" -d "$TMP_DIR"
    TXZ_PATH="$(find "$TMP_DIR" -maxdepth 1 -name '*.txz' | head -n 1)"
    mkdir -p "$TMP_DIR/extracted"
    tar -xJf "$TXZ_PATH" -C "$TMP_DIR/extracted"
    mkdir -p "$CACHE_ROOT"
    rm -rf "$CACHED_PG"
    mv "$TMP_DIR/extracted" "$CACHED_PG"
    copy_relocatable_tree "$CACHED_PG"
    exit 0
  else
    echo "  -> Portable PG17 download unavailable; falling back to local Homebrew PostgreSQL 17 relocation..."
  fi
fi

# 3. Offline fallback: relocate local Homebrew/system PostgreSQL 17 into TARGET_DIR
is_pg17_bindir() {
  local dir="$1"
  [[ -n "$dir" && -x "$dir/postgres" && -x "$dir/initdb" && -x "$dir/pg_ctl" ]] || return 1
  local ver
  ver="$("$dir/postgres" --version 2>/dev/null || true)"
  [[ "$ver" =~ (^|[[:space:]])17(\.[0-9]+|beta|rc|$) ]]
}

PG_BIN_SRC=""
PG_DETECTED_NON17=""
CANDIDATE_DIRS=()
if command -v pg_config >/dev/null 2>&1; then
  PG_CFG_BIN="$(pg_config --bindir 2>/dev/null || true)"
  [[ -n "$PG_CFG_BIN" ]] && CANDIDATE_DIRS+=("$PG_CFG_BIN")
fi
CANDIDATE_DIRS+=(
  "/opt/homebrew/opt/postgresql@17/bin"
  "/usr/local/opt/postgresql@17/bin"
  "/Applications/Postgres.app/Contents/Versions/17/bin"
)

for cand in "${CANDIDATE_DIRS[@]}"; do
  if is_pg17_bindir "$cand"; then
    PG_BIN_SRC="$cand"
    break
  elif [[ -x "$cand/postgres" && -z "$PG_DETECTED_NON17" ]]; then
    PG_DETECTED_NON17="$("$cand/postgres" --version 2>/dev/null || echo "$cand")"
  fi
done

if [[ -z "$PG_BIN_SRC" ]]; then
  if [[ -n "$PG_DETECTED_NON17" ]]; then
    echo "ERROR: Cannot bundle PostgreSQL 17 (detected incompatible version: $PG_DETECTED_NON17; PostgreSQL 17 is required)." >&2
  else
    echo "ERROR: Cannot bundle PostgreSQL 17 (portable download failed and no local PostgreSQL 17 found)." >&2
  fi
  exit 1
fi

PG_PREFIX="$(cd "$PG_BIN_SRC/.." && pwd)"
echo "  -> Relocating local PostgreSQL from $PG_PREFIX..."
rm -rf "$TARGET_DIR"
mkdir -p "$TARGET_DIR/bin" "$TARGET_DIR/lib" "$TARGET_DIR/share"

for tool in postgres initdb pg_ctl pg_isready pg_dump pg_restore psql; do
  if [[ -x "$PG_BIN_SRC/$tool" ]]; then
    cp -L "$PG_BIN_SRC/$tool" "$TARGET_DIR/bin/$tool"
    chmod 755 "$TARGET_DIR/bin/$tool"
  fi
done

if [[ -d "$PG_PREFIX/lib/postgresql@17" ]]; then
  cp -RL "$PG_PREFIX/lib/postgresql@17" "$TARGET_DIR/lib/postgresql@17"
elif [[ -d "$PG_PREFIX/lib/postgresql" ]]; then
  cp -RL "$PG_PREFIX/lib/postgresql" "$TARGET_DIR/lib/postgresql"
fi
if [[ -d "$PG_PREFIX/share/postgresql@17" ]]; then
  cp -RL "$PG_PREFIX/share/postgresql@17" "$TARGET_DIR/share/postgresql@17"
elif [[ -d "$PG_PREFIX/share/postgresql" ]]; then
  cp -RL "$PG_PREFIX/share/postgresql" "$TARGET_DIR/share/postgresql"
fi

# Iteratively collect non-system dylibs and rewrite load paths to @loader_path
python3 - "$TARGET_DIR" <<'PY'
import os, shutil, subprocess, sys

target = sys.argv[1]
lib_dir = os.path.join(target, "lib")
bin_dir = os.path.join(target, "bin")

def otool_deps(path):
    out = subprocess.check_output(["otool", "-L", path], text=True, stderr=subprocess.DEVNULL)
    deps = []
    for line in out.splitlines()[1:]:
        dep = line.strip().split(" (", 1)[0]
        if dep and not dep.startswith(("/usr/lib/", "/System/", "@")):
            deps.append(dep)
    return deps

seen = set()
queue = []
for root in (bin_dir, lib_dir):
    for dp, _, fns in os.walk(root):
        for fn in fns:
            p = os.path.join(dp, fn)
            if os.path.isfile(p) and not os.path.islink(p):
                queue.append(p)

while queue:
    cur = queue.pop(0)
    if cur in seen:
        continue
    seen.add(cur)
    try:
        deps = otool_deps(cur)
    except Exception:
        continue
    os.chmod(cur, 0o755)
    rel_to_lib = os.path.relpath(lib_dir, os.path.dirname(cur))
    prefix = "@loader_path" if rel_to_lib == "." else f"@loader_path/{rel_to_lib}"
    if cur.startswith(lib_dir) and cur.endswith(".dylib"):
        subprocess.run(["install_name_tool", "-id", f"@loader_path/{os.path.basename(cur)}", cur], stderr=subprocess.DEVNULL)
    for dep in deps:
        base = os.path.basename(dep)
        dst = os.path.join(lib_dir, base)
        if not os.path.exists(dst) and os.path.exists(dep):
            shutil.copy2(os.path.realpath(dep), dst)
            os.chmod(dst, 0o755)
            queue.append(dst)
        subprocess.run(["install_name_tool", "-change", dep, f"{prefix}/{base}", cur], stderr=subprocess.DEVNULL)
PY

cat > "$TARGET_DIR/bin/pg_config" <<'EOF'
#!/bin/sh
DIR="$(cd "$(dirname "$0")" && pwd)"
case "${1:-}" in
  --bindir) echo "$DIR" ;;
  --version) echo "PostgreSQL 17" ;;
  *) echo "$DIR" ;;
esac
EOF
chmod 755 "$TARGET_DIR/bin/pg_config"
