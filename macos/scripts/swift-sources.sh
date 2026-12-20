#!/usr/bin/env bash
# Deterministic recursive listing of Swift sources with optional exclusions.

list_swift_sources() {
  local sources_dir=""
  local excludes=()
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --exclude)
        if [[ $# -lt 2 ]]; then
          echo "ERROR: --exclude requires an argument" >&2
          return 2
        fi
        excludes+=("$2")
        shift 2
        ;;
      --exclude=*)
        excludes+=("${1#--exclude=}")
        shift
        ;;
      --)
        shift
        break
        ;;
      -*)
        echo "ERROR: unknown option: $1" >&2
        return 2
        ;;
      *)
        if [[ -n "$sources_dir" ]]; then
          echo "ERROR: unexpected argument: $1" >&2
          return 2
        fi
        sources_dir="$1"
        shift
        ;;
    esac
  done

  if [[ -z "$sources_dir" ]]; then
    local script_dir
    script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
    sources_dir="$(cd "$script_dir/.." && pwd)/Sources"
  fi

  if [[ ! -d "$sources_dir" ]]; then
    echo "ERROR: Swift sources directory not found: $sources_dir" >&2
    return 1
  fi

  local find_args=("$sources_dir" -type f -name '*.swift')
  if [[ ${#excludes[@]} -gt 0 ]]; then
    local pattern
    for pattern in "${excludes[@]}"; do
      if [[ "$pattern" == */* ]]; then
        find_args+=(! -path "$pattern")
      else
        find_args+=(! -name "$pattern")
      fi
    done
  fi

  find "${find_args[@]}" | LC_ALL=C sort
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  set -euo pipefail
  list_swift_sources "$@"
fi
