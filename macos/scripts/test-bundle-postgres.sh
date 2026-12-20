#!/usr/bin/env bash
# Smoke-test the staged or signed PostgreSQL runtime in a fresh Unix-socket cluster.
set -euo pipefail

WORK_DIR="$(mktemp -d /tmp/vrn-pg-smoke.XXXXXX)"
DATA="$WORK_DIR/data"
BIN=""
pg() {
  local tool="$1"
  shift
  env -i HOME="$WORK_DIR" PATH=/usr/bin:/bin LC_ALL=C "$BIN/$tool" "$@"
}
cleanup() {
  if [[ -f "$DATA/postmaster.pid" ]]; then
    pg pg_ctl -D "$DATA" -m fast -w stop >/dev/null || return 1
  fi
  rm -rf "$WORK_DIR"
}
trap cleanup EXIT

if [[ $# == 0 ]]; then
  RUNTIME="$WORK_DIR/isolated runtime"
  bash "$(dirname "$0")/bundle-postgres.sh" "$RUNTIME"
else
  RUNTIME="$1"
fi
BIN="$RUNTIME/bin"
for tool in postgres initdb pg_ctl pg_dump psql; do
  codesign --verify --strict "$BIN/$tool"
  lipo "$BIN/$tool" -verify_arch arm64 x86_64
  pg "$tool" --version
done
pg initdb -D "$DATA" --no-locale -E UTF8 -A trust -U vrn_local >"$WORK_DIR/initdb.log"
if ! pg pg_ctl -D "$DATA" -l "$WORK_DIR/server.log" -w -o "-c listen_addresses='' -k '$WORK_DIR'" start; then
  cat "$WORK_DIR/server.log" >&2
  exit 1
fi

db_args=(-h "$WORK_DIR" -U vrn_local -d postgres)
pg psql "${db_args[@]}" -X -v ON_ERROR_STOP=1 -c "
  CREATE SCHEMA vrn_smoke;
  CREATE EXTENSION pg_trgm WITH SCHEMA vrn_smoke;
  CREATE TABLE vrn_smoke.sample (value text);
  INSERT INTO vrn_smoke.sample VALUES ('relocatable');
  CREATE INDEX ON vrn_smoke.sample USING gin (value vrn_smoke.gin_trgm_ops);
"
pg pg_dump "${db_args[@]}" --schema vrn_smoke --no-owner --file "$WORK_DIR/snapshot.sql"
# A schema-filtered dump does not include extension creation. Insert it before
# the first dependent object, as Vernier's restore does for the trigram index.
{
  printf 'DROP SCHEMA vrn_smoke CASCADE;\n'
  sed '/^CREATE SCHEMA vrn_smoke;$/a\
CREATE EXTENSION pg_trgm WITH SCHEMA vrn_smoke;
' "$WORK_DIR/snapshot.sql"
} > "$WORK_DIR/restore.sql"
pg psql "${db_args[@]}" -X --single-transaction -v ON_ERROR_STOP=1 -f "$WORK_DIR/restore.sql" >"$WORK_DIR/restore.log"
test "$(pg psql "${db_args[@]}" -XAt -c 'SELECT value FROM vrn_smoke.sample')" = relocatable
