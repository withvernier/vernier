#!/bin/sh
set -eu

REPO="${VRN_REPO:-${VRN_GITHUB_REPO:-withvernier/vernier}}"
VERSION="${VRN_VERSION:-latest}"
INSTALL_DIR="${VRN_INSTALL_DIR:-$HOME/.local/bin}"

detect_os() {
  case "$(uname -s)" in
    Darwin) printf 'darwin' ;;
    Linux)  printf 'linux' ;;
    *)
      printf 'error: unsupported OS: %s\n' "$(uname -s)" >&2
      exit 1
      ;;
  esac
}

detect_arch() {
  case "$(uname -m)" in
    x86_64|amd64)  printf 'amd64' ;;
    arm64|aarch64) printf 'arm64' ;;
    *)
      printf 'error: unsupported architecture: %s\n' "$(uname -m)" >&2
      exit 1
      ;;
  esac
}

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    printf 'error: sha256sum or shasum is required for checksum verification\n' >&2
    exit 1
  fi
}

valid_checksum() {
  [ "${#1}" -eq 64 ] || return 1
  case "$1" in *[!0123456789abcdefABCDEF]*) return 1 ;; esac
}

loopback_http() {
  case "$1" in
    http://127.0.0.1/*) return 0 ;;
    http://127.0.0.1:*)
      port="${1#http://127.0.0.1:}"
      port="${port%%/*}"
      case "$port" in ''|*[!0-9]*) return 1 ;; *) return 0 ;; esac ;;
  esac
  return 1
}

download() {
  url="$1"
  dest="$2"
  send_token="$GITHUB_AUTH"
  redirects=0
  while [ "$redirects" -le 50 ]; do
    case "$url" in
      https://*) ;;
      *) if [ "$LOCAL_MIRROR" != 1 ] || ! loopback_http "$url"; then
           printf 'error: download requires HTTPS outside a pinned loopback mirror\n' >&2
           return 1
         fi ;;
    esac
    authority="${url#*://}"
    case "${authority%%/*}" in
      *@*) printf 'error: credentials embedded in download URLs are not supported\n' >&2; return 1 ;;
    esac
    case "$url" in https://github.com/*) ;; *) send_token=0 ;; esac
    set -- --disable --silent --show-error --globoff --proto '=http,https'
    if [ "$send_token" = 1 ]; then
      set -- "$@" --header "@$TMP_DIR/github-auth"
    fi
    result="$(curl "$@" --output "$dest" --write-out '%{http_code} %{redirect_url}' -- "$url")" || return 1
    case "${result%% *}" in
      200) return 0 ;;
      301|302|303|307|308)
        url="${result#* }"
        redirects=$((redirects + 1)) ;;
      *) printf 'error: download failed with HTTP %s\n' "${result%% *}" >&2; return 1 ;;
    esac
  done
  printf 'error: too many download redirects\n' >&2
  return 1
}

OS="$(detect_os)"
ARCH="$(detect_arch)"
PRIMARY="vrn-${OS}-${ARCH}"
DESK="vrn-desk-${OS}-${ARCH}"
if [ "${1:-}" = "--list-assets" ]; then
  printf '%s\n' "$PRIMARY" "$DESK"
  exit 0
fi

GITHUB_AUTH=0
LOCAL_MIRROR=0
CHECKSUMS_PIN="${VRN_CHECKSUMS_SHA256:-}"
if [ -n "${VRN_BASE_URL:-}" ]; then
  BASE_URL="${VRN_BASE_URL%/}"
  if ! valid_checksum "$CHECKSUMS_PIN"; then
    printf 'error: VRN_BASE_URL requires an independently obtained VRN_CHECKSUMS_SHA256\n' >&2
    exit 1
  fi
  if loopback_http "${BASE_URL}/"; then
    LOCAL_MIRROR=1
  fi
else
  if [ "$VERSION" = "latest" ]; then
    BASE_URL="https://github.com/${REPO}/releases/latest/download"
  else
    BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
  fi
  if [ -n "${GITHUB_TOKEN:-}" ]; then GITHUB_AUTH=1; fi
fi
if [ -n "$CHECKSUMS_PIN" ] && ! valid_checksum "$CHECKSUMS_PIN"; then
  printf 'error: VRN_CHECKSUMS_SHA256 must contain 64 hexadecimal digits\n' >&2
  exit 1
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT INT TERM
if [ "$GITHUB_AUTH" = 1 ]; then
  (umask 077; printf 'Authorization: Bearer %s\n' "$GITHUB_TOKEN" > "$TMP_DIR/github-auth")
fi

CHECKSUMS_FILE="$TMP_DIR/checksums.txt"
download "${BASE_URL}/checksums.txt" "$CHECKSUMS_FILE"
if [ -n "$CHECKSUMS_PIN" ] && [ "$(sha256_file "$CHECKSUMS_FILE")" != "$(printf '%s' "$CHECKSUMS_PIN" | tr '[:upper:]' '[:lower:]')" ]; then
  printf 'error: SHA-256 mismatch for checksums.txt\n' >&2
  exit 1
fi

verify_binary() {
  asset_name="$1"
  tmp_bin="$TMP_DIR/$asset_name"
  download "${BASE_URL}/${asset_name}" "$tmp_bin"

  expected="$(awk -v name="$asset_name" '$2 == name || $2 == "*"name {print tolower($1); exit}' "$CHECKSUMS_FILE")"
  if ! valid_checksum "$expected"; then
    printf 'error: valid checksum entry not found for %s\n' "$asset_name" >&2
    exit 1
  fi

  actual="$(sha256_file "$tmp_bin" | tr '[:upper:]' '[:lower:]')"
  if [ "$actual" != "$expected" ]; then
    printf 'error: SHA-256 mismatch for %s (expected %s, got %s)\n' "$asset_name" "$expected" "$actual" >&2
    exit 1
  fi
}

install_binary() {
  chmod +x "$TMP_DIR/$1"
  mv "$TMP_DIR/$1" "${INSTALL_DIR}/$2"
  printf 'Installed %s -> %s/%s (SHA-256 verified)\n' "$1" "$INSTALL_DIR" "$2"
}

verify_binary "$PRIMARY"
verify_binary "$DESK"
mkdir -p "$INSTALL_DIR"
install_binary "$PRIMARY" vrn
install_binary "$DESK" vrn-desk

case ":${PATH:-}:" in
  *":${INSTALL_DIR}:"*) ;;
  *)
    printf '\nAdd %s to your PATH:\n  export PATH="%s:$PATH"\n' "$INSTALL_DIR" "$INSTALL_DIR"
    ;;
esac

printf '\nNext steps:\n'
printf '  1. vrn setup     # configure skills, rules, and local binaries\n'
printf '  2. vrn init      # initialize OpenSpec and harness hooks in your repo\n'
printf '  3. vrn doctor    # verify PostgreSQL, Git, hooks, and vrn-desk\n'
