#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
matrix="$root/scripts/release-platforms.tsv"

list() {
  local selected="$1" kind os arch requirement suffix
  while IFS=$'\t' read -r kind os arch requirement; do
    case "$kind" in ''|\#*) continue ;; esac
    [[ "$kind" == "$selected" ]] || continue
    case "$kind" in
      cli)
        suffix=""
        if [[ "$os" == windows ]]; then suffix=.exe; fi
        printf '%s\t%s\t%s\t%s\t%s\n' "$os" "$arch" "$requirement" "vrn-$os-$arch$suffix" "vrn-desk-$os-$arch$suffix" ;;
      dmg)
        printf 'Vernier-%s-%s.dmg\n' "$2" "$arch" ;;
    esac
  done <"$matrix"
}

build() {
  local version="$1" go="$2" ldflags="$3" strict="$4" output os arch requirement primary desk
  if [[ ! "$version" =~ ^[[:alnum:]][[:alnum:]._-]*$ ]]; then
    echo "Invalid release version: $version" >&2
    return 1
  fi
  mkdir -p "$root/dist"
  release_stage="$(mktemp -d "$root/dist/.release.XXXXXX")"
  output="$release_stage"
  trap 'rm -rf "$release_stage"' EXIT
  while IFS=$'\t' read -r os arch requirement primary desk; do
    if ! CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" "$go" build -trimpath -ldflags="$ldflags" -o "$output/$primary" ./cmd/vrn ||
       ! CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" "$go" build -trimpath -ldflags="$ldflags" -o "$output/$desk" ./cmd/vrn-desk; then
      if [[ "$requirement" == required || "$strict" == 1 ]]; then
        printf 'Required release binaries for %s/%s failed\n' "$os" "$arch" >&2
        return 1
      fi
      for partial in "$output/$primary" "$output/$desk"; do
        if [[ -f "$partial" ]]; then rm "$partial"; fi
      done
      printf 'Skipping optional release binaries for %s/%s\n' "$os" "$arch" >&2
    fi
  done < <(list cli)
  cp LICENSE scripts/install.sh scripts/install.ps1 "$output/"
  chmod +x "$output/install.sh"
  if command -v sha256sum >/dev/null 2>&1; then
    (cd "$output" && sha256sum vrn-* >checksums.txt)
  else
    (cd "$output" && shasum -a 256 vrn-* >checksums.txt)
  fi
  verify_clis "$output"
  if [[ -e "$root/dist/$version" ]]; then rm -rf "$root/dist/$version"; fi
  mv "$output" "$root/dist/$version"
  trap - EXIT
}

verify_clis() {
  local dir="$1" os arch requirement primary desk checked=0 count actual
  while IFS=$'\t' read -r os arch requirement primary desk; do
    if [[ "$requirement" == optional && ! -e "$dir/$primary" && ! -e "$dir/$desk" ]]; then continue; fi
    if [[ ! -s "$dir/$primary" || ! -s "$dir/$desk" ]]; then
      printf 'Missing release binary pair: %s, %s\n' "$primary" "$desk" >&2
      return 1
    fi
    for actual in "$primary" "$desk"; do
      if ! awk -v file="$actual" '$2 == file || $2 == "*"file { found++ } END { exit found != 1 }' "$dir/checksums.txt"; then
        printf 'Missing or duplicate checksum for %s\n' "$actual" >&2
        return 1
      fi
      checked=$((checked + 1))
    done
  done < <(list cli)
  count="$(find "$dir" -maxdepth 1 -type f -name 'vrn-*' | wc -l)"
  if [[ "$count" -ne "$checked" || "$checked" -eq 0 || "$(wc -l < "$dir/checksums.txt")" -ne "$checked" ]]; then
    printf 'Unexpected release binaries in %s\n' "$dir" >&2
    return 1
  fi
  if command -v sha256sum >/dev/null 2>&1; then
    (cd "$dir" && sha256sum --check checksums.txt)
  else
    (cd "$dir" && shasum -a 256 --check checksums.txt)
  fi
}

verify_dmg() {
  local dir="$1" version="$2" name count
  count="$(find "$dir" -maxdepth 1 -type f -name 'Vernier-*.dmg' | wc -l)"
  local checked=0
  while IFS= read -r name; do
    [[ -s "$dir/$name" ]] || { printf 'Missing disk image %s\n' "$name" >&2; return 1; }
    if ! awk -v file="$name" 'NR == 1 && $2 == file { ok = 1 } END { exit !(NR == 1 && ok) }' "$dir/$name.sha256"; then
      printf 'Invalid disk image checksum manifest: %s\n' "$name.sha256" >&2
      return 1
    fi
    if command -v sha256sum >/dev/null 2>&1; then
      (cd "$dir" && sha256sum --check "$name.sha256")
    else
      (cd "$dir" && shasum -a 256 --check "$name.sha256")
    fi
    checked=$((checked + 1))
  done < <(list dmg "$version")
  [[ "$checked" -gt 0 && "$checked" -eq "$count" ]]
}

# Fail closed when signing credentials are missing or incomplete.
# Ad hoc release signing requires explicit MACOS_ALLOW_ADHOC_RELEASE=true (or local VERNIER_RELEASE_PROFILE=local outside CI).
signing_profile() {
  if [[ -z "${DEVELOPER_ID:-}${CERTIFICATE:-}${CERTIFICATE_PASSWORD:-}${APPLE_ID:-}${APPLE_TEAM_ID:-}${NOTARY_PASSWORD:-}" ]]; then
    if [[ "${MACOS_ALLOW_ADHOC_RELEASE:-}" == "true" ]]; then
      echo local
      return
    fi
    if [[ "${VERNIER_RELEASE_PROFILE:-}" == "local" && "${CI:-}" != "true" && "${GITHUB_ACTIONS:-}" != "true" ]]; then
      echo local
      return
    fi
    echo "Missing macos-release credentials. Refusing silent ad hoc fallback (set MACOS_ALLOW_ADHOC_RELEASE=true to opt in)." >&2
    return 1
  fi
  if [[ "${DEVELOPER_ID:-}" != "Developer ID Application: "?* ||
        -z "${CERTIFICATE:-}" || -z "${CERTIFICATE_PASSWORD:-}" ||
        -z "${APPLE_ID:-}" || -z "${APPLE_TEAM_ID:-}" || -z "${NOTARY_PASSWORD:-}" ]]; then
    echo "Incomplete or invalid macos-release credentials. Refusing ad hoc fallback." >&2
    return 1
  fi
  echo public
}

release_notes() {
  local profile="$1" notes="$2"
  grep -q '[^[:space:]]' "$notes" || return 1
  case "$profile" in
    local)
      cat <<'NOTICE'
> [!WARNING]
> **macOS:** Vernier.app uses an ad hoc signature. Apple has not verified the developer or notarized this build. Gatekeeper may block the first launch. Verify the DMG against its separate `.dmg.sha256` file and review [Apple’s guidance](https://support.apple.com/en-us/102445) before opening it.

NOTICE
      ;;
    public) ;;
    *) echo "Missing or unknown macOS signing profile" >&2; return 1 ;;
  esac
  cat "$notes"
}

case "${1:-}" in
  signing-profile) signing_profile ;;
  release-notes) release_notes "${2:-}" "${3:?notes file required}" ;;
  build) shift; build "$@" ;;
  list-cli) list cli ;;
  list-dmg) list dmg "${2:?release version required}" ;;
  verify-cli) verify_clis "${2:?release directory required}" ;;
  verify-dmg) verify_dmg "${2:?release directory required}" "${3:?release version required}" ;;
  *) printf 'Usage: %s {signing-profile|release-notes|build|list-cli|list-dmg|verify-cli|verify-dmg}\n' "$0" >&2; exit 2 ;;
esac
