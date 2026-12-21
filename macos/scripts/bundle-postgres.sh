#!/usr/bin/env bash
# Package the standalone PostgreSQL binaries from the pinned universal Postgres.app image.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
source "$SCRIPT_DIR/app-destination.sh"

TARGET_DIR="${1:?Usage: bundle-postgres.sh <target-postgres-dir>}"
reject_unsafe_rm_target "$TARGET_DIR"
CACHE_DIR="${VRN_PG_CACHE_DIR:-$HOME/.vernier/runtime}"
DMG_NAME="Postgres-2.9.7-17.dmg"
DMG_URL="https://github.com/PostgresApp/PostgresApp/releases/download/v2.9.7/$DMG_NAME"
DMG_SHA256="e1f45cf63f2dfc4120e9ef3caae7ffe70dade56d54b9f0e00235dce347f847c9"
PG_VERSION="17.12"

verify_download() {
  local sum
  sum="$(shasum -a 256 "$1")"
  if [[ "${sum%% *}" != "$DMG_SHA256" ]]; then
    echo "ERROR: SHA-256 mismatch for $DMG_NAME" >&2
    return 1
  fi
}

mkdir -p "$CACHE_DIR"
WORK_DIR="$(mktemp -d "$CACHE_DIR/.pg-macos.XXXXXX")"
MOUNT_DIR="$WORK_DIR/mount"
mounted=0
cleanup() {
  if [[ "$mounted" == 1 ]]; then
    local attempt detached=0
    for attempt in 1 2 3 4; do
      if hdiutil detach -quiet "$MOUNT_DIR" 2>/dev/null; then
        detached=1
        break
      fi
      sleep "$attempt"
    done
    if [[ "$detached" != 1 ]]; then
      hdiutil detach -force -quiet "$MOUNT_DIR" || return 1
    fi
  fi
  if [[ -n "${WORK_DIR:-}" && -d "$WORK_DIR" ]]; then
    reject_unsafe_rm_target "$WORK_DIR" && rm -rf -- "$WORK_DIR"
  fi
}
trap cleanup EXIT
mkdir "$MOUNT_DIR"

DMG_PATH="$CACHE_DIR/$DMG_NAME"
if [[ ! -f "$DMG_PATH" ]]; then
  if [[ "${VRN_PG_NO_DOWNLOAD:-0}" == "1" ]]; then
    echo "ERROR: cache $DMG_PATH before building with VRN_PG_NO_DOWNLOAD=1" >&2
    exit 1
  fi
  curl -fsSL --retry 2 --connect-timeout 15 "$DMG_URL" -o "$WORK_DIR/$DMG_NAME"
  verify_download "$WORK_DIR/$DMG_NAME"
  mv -f "$WORK_DIR/$DMG_NAME" "$DMG_PATH"
fi
# Use a private image path so simultaneous builds can mount it independently.
cp "$DMG_PATH" "$WORK_DIR/mounted.dmg"
verify_download "$WORK_DIR/mounted.dmg"
if ! hdiutil attach -quiet -nobrowse -readonly -mountpoint "$MOUNT_DIR" "$WORK_DIR/mounted.dmg"; then
  echo "ERROR: could not mount verified PostgreSQL image $DMG_PATH" >&2
  exit 1
fi
mounted=1
PG_ROOT="$MOUNT_DIR/Postgres.app/Contents/Versions/17"
STAGED="$WORK_DIR/postgres"
mkdir -p "$STAGED/share"

# Keep PostgreSQL's native modules while omitting optional third-party extensions
# from Postgres.app. Copy the dependency closure of both Mach-O architectures,
# keeping their original relative load paths and signatures.
python3 - "$PG_ROOT" "$STAGED" <<'PY'
import os
from pathlib import Path
import shutil
import subprocess
import sys

source, target = map(Path, sys.argv[1:])
tools = ("postgres", "initdb", "pg_ctl", "pg_dump", "psql", "pg_isready", "pg_restore", "pg_config")
extra_modules = (
    "address_standardizer", "auth_permission_dialog", "hstore_plpython",
    "jsonb_plpython", "libpgrouting-", "ltree_plpython", "pljs", "plpython",
    "plugin_debugger", "postgis", "vector", "wal2json",
)
pending = [Path("bin", tool) for tool in tools]
pending += [
    path.relative_to(source)
    for path in (source / "lib/postgresql").glob("*.dylib")
    if not path.name.startswith(extra_modules)
]
copied = set()
while pending:
    relative = pending.pop()
    if relative in copied:
        continue
    path = source / relative
    if not path.is_file() or not path.resolve().is_relative_to(source.resolve()):
        raise SystemExit(f"ERROR: missing or external PostgreSQL binary {relative}")
    destination = target / relative
    destination.parent.mkdir(parents=True, exist_ok=True)
    shutil.copy2(path, destination)
    copied.add(relative)
    for arch in ("arm64", "x86_64"):
        args = ["otool", "-arch", arch]
        install_id = subprocess.check_output(args + ["-D", str(path)], text=True).splitlines()[1:]
        loads = subprocess.check_output(args + ["-L", str(path)], text=True).splitlines()[1:]
        for load in loads:
            name = load.strip().split(" (", 1)[0]
            if name in install_id or name.startswith(("/usr/lib/", "/System/Library/")):
                continue
            if not name.startswith("@loader_path/"):
                raise SystemExit(f"ERROR: nonportable dependency {name} in {relative} ({arch})")
            dependency = Path(os.path.normpath(relative.parent / name.removeprefix("@loader_path/")))
            if dependency.parts[0] != "lib":
                raise SystemExit(f"ERROR: unexpected PostgreSQL dependency {name} in {relative} ({arch})")
            pending.append(dependency)

def ignore_share(directory, names):
    if Path(directory).name == "extension":
        return [name for name in names if name.startswith(extra_modules + ("pgrouting", "pldbgapi"))]
    return ["contrib"] if Path(directory) == source / "share/postgresql" else []

shutil.copytree(source / "share/postgresql", target / "share/postgresql", ignore=ignore_share)
notices = target / "share/notices"
notices.mkdir()
shutil.copy2(source / "share/doc/postgresql/html/legalnotice.html", notices / "PostgreSQL.html")
for license_path in (source / "share/icu").glob("*/LICENSE"):
    shutil.copy2(license_path, notices / f"ICU-{license_path.parent.name}.txt")
PY

for tool in postgres initdb pg_ctl pg_dump psql; do
  version="$(env -i PATH=/usr/bin:/bin LC_ALL=C "$STAGED/bin/$tool" --version)"
  if [[ "$version" != "$tool (PostgreSQL) $PG_VERSION" && "$version" != "$tool (PostgreSQL) $PG_VERSION "* ]]; then
    echo "ERROR: unexpected PostgreSQL version: $version" >&2
    exit 1
  fi
done

reject_unsafe_rm_target "$TARGET_DIR"
rm -rf -- "$TARGET_DIR"
mkdir -p "$(dirname "$TARGET_DIR")"
mv "$STAGED" "$TARGET_DIR"
