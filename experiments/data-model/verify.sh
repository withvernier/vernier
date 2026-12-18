#!/usr/bin/env bash
# Run only against an isolated cluster. No TCP listener and no calls to the current Hub.
set -euo pipefail
cd "$(dirname "$0")"
root="$(mktemp -d /tmp/ctx-model.XXXXXXXX)"
bin="$(pg_config --bindir)"
cleanup() {
  if [[ -f "$root/data/postmaster.pid" ]]; then
    "$bin/pg_ctl" -D "$root/data" -m fast -w stop >/dev/null || return 1
  fi
  rm -rf -- "$root"
}
trap cleanup EXIT
unset PGHOST PGHOSTADDR PGPORT PGDATABASE PGUSER PGSERVICE PGOPTIONS
"$bin/initdb" -D "$root/data" -U ctx_owner -A trust --no-locale -E UTF8 >/dev/null
"$bin/pg_ctl" -D "$root/data" -l "$root/server.log" -o "-c listen_addresses='' -k $root" -w start >/dev/null
"$bin/psql" -X -q -h "$root" -U ctx_owner -d postgres -v ON_ERROR_STOP=1 -1 -f schema.sql
"$bin/psql" -X -q -h "$root" -U ctx_owner -d postgres -v ON_ERROR_STOP=1 -f cases.sql
