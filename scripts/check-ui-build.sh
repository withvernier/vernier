#!/bin/sh
# Run only in a trusted checkout. Validate OpenAPI, Orval, and clean web/ build without writing to it.
# Note (VRN-381): Built UI assets (previously tracked as internal/desk/ui/app.js and
# internal/desk/ui/style.css with "Сборка отличается" comparisons) now live in gitignored
# internal/desk/ui/dist/; --ui verifies clean Vite compilation into a temporary --outDir.
# Usage: scripts/check-ui-build.sh [--ui] [--openapi] [--orval] [--all] [--source-only]
set -eu

cd "$(dirname "$0")/.."

check_openapi=0
check_orval=0
check_ui=0
source_only=0
explicit_target=0

if [ "$#" -eq 0 ]; then
  check_ui=1
else
  for arg in "$@"; do
    case "$arg" in
      --all)
        check_openapi=1
        check_orval=1
        check_ui=1
        explicit_target=1
        ;;
      --openapi|--check-openapi)
        check_openapi=1
        explicit_target=1
        ;;
      --orval|--check-orval)
        check_orval=1
        explicit_target=1
        ;;
      --ui|--check-ui)
        check_ui=1
        explicit_target=1
        ;;
      --source-only)
        source_only=1
        ;;
      -h|--help)
        echo "Usage: scripts/check-ui-build.sh [--ui] [--openapi] [--orval] [--all] [--source-only]"
        exit 0
        ;;
      *)
        echo "Неизвестный флаг: $arg" >&2
        echo "Usage: scripts/check-ui-build.sh [--ui] [--openapi] [--orval] [--all] [--source-only]" >&2
        exit 2
        ;;
    esac
  done
  if [ "$source_only" -eq 1 ] && [ "$explicit_target" -eq 0 ]; then
    check_openapi=1
    check_orval=1
    check_ui=1
  fi
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' INT TERM

compare_dirs() {
  actual_dir="$1"
  expected_dir="$2"
  label="$3"
  local_status=0

  if [ ! -d "$actual_dir" ]; then
    echo "$label: отсутствует каталог $actual_dir" >&2
    return 1
  fi
  if [ ! -d "$expected_dir" ]; then
    echo "$label: отсутствует собранный каталог $expected_dir" >&2
    return 1
  fi

  (cd "$actual_dir" && find . -type f | LC_ALL=C sort) > "$tmp/actual.list"
  (cd "$expected_dir" && find . -type f | LC_ALL=C sort) > "$tmp/expected.list"

  while IFS= read -r rel; do
    [ -n "$rel" ] || continue
    clean="${rel#./}"
    if [ ! -f "$actual_dir/$clean" ]; then
      echo "$label: отсутствует файл $actual_dir/$clean" >&2
      local_status=1
    elif ! cmp -s "$actual_dir/$clean" "$expected_dir/$clean"; then
      echo "$label: отличается файл $actual_dir/$clean" >&2
      local_status=1
    fi
  done < "$tmp/expected.list"

  while IFS= read -r rel; do
    [ -n "$rel" ] || continue
    clean="${rel#./}"
    if [ ! -f "$expected_dir/$clean" ]; then
      echo "$label: лишний устаревший файл $actual_dir/$clean" >&2
      local_status=1
    fi
  done < "$tmp/actual.list"

  return "$local_status"
}

status=0
tmp_openapi="$tmp/openapi.json"
tmp_ui="$tmp/ui-out"

if [ "$check_openapi" -eq 1 ]; then
  go run scripts/gen_openapi.go -out "$tmp_openapi"
  if [ "$source_only" -eq 1 ]; then
    if [ ! -s "$tmp_openapi" ]; then
      echo "Схема OpenAPI пуста: $tmp_openapi" >&2
      status=1
    fi
  elif [ ! -f "web/openapi.json" ] || ! cmp -s "web/openapi.json" "$tmp_openapi"; then
    echo "Схема OpenAPI устарела: web/openapi.json (обновите через: go run scripts/gen_openapi.go -out web/openapi.json)" >&2
    status=1
  fi
fi

if [ "$check_ui" -eq 1 ] || [ "$check_orval" -eq 1 ]; then
  mkdir -p "$tmp/web" "$tmp_ui"
  export VITE_CACHE_DIR="$tmp/vite-cache"
  (cd web && tar --exclude='node_modules' --exclude='./node_modules' -cf - .) | tar -xf - -C "$tmp/web"
  # Keep the check isolated even when the checkout has stale or linked dependencies.
  (cd "$tmp/web" && bun install --frozen-lockfile --ignore-scripts)
fi

if [ "$source_only" -eq 1 ]; then
  if [ "$check_openapi" -eq 1 ] && [ -s "$tmp_openapi" ] && [ -d "$tmp/web" ]; then
    cp "$tmp_openapi" "$tmp/web/openapi.json"
  fi
  if [ "$check_orval" -eq 1 ]; then
    (
      cd "$tmp/web"
      bun run generate:api
    )
  fi
  if [ "$check_ui" -eq 1 ]; then
    if ! (cd "$tmp/web" && bun x tsc --noEmit && bun x vite build --outDir "$tmp_ui"); then
      echo "Сборка UI в режиме --source-only завершилась с ошибкой" >&2
      status=1
    else
      for asset in index.html app.js style.css; do
        if [ ! -s "$tmp_ui/$asset" ]; then
          echo "Сборка UI в режиме --source-only не создала $asset" >&2
          status=1
        fi
      done
    fi
  fi
  exit "$status"
fi

# Run UI build BEFORE Orval generation so stale generated client files are evaluated independently.
# Built UI lives in gitignored internal/desk/ui/dist/, so --ui checks clean compilation into a temp outDir.
if [ "$check_ui" -eq 1 ]; then
  if ! (cd "$tmp/web" && bun x tsc --noEmit && bun x vite build --outDir "$tmp_ui"); then
    echo "Сборка UI завершилась с ошибкой" >&2
    status=1
  else
    for asset in index.html app.js style.css; do
      if [ ! -s "$tmp_ui/$asset" ]; then
        echo "Сборка UI не создала $asset" >&2
        status=1
      fi
    done
  fi
fi

if [ "$check_orval" -eq 1 ]; then
  (
    cd "$tmp/web"
    bun run generate:api
  )
  if ! compare_dirs "web/src/api/generated" "$tmp/web/src/api/generated" "Клиент Orval устарел"; then
    status=1
  fi
fi

exit "$status"
