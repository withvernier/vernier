#!/usr/bin/env bash
# Shared destination validation and process selection for install and sync.

resolve_app_destination() {
  local target="${1:-}"
  if [[ -z "$target" || "$target" != /* || "$target" == */ ||
        "$target" == *$'\n'* || "$target" == *$'\r'* ]]; then
    echo "VERNIER_APP_DST must be an absolute path ending in .app" >&2
    return 1
  fi
  if [[ -L "$target" ]]; then
    echo "Invalid Vernier app destination: $target" >&2
    return 1
  fi
  local parent="${target%/*}"
  local name="${target##*/}"
  local name_re='^[[:alnum:]][[:alnum:]. _-]*\.app$'
  if [[ -z "$parent" || "$parent" == "/" || ! "$name" =~ $name_re ]]; then
    echo "Invalid Vernier app destination: $target" >&2
    return 1
  fi
  local resolved real_parent
  resolved="$(python3 - "$target" <<'PY'
import os
import sys

parent, name = os.path.split(sys.argv[1])
if not parent or parent == "/":
    raise SystemExit(1)
norm_parent = os.path.normpath(parent)
if not norm_parent or norm_parent == "/":
    raise SystemExit(1)
real_parent = os.path.realpath(parent)
if not real_parent or real_parent == "/":
    raise SystemExit(1)
print(os.path.join(real_parent, name))
PY
  )" || {
    echo "Invalid Vernier app destination: $target" >&2
    return 1
  }
  real_parent="${resolved%/*}"
  if [[ -z "$resolved" || -z "$real_parent" || "$real_parent" == "/" || -L "$resolved" ]]; then
    echo "Invalid Vernier app destination: $target" >&2
    return 1
  fi
  printf '%s\n' "$resolved"
}

reject_unsafe_rm_target() {
  local target="${1:-}"
  if [[ -z "$target" || "$target" == *$'\n'* || "$target" == *$'\r'* ]]; then
    echo "Refusing unsafe removal target: <empty>" >&2
    return 1
  fi
  local trimmed="$target"
  while [[ "$trimmed" == */ ]]; do
    trimmed="${trimmed%/}"
  done
  if [[ -z "$trimmed" || "$trimmed" == "." || "$trimmed" == ".." ||
        -L "$target" || -L "$trimmed" ]]; then
    echo "Refusing unsafe removal target: $target" >&2
    return 1
  fi
  if ! python3 - "$target" <<'PY'
import os
import sys

raw = sys.argv[1]
if not raw or "\n" in raw or "\r" in raw:
    raise SystemExit(1)
stripped = raw.rstrip("/")
if not stripped or stripped in (".", "..") or os.path.islink(stripped):
    raise SystemExit(1)
norm = os.path.normpath(stripped)
if norm in ("/", ".", "..") or os.path.islink(norm):
    raise SystemExit(1)
if os.path.isabs(norm):
    abs_norm = norm
    parts = [p for p in norm.split("/") if p]
else:
    rel_parts = [p for p in norm.split("/") if p and p != "."]
    if len(rel_parts) < 2 or ".." in rel_parts:
        raise SystemExit(1)
    abs_norm = os.path.abspath(norm)
    parts = [p for p in abs_norm.split("/") if p]
if len(parts) < 2:
    raise SystemExit(1)
parent, name = os.path.split(abs_norm)
if not parent or parent == "/" or name in ("", ".", ".."):
    raise SystemExit(1)
real_parent = os.path.realpath(parent)
resolved = os.path.join(real_parent, name)
if os.path.islink(resolved):
    raise SystemExit(1)
resolved_parts = [p for p in resolved.split("/") if p]
if len(resolved_parts) < 2:
    raise SystemExit(1)
home = os.environ.get("HOME", "")
if home:
    home_norm = os.path.normpath(home)
    home_real = os.path.realpath(home)
    if abs_norm in (home_norm, home_real) or resolved in (home_norm, home_real):
        raise SystemExit(1)
PY
  then
    echo "Refusing unsafe removal target: $target" >&2
    return 1
  fi
}

atomic_swap_vernier_bundle() {
  local target="${1:-}" staged="${2:-}" expected_dev_ino="${3:-}"
  if [[ -z "$target" || -z "$staged" || -z "$expected_dev_ino" ]]; then
    echo "atomic_swap_vernier_bundle requires target, staged, and expected dev:ino" >&2
    return 1
  fi
  python3 - "$target" "$staged" "$expected_dev_ino" <<'PY'
import ctypes
import fcntl
import os
import stat
import sys

target, staged, expected = sys.argv[1], sys.argv[2], sys.argv[3]
staged_st = os.lstat(staged)
if not stat.S_ISDIR(staged_st.st_mode):
    raise SystemExit(f"Staged bundle is not a directory: {staged}")

fd = os.open(target, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
try:
    fcntl.flock(fd, fcntl.LOCK_EX)
    opened = os.fstat(fd)
    if f"{opened.st_dev}:{opened.st_ino}" != expected:
        raise SystemExit("Vernier target changed before swap (fstat mismatch).")
    current = os.lstat(target)
    if f"{current.st_dev}:{current.st_ino}" != expected:
        raise SystemExit("Vernier target changed before swap (path mismatch).")
    libc = ctypes.CDLL(None, use_errno=True)
    renamex_np = libc.renamex_np
    renamex_np.argtypes = [ctypes.c_char_p, ctypes.c_char_p, ctypes.c_uint]
    renamex_np.restype = ctypes.c_int
    RENAME_SWAP = 0x00000002  # <sys/stdio.h>
    if renamex_np(os.fsencode(staged), os.fsencode(target), RENAME_SWAP) != 0:
        err = ctypes.get_errno()
        raise SystemExit(f"Atomic swap failed for {target}: {os.strerror(err)}")
finally:
    os.close(fd)
PY
}

atomic_install_new_bundle() {
  local target="${1:-}" staged="${2:-}"
  if [[ -z "$target" || -z "$staged" ]]; then
    echo "atomic_install_new_bundle requires target and staged paths" >&2
    return 1
  fi
  python3 - "$target" "$staged" <<'PY'
import ctypes
import errno
import os
import stat
import sys

target, staged = sys.argv[1], sys.argv[2]
staged_st = os.lstat(staged)
if not stat.S_ISDIR(staged_st.st_mode):
    raise SystemExit(f"Staged bundle is not a directory: {staged}")

libc = ctypes.CDLL(None, use_errno=True)
renamex_np = libc.renamex_np
renamex_np.argtypes = [ctypes.c_char_p, ctypes.c_char_p, ctypes.c_uint]
renamex_np.restype = ctypes.c_int
RENAME_EXCL = 0x00000004  # <sys/stdio.h>
if renamex_np(os.fsencode(staged), os.fsencode(target), RENAME_EXCL) != 0:
    err = ctypes.get_errno()
    if err == errno.EEXIST:
        raise SystemExit(f"Target already exists during install ({target}): EEXIST ({os.strerror(err)})")
    raise SystemExit(f"Atomic install failed for {target}: {os.strerror(err)}")
PY
}

verify_vernier_bundle() {
  local app="$1" path
  for path in "$app" "$app/Contents" "$app/Contents/MacOS" "$app/Contents/Helpers" "$app/Contents/Resources"; do
    if [[ -L "$path" || ! -d "$path" ]]; then
      echo "Expected a Vernier application bundle: $app" >&2
      return 1
    fi
  done
  local info="$app/Contents/Info.plist"
  local executable="$app/Contents/MacOS/Vernier"
  local desk="$app/Contents/Helpers/vrn-desk"
  if [[ -L "$info" || -L "$executable" || ! -x "$executable" || -L "$desk" || ! -x "$desk" ||
        "$(/usr/libexec/PlistBuddy -c 'Print CFBundleIdentifier' "$info" 2>/dev/null)" != dev.vernier.desk ]]; then
    echo "Expected a Vernier application bundle: $app" >&2
    return 1
  fi
}

bundle_process_ids() {
  local target="$1" status=0 result
  [[ -f "$target" ]] || return 0
  result="$(lsof -a -d txt -Fp -- "$target" 2>&1)" || status=$?
  if [[ "$status" == 1 && -z "$result" ]]; then return 0; fi
  if [[ "$status" != 0 ]]; then
    printf 'Unable to inspect processes for %s: %s\n' "$target" "$result" >&2
    return 1
  fi
  printf '%s\n' "$result" | sed -n 's/^p\([1-9][0-9]*\)$/\1/p'
}

wait_for_bundle_pid() {
  local target="$1" pid="$2" delay="$3" attempt ids
  [[ "$pid" =~ ^[1-9][0-9]*$ ]] || return 0
  for ((attempt=0; attempt<delay; attempt++)); do
    ids="$(bundle_process_ids "$target")" || return 1
    if ! grep -Fxq "$pid" <<<"$ids"; then return 0; fi
    sleep 0.1
  done
}

stop_bundle_processes() {
  local app="$1" app_bin="$1/Contents/MacOS/Vernier" desk_bin="$1/Contents/Helpers/vrn-desk"
  local target ids pid attempt
  wait_for_bundle_pid "$app_bin" "${2:-}" 40 || return 1
  wait_for_bundle_pid "$desk_bin" "${3:-}" 30 || return 1
  for target in "$app_bin" "$desk_bin"; do
    ids="$(bundle_process_ids "$target")" || return 1
    for pid in $ids; do
      kill -TERM "$pid" 2>/dev/null || true
    done
    for ((attempt=0; attempt<50 && ${#ids}>0; attempt++)); do
      sleep 0.1
      ids="$(bundle_process_ids "$target")" || return 1
    done
    if [[ -n "$ids" ]]; then
      printf 'The process for %s is still running; left %s in place\n' "$target" "$app" >&2
      return 1
    fi
  done
}
