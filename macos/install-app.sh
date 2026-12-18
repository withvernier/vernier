#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
APP_SRC="$ROOT_DIR/macos/build/Vernier.app"
APP_DST="/Applications/Vernier.app"

if [[ ! -d "$APP_SRC" ]]; then
  bash "$ROOT_DIR/macos/build-app.sh"
fi

pkill -f "Vernier.app/Contents/MacOS/Vernier" 2>/dev/null || true
sleep 0.4

rm -rf "$APP_DST"
cp -PR "$APP_SRC" "$APP_DST"
echo "Installed: $APP_DST"
open "$APP_DST"
