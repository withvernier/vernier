package desk

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"

	"vernier/internal/desk/desktest"
	"vernier/internal/desk/pgops"
)

func seedPreM7LiveDatabase(t *testing.T, ctx context.Context, db *pgxpool.Pool) {
	t.Helper()
	app := &App{db: db}
	if err := migrationsFor(app).execMigration(ctx, "000_create_schema.sql"); err != nil {
		t.Fatalf("000_create_schema: %v", err)
	}
	sqlDB := stdlib.OpenDBFromPool(db)
	defer sqlDB.Close()
	base, err := newMigrationProvider(sqlDB, newMigrationSession())
	if err != nil {
		t.Fatalf("newMigrationProvider: %v", err)
	}
	if _, err := base.Up(ctx); err != nil {
		t.Fatalf("base.Up: %v", err)
	}
	migrationsFor(app).ensureTrgm(ctx, newMigrationSession())

	// Apply 016..027 directly as legacy probed migrations (no rows in desk_extra_migrations).
	for _, m := range legacyExtraMigrations {
		if _, err := db.Exec(ctx, mustLoadExtraMigrationSQL(m.file)); err != nil {
			t.Fatalf("apply legacy %s: %v", m.file, err)
		}
	}

	// Apply 028..036 through goose extra migrations (matching pre-M7 production DBs).
	allExtra, err := pgops.DiscoverExtraMigrations(extraMigrationFS, extraMigrationsDir)
	if err != nil {
		t.Fatalf("DiscoverExtraMigrations: %v", err)
	}
	var post027 []pgops.ExtraMigration
	for _, em := range allExtra {
		if em.Version >= 28 {
			post027 = append(post027, em)
		}
	}
	var executed []string
	extraProvider, err := pgops.NewExtraMigrationProvider(sqlDB, post027, &executed)
	if err != nil {
		t.Fatalf("NewExtraMigrationProvider: %v", err)
	}
	if _, err := extraProvider.Up(ctx); err != nil {
		t.Fatalf("apply 028..036: %v", err)
	}
	assertRowInt(t, ctx, db, "SELECT count(*) FROM ctx_next.desk_extra_migrations WHERE version_id BETWEEN 16 AND 27", 0)
	assertRowInt(t, ctx, db, "SELECT count(*) FROM ctx_next.desk_extra_migrations WHERE version_id >= 28", len(post027))
}

func assertMigration034Intact(t *testing.T, ctx context.Context, db *pgxpool.Pool) {
	t.Helper()
	var fnDef string
	err := db.QueryRow(ctx, `
		SELECT pg_get_functiondef(p.oid)
		FROM pg_proc p
		JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = 'ctx_next' AND p.proname = 'validate_answer'
	`).Scan(&fnDef)
	if err != nil {
		t.Fatalf("inspect validate_answer: %v", err)
	}
	if !strings.Contains(fnDef, "coordinator:chief") || !strings.Contains(fnDef, "system:green_autopilot") {
		t.Fatalf("validate_answer was downgraded from 034:\n%s", fnDef)
	}

	var checkDef string
	err = db.QueryRow(ctx, `
		SELECT pg_get_constraintdef(c.oid)
		FROM pg_constraint c
		JOIN pg_class t ON t.oid = c.conrelid
		JOIN pg_namespace n ON n.oid = t.relnamespace
		WHERE n.nspname = 'ctx_next'
			AND t.relname = 'coordinator_action_card'
			AND c.conname = 'coordinator_action_card_kind_check'
	`).Scan(&checkDef)
	if err != nil {
		t.Fatalf("inspect coordinator_action_card_kind_check: %v", err)
	}
	for _, kind := range []string{"gate_decision", "escalation_a3", "harness_improvement"} {
		if !strings.Contains(checkDef, kind) {
			t.Fatalf("coordinator_action_card_kind_check missing %q (downgraded from 034): %s", kind, checkDef)
		}
	}
}

func assertBackfilledExtraVersions(t *testing.T, ctx context.Context, db *pgxpool.Pool) {
	t.Helper()
	allExtra, err := pgops.DiscoverExtraMigrations(extraMigrationFS, extraMigrationsDir)
	if err != nil {
		t.Fatalf("DiscoverExtraMigrations: %v", err)
	}
	rows, err := db.Query(ctx, "SELECT version_id FROM ctx_next.desk_extra_migrations WHERE is_applied = true AND version_id > 0 ORDER BY version_id")
	if err != nil {
		t.Fatalf("query desk_extra_migrations: %v", err)
	}
	defer rows.Close()
	var got []int64
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		got = append(got, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := make([]int64, 0, len(allExtra))
	for _, em := range allExtra {
		want = append(want, em.Version)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("desk_extra_migrations versions = %v, want %v", got, want)
	}
}

func TestMigrationsBackfillPreM7LiveDBOpenPreserves034(t *testing.T) {
	t.Setenv("VRN_OV_HUB_REPO", "")
	ctx := t.Context()
	bin, dataDir, pgData := bootstrapLocalPGData(t, "ctx-mig-prem7-")
	if err := os.WriteFile(filepath.Join(dataDir, "desk.v1"), []byte("vernier"), 0600); err != nil {
		t.Fatal(err)
	}
	stopPG, err := pgops.EnsureLocalRunning(ctx, bin, dataDir, pgData)
	if err != nil {
		t.Fatalf("start pre-M7 PG: %v", err)
	}
	pool, err := desktest.OpenPool(ctx, dataDir, "postgres")
	if err != nil {
		stopPG()
		t.Fatalf("open pre-M7 pool: %v", err)
	}
	seedPreM7LiveDatabase(t, ctx, pool)
	// Insert a 034-only gate_decision card to prove 023 never re-runs and fails on live 034 rows.
	mustExec(t, ctx, pool, `
		WITH s AS (
			INSERT INTO ctx_next.coordinator_session (project_key, profile_id)
			VALUES ('proj-prem7', 'codex')
			RETURNING id
		), tn AS (
			INSERT INTO ctx_next.coordinator_turn (session_id, trigger_batch_id, trigger_kinds, trigger_rev, input_digest, packet_bytes)
			SELECT id, 'batch-prem7', '["decision"]'::jsonb, 1, 'sha256:prem7', 64 FROM s
			RETURNING id
		)
		INSERT INTO ctx_next.coordinator_action_card (
			turn_id, kind, priority, risk_level, confidentiality, dedupe_key,
			state_digest, task_key, part_key, title, rationale, proposed_action
		)
		SELECT id, 'gate_decision', 1, 'low', 'public', 'gate:VRN-727:R1',
			'sha256:prem7', 'VRN-727', 'R1', 'Pre-M7 034 card', '[]'::jsonb, '{}'::jsonb
		FROM tn
	`)
	pool.Close()
	stopPG()

	app, err := Open(ctx, dataDir, "", "main")
	if err != nil {
		t.Fatalf("Open on pre-M7 DB failed: %v", err)
	}
	defer app.Close()

	assertBackfilledExtraVersions(t, ctx, app.db)
	assertMigration034Intact(t, ctx, app.db)
	assertRowInt(t, ctx, app.db, "SELECT schema_version FROM ctx_next.desk_meta", SupportedSchemaVersion)
	assertRowInt(t, ctx, app.db, "SELECT count(*) FROM ctx_next.coordinator_action_card WHERE kind = 'gate_decision'", 1)
	assertRepeatMigrateNoop(t, ctx, app)
}

func TestMigrationsBackfillTraceAndFreshDBEndToEnd(t *testing.T) {
	t.Run("pre_m7_trace_skips_016_through_027", func(t *testing.T) {
		ctx := t.Context()
		pool, _ := initTempPGPool(t, "ctx-mig-backfill-")
		seedPreM7LiveDatabase(t, ctx, pool)
		app := &App{db: pool}

		results, trace, err := migrationsFor(app).migrateWithTrace(ctx)
		if err != nil {
			t.Fatalf("migrateWithTrace on pre-M7 DB failed: %v", err)
		}
		if len(results) != 0 {
			t.Fatalf("expected 0 base goose migrations, got %d", len(results))
		}
		for _, m := range legacyExtraMigrations {
			if slices.Contains(trace, m.file) {
				t.Fatalf("legacy migration %s must be backfilled, not re-executed: trace=%v", m.file, trace)
			}
		}
		assertBackfilledExtraVersions(t, ctx, pool)
		assertMigration034Intact(t, ctx, pool)
		assertRowInt(t, ctx, pool, "SELECT schema_version FROM ctx_next.desk_meta", SupportedSchemaVersion)
		assertRepeatMigrateNoop(t, ctx, app)
	})

	t.Run("fresh_empty_db_migrates_end_to_end", func(t *testing.T) {
		ctx := t.Context()
		pool, _ := initTempPGPool(t, "ctx-mig-fresh-m7-")
		app := &App{db: pool}

		results, trace, err := migrationsFor(app).migrateWithTrace(ctx)
		if err != nil {
			t.Fatalf("fresh migrateWithTrace failed: %v", err)
		}
		if len(results) != 4 {
			t.Fatalf("expected 4 base goose migrations, got %d", len(results))
		}
		assertNoDuplicateMigrations(t, trace)
		assertBackfilledExtraVersions(t, ctx, pool)
		assertMigration034Intact(t, ctx, pool)
		assertRowInt(t, ctx, pool, "SELECT schema_version FROM ctx_next.desk_meta", SupportedSchemaVersion)
		assertRepeatMigrateNoop(t, ctx, app)
	})
}
