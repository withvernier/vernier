#!/usr/bin/env bash
# One owner per suite. Packages still run concurrently and get private databases.
set -euo pipefail

go_bin="${GO:-go}"
race=()
skip=${VRN_SKIP_PG_TESTS:-}
for arg in "$@"; do
  case "$arg" in
    -short|-short=true|--short|--short=true) skip=1 ;;
    -race|-race=true) race=(-race) ;;
  esac
done
if [[ -n ${VRN_TEST_PG_SOCKET:-} || $skip = 1 || $skip =~ ^[[:space:]]*[Tt][Rr][Uu][Ee][[:space:]]*$ ]]; then
  exec "$go_bin" test "$@"
fi

# Match the test build mode so go test can reuse the compiled Desk packages.
temp=$(mktemp -d "${TMPDIR:-/tmp}/vrn-test-owner.XXXXXXXX")
trap 'rm -rf "$temp"' EXIT
"$go_bin" test -c ${race[@]+"${race[@]}"} -o "$temp/desk.test" ./internal/desk
"$temp/desk.test" --desktest-run "$go_bin" "$@"
