#!/usr/bin/env bash
set -euo pipefail

major=17
bin="${1:-/usr/lib/postgresql/$major/bin}"
tools=(postgres pg_ctl initdb pg_dump psql)
if [[ $# == 0 ]]; then
  missing=0
  for tool in "${tools[@]}"; do
    if [[ ! -x "$bin/$tool" ]]; then missing=1; fi
  done
  if [[ "$missing" == 1 ]]; then
    sudo apt-get update
    if ! apt-cache show "postgresql-$major" >/dev/null 2>&1; then
      sudo apt-get install -y postgresql-common
      sudo /usr/share/postgresql-common/pgdg/apt.postgresql.org.sh -y
    fi
    sudo apt-get install -y "postgresql-$major" "postgresql-client-$major"
  fi
fi

for tool in "${tools[@]}"; do
  if ! version="$(LC_ALL=C "$bin/$tool" --version 2>/dev/null)" ||
     [[ ! "$version" =~ ^$tool\ \(PostgreSQL\)\ $major\.[0-9]+([[:space:]]|$) ]]; then
    printf 'PostgreSQL %s required at %s/%s; detected: %s\n' "$major" "$bin" "$tool" "${version:-unavailable}" >&2
    exit 1
  fi
  printf '%s\n' "$version"
done
if [[ -n "${GITHUB_ENV:-}" ]]; then
  printf 'VRN_PG_BIN=%s\n' "$bin" >>"$GITHUB_ENV"
fi
