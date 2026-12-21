#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
source "$ROOT_DIR/macos/scripts/app-destination.sh"
APP_SRC="$ROOT_DIR/macos/build/Vernier.app"
APP_DST="$(resolve_app_destination "${VERNIER_APP_DST:-/Applications/Vernier.app}")"
NO_LAUNCH=0
case "${1:-}" in
  "") ;;
  --no-launch) NO_LAUNCH=1 ;;
  *) echo "Usage: $0 [--no-launch]" >&2; exit 2 ;;
esac
if [[ "$APP_SRC" == "$APP_DST" ]]; then
  echo "VERNIER_APP_DST must differ from the build output" >&2
  exit 1
fi

if [[ -e "$APP_DST" || -L "$APP_DST" ]]; then
  verify_vernier_bundle "$APP_DST"
fi
if [[ ! -d "$APP_SRC" ]]; then
  bash "$ROOT_DIR/macos/build-app.sh"
fi
verify_vernier_bundle "$APP_SRC"
parent="$(dirname "$APP_DST")"
mkdir -p "$parent"
stage="$(mktemp -d "$parent/.vernier-install.XXXXXX")"
cleanup() {
  if [[ -n "${stage:-}" && -d "$stage" ]]; then
    reject_unsafe_rm_target "$stage" && rm -rf -- "$stage"
  fi
}
trap cleanup EXIT

cp -PR "$APP_SRC" "$stage/staged.app"
verify_vernier_bundle "$stage/staged.app"
if [[ -e "$APP_DST" || -L "$APP_DST" ]]; then
  verify_vernier_bundle "$APP_DST"
  orig_id="$(stat -f '%d:%i' "$APP_DST")"
  stop_bundle_processes "$APP_DST"
  atomic_swap_vernier_bundle "$APP_DST" "$stage/staged.app" "$orig_id"
  reject_unsafe_rm_target "$stage/staged.app"
  rm -rf -- "$stage/staged.app"
else
  atomic_install_new_bundle "$APP_DST" "$stage/staged.app"
fi
printf 'Installed: %s\n' "$APP_DST"
if [[ "$NO_LAUNCH" != 1 ]]; then open "$APP_DST"; fi
