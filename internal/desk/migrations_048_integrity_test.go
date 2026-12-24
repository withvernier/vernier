package desk

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const migration048Name = "048_desk_meta_pk_and_dispatch_integrity.sql"

func TestMigration048Integrity(t *testing.T) {
	entries, err := fs.ReadDir(extraMigrationFS, extraMigrationsDir)
	if err != nil {
		t.Fatal(err)
	}
	priorMigrations := fstest.MapFS{}
	for _, entry := range entries {
		if !entry.IsDir() && entry.Name() < migration048Name {
			priorMigrations[extraMigrationsDir+"/"+entry.Name()] = &fstest.MapFile{
				Data: []byte(mustLoadExtraMigrationSQL(entry.Name())),
			}
		}
	}

	t.Run("upgrade", func(t *testing.T) {
		ctx := t.Context()
		pool, app := prepareMigration048(t, priorMigrations)
		mustExec(t, ctx, pool, `UPDATE ctx_next.desk_meta SET rev = 54321`)
		mustExec(t, ctx, pool, `
			INSERT INTO ctx_next.coordinator_dispatch (id, task_key, part_key, resumed_by_dispatch_id)
			OVERRIDING SYSTEM VALUE VALUES
				(101, 'self', 'R1', 101),
				(102, 'linked', 'R1', 103),
				(103, 'target', 'R1', NULL)`)

		_, trace, err := migrationsFor(app).migrateWithTrace(ctx)
		if err != nil || !slices.Contains(trace, migration048Name) {
			t.Fatalf("apply %s: trace=%v, err=%v", migration048Name, trace, err)
		}
		assertRepeatMigrateNoop(t, ctx, app)
		assertMigration048DeskMeta(t, pool)
		assertMigration048Dispatch(t, pool)
		assertRowInt(t, ctx, pool, `
			SELECT count(*) FROM pg_index
			WHERE indrelid = 'ctx_next.message_task'::regclass
				AND indisvalid AND indpred IS NULL AND indnkeyatts = 2
				AND pg_get_indexdef(indexrelid, 1, true) = 'task_id'
				AND pg_get_indexdef(indexrelid, 2, true) = 'message_id'`, 1)
	})

	for _, tc := range []struct {
		name  string
		setup string
		rows  int
	}{
		{"empty desk_meta", `DELETE FROM ctx_next.desk_meta`, 0},
		{"multiple desk_meta rows", `INSERT INTO ctx_next.desk_meta (schema_version, rev) VALUES (1, 2)`, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			pool, app := prepareMigration048(t, priorMigrations)
			mustExec(t, ctx, pool, tc.setup)

			_, _, err := migrationsFor(app).migrateWithTrace(ctx)
			pgErr := assertMigration048PGError(t, err, "23514")
			if want := fmt.Sprintf("desk_meta must contain exactly one row (found %d)", tc.rows); pgErr.Message != want {
				t.Fatalf("migration error = %q, want %q", pgErr.Message, want)
			}
			assertRowInt(t, ctx, pool, `SELECT count(*) FROM ctx_next.desk_meta`, tc.rows)
			assertRowInt(t, ctx, pool, `SELECT count(*) FROM ctx_next.desk_extra_migrations WHERE version_id = 48`, 0)
		})
	}
}

func prepareMigration048(t *testing.T, priorMigrations fstest.MapFS) (*pgxpool.Pool, *App) {
	t.Helper()
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-mig-048-")
	assertRowInt(t, ctx, pool, `SELECT current_setting('server_version_num')::integer / 10000`, 17)
	app := &App{db: pool}
	if _, _, err := migrationsFor(app).migrateWithExtraFS(ctx, priorMigrations, extraMigrationsDir); err != nil {
		t.Fatalf("migrate before 048: %v", err)
	}
	return pool, app
}

func assertMigration048DeskMeta(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := t.Context()
	assertRowInt(t, ctx, pool, `SELECT count(*) FROM ctx_next.desk_meta WHERE id = 1 AND schema_version = 1 AND rev = 54321`, 1)
	assertRowInt(t, ctx, pool, `
		SELECT count(*) FROM pg_constraint
		WHERE conrelid = 'ctx_next.desk_meta'::regclass
			AND contype = 'p' AND pg_get_constraintdef(oid) = 'PRIMARY KEY (id)'`, 1)
	_, err := pool.Exec(ctx, `INSERT INTO ctx_next.desk_meta (schema_version, rev) VALUES (1, 2)`)
	assertMigration048PGError(t, err, "23505")
	_, err = pool.Exec(ctx, `INSERT INTO ctx_next.desk_meta (id, schema_version, rev) VALUES (2, 1, 2)`)
	assertMigration048PGError(t, err, "23514")
}

func assertMigration048Dispatch(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := t.Context()
	assertRowInt(t, ctx, pool, `SELECT count(*) FROM ctx_next.coordinator_dispatch WHERE id IN (101, 103) AND resumed_by_dispatch_id IS NULL`, 2)
	assertRowInt(t, ctx, pool, `SELECT count(*) FROM ctx_next.coordinator_dispatch WHERE id = 102 AND resumed_by_dispatch_id = 103`, 1)
	assertRowInt(t, ctx, pool, `
		SELECT count(*) FROM pg_constraint
		WHERE conrelid = 'ctx_next.coordinator_dispatch'::regclass
			AND conname = 'coordinator_dispatch_no_self_resume' AND convalidated`, 1)
	_, err := pool.Exec(ctx, `UPDATE ctx_next.coordinator_dispatch SET resumed_by_dispatch_id = id WHERE id = 101`)
	assertMigration048PGError(t, err, "23514")
	mustExec(t, ctx, pool, `UPDATE ctx_next.coordinator_dispatch SET resumed_by_dispatch_id = 102 WHERE id = 101`)
}

func assertMigration048PGError(t *testing.T, err error, code string) *pgconn.PgError {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != code {
		t.Fatalf("expected PostgreSQL error %s, got %v", code, err)
	}
	return pgErr
}
