#!/usr/bin/env bash
# Called after swiftc and before signing the app bundle.
set -euo pipefail

if (( $# < 4 )); then
  echo "usage: $0 executable resources target sources..." >&2
  exit 2
fi
binary=$1
resources=$2
target=$3
shift 3

if ! processor=$(xcrun --find appintentsmetadataprocessor 2>/dev/null); then
  echo "warning: Install full Xcode for Shortcuts metadata. Vernier URLs remain available." >&2
  exit 0
fi

work=$(mktemp -d "${TMPDIR:-/tmp}/vernier-intents.XXXXXX")
trap 'rm -rf "$work"' EXIT
sdk=$(xcrun --sdk macosx --show-sdk-path)
toolchain=$(cd "$(dirname "$processor")/../.." && pwd)
module=$(basename "$binary")
bundle=$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$resources/../Info.plist")
printf '%s\n' "$@" > "$work/sources"
printf '%s\n' '["AppIntent","AppShortcutsProvider","AppEnum","AppEntity"]' > "$work/protocols.json"
printf '%s\n' "$work/$module.swiftconstvalues" > "$work/values"

# Reuse the app's source list without relinking the executable.
xcrun swiftc -parse-as-library -target "$target" -sdk "$sdk" -module-name "$module" \
  -whole-module-optimization -emit-module -emit-module-path "$work/$module.swiftmodule" \
  -Xfrontend -const-gather-protocols-file -Xfrontend "$work/protocols.json" \
  -emit-const-values-path "$work/$module.swiftconstvalues" "$@"

"$processor" --toolchain-dir "$toolchain" --module-name "$module" --sdk-root "$sdk" \
  --xcode-version "$(xcodebuild -version | awk '/Build version/ {print $3}')" \
  --platform-family macOS --deployment-target "${target##*macosx}" \
  --bundle-identifier "$bundle" --target-triple "$target" --output "$resources" \
  --binary-file "$binary" --source-file-list "$work/sources" --swift-const-vals-list "$work/values" \
  --compile-time-extraction
test -s "$resources/Metadata.appintents/extract.actionsdata"
