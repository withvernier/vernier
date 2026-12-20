#!/bin/sh
# Unified CI & local quality gate:
# 1) Strict C4 architecture reflexion check
# 2) Erosion ratchet comparison against base commit (Go + TS/TSX file sizes, main vs test, excluding generated code)
# 3) Freshness check for OpenAPI schema, Orval client, and embedded UI (via scripts/check-ui-build.sh, before any build overwrites files)
set -eu

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$ROOT_DIR"

base_ref="${VRN_QUALITY_BASE:-}"
skip_arch=0
skip_erosion=0
skip_sync=0
full_erosion=0
source_only=0

while [ "$#" -gt 0 ]; do
  case "$1" in
    --base)
      if [ "$#" -lt 2 ]; then
        echo "Ошибка: флаг --base требует аргумент REF" >&2
        exit 2
      fi
      base_ref="$2"
      shift 2
      ;;
    --base=*)
      base_ref="${1#--base=}"
      shift
      ;;
    --full-erosion)
      full_erosion=1
      shift
      ;;
    --skip-arch)
      skip_arch=1
      shift
      ;;
    --skip-erosion)
      skip_erosion=1
      shift
      ;;
    --skip-sync)
      skip_sync=1
      shift
      ;;
    --source-only)
      source_only=1
      shift
      ;;
    -h|--help)
      echo "Usage: scripts/check-quality.sh --base REF [--full-erosion] [--skip-arch] [--skip-erosion] [--skip-sync] [--source-only]"
      exit 0
      ;;
    *)
      echo "Неизвестный аргумент: $1" >&2
      echo "Usage: scripts/check-quality.sh --base REF [--full-erosion] [--skip-arch] [--skip-erosion] [--skip-sync] [--source-only]" >&2
      exit 2
      ;;
  esac
done

validate_base_ref() {
  ref="$1"
  if [ -z "$ref" ]; then
    echo "Ошибка: базовый коммит не указан (--base REF или VRN_QUALITY_BASE). Пустое сравнение не считается успешной проверкой." >&2
    exit 1
  fi
  case "$ref" in
    0000000000000000000000000000000000000000|0000000000000000000000000000000000000000000000000000000000000000)
      echo "Ошибка: базовый коммит недоступен (получен нулевой SHA $ref). Укажите доступный коммит базы (например origin/main)." >&2
      exit 1
      ;;
  esac
  if ! git rev-parse --verify "${ref}^{commit}" >/dev/null 2>&1; then
    shallow="$(git rev-parse --is-shallow-repository 2>/dev/null || echo unknown)"
    echo "Ошибка: базовый коммит '$ref' недоступен в локальном Git-репозитории (shallow=$shallow). Выполните checkout с fetch-depth: 0 или git fetch базовой ветки." >&2
    exit 1
  fi
}

vrn_tmp=""
vrn_bin=""
cleanup_vrn_tmp() {
  if [ -n "$vrn_tmp" ]; then
    rm -rf "$vrn_tmp"
    vrn_tmp=""
  fi
}
trap cleanup_vrn_tmp EXIT
trap 'cleanup_vrn_tmp; trap - INT; kill -INT $$' INT
trap 'cleanup_vrn_tmp; trap - TERM; kill -TERM $$' TERM

ensure_vrn_bin() {
  if [ -n "$vrn_bin" ]; then
    return
  fi
  if [ -n "${VRN_BIN:-}" ] && [ -x "$VRN_BIN" ]; then
    vrn_bin="$VRN_BIN"
    return
  fi
  vrn_tmp="$(mktemp -d "${TMPDIR:-/tmp}/vrn-quality.XXXXXX")"
  go build -o "$vrn_tmp/vrn" ./cmd/vrn
  vrn_bin="$vrn_tmp/vrn"
}

if [ "$skip_arch" -eq 0 ]; then
  ensure_vrn_bin
  echo "==> [1/3] Строгая проверка C4-архитектуры (arch check -reflexion -strict)"
  "$vrn_bin" agent arch check -reflexion -strict
fi

if [ "$skip_erosion" -eq 0 ]; then
  validate_base_ref "$base_ref"
  resolved_base="$(git rev-parse --verify "${base_ref}^{commit}")"
  ensure_vrn_bin
  echo "==> [2/3] Проверка эрозии относительно базы $base_ref ($resolved_base)"
  "$vrn_bin" agent arch check -erosion -base "$resolved_base"
  if [ "$full_erosion" -eq 1 ]; then
    echo "==> [info] Полный отчёт по остаточному техническому долгу (arch check -erosion)"
    "$vrn_bin" agent arch check -erosion || true
  fi
fi

if [ "$skip_sync" -eq 0 ]; then
  if [ "$source_only" -eq 1 ]; then
    echo "==> [3/3] Проверка компилируемости исходников OpenAPI, Orval и UI (scripts/check-ui-build.sh --source-only)"
    sh "$SCRIPT_DIR/check-ui-build.sh" --source-only
  else
    echo "==> [3/3] Проверка актуальности OpenAPI, Orval и встроенного UI (scripts/check-ui-build.sh --all)"
    sh "$SCRIPT_DIR/check-ui-build.sh" --all
  fi
fi

echo "==> Все проверки качества пройдены"
