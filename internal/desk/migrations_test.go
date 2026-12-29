package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"go.yaml.in/yaml/v3"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/pgops"
	"vernier/internal/desk/reviewpolicy"
	deskschema "vernier/internal/desk/sql/schema"
)

// Test-only SQL helpers for refresh_test.go (kept out of production work.go).
func mustExec(t *testing.T, ctx context.Context, db *pgxpool.Pool, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(ctx, query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func assertRowInt(t *testing.T, ctx context.Context, db *pgxpool.Pool, query string, want int) int {
	t.Helper()
	var got int
	if err := db.QueryRow(ctx, query).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want >= 0 && got != want {
		t.Fatalf("query %q: got %d, want %d", query, got, want)
	}
	if want < 0 && got == 0 {
		t.Fatalf("query %q: expected non-zero count", query)
	}
	return got
}

func newTempDeskDir(t *testing.T, prefix string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", prefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "init")
	return repo
}

func appliedGooseVersions(t *testing.T, ctx context.Context, app *App) []int64 {
	t.Helper()
	rows, err := app.db.Query(ctx, "SELECT version_id FROM ctx_next.goose_db_version WHERE is_applied = true AND version_id > 0 ORDER BY version_id")
	if err != nil {
		t.Fatalf("query goose_db_version: %v", err)
	}
	defer rows.Close()
	var versions []int64
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		versions = append(versions, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return versions
}

func assertTablesExist(t *testing.T, ctx context.Context, db *pgxpool.Pool, tables ...string) {
	t.Helper()
	for _, tbl := range tables {
		var exists bool
		if err := db.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", tbl).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if !exists {
			t.Fatalf("expected table %s to exist after migrations", tbl)
		}
	}
}

func assertRepeatMigrateNoop(t *testing.T, ctx context.Context, app *App) {
	t.Helper()
	results, trace, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil {
		t.Fatalf("repeat migrateWithTrace failed: %v", err)
	}
	if len(results) != 0 {
		t.Fatalf("expected 0 goose migrations on repeat run, got %d", len(results))
	}
	seen := make(map[string]int, len(trace))
	allowed := map[string]bool{"000_create_schema.sql": true, "011_trgm_extension.sql": true, "012_search_trgm_index.sql": true}
	for _, name := range trace {
		if seen[name]++; seen[name] > 1 {
			t.Fatalf("migration %s executed %d times in a single migrate run: %v", name, seen[name], trace)
		}
		if !allowed[name] {
			t.Fatalf("unexpected schema migration %s re-applied on already-migrated DB: %v", name, trace)
		}
	}
}

func TestMigrationsFreshOpenAndIdempotentRestart(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_HUB_REPO", "")
	ctx := t.Context()
	dataDir := newTempDeskDir(t, "ctx-mig-new-")
	app, err := Open(ctx, dataDir, "", "main")
	if err != nil {
		t.Fatalf("Open fresh DB failed: %v", err)
	}
	if v := appliedGooseVersions(t, ctx, app); !slices.Equal(v, []int64{1, 2, 3, 4}) {
		t.Fatalf("expected goose versions [1 2 3 4], got %v", v)
	}
	var publicGoose bool
	if err := app.db.QueryRow(ctx, "SELECT to_regclass('public.goose_db_version') IS NOT NULL").Scan(&publicGoose); err != nil {
		t.Fatal(err)
	}
	if publicGoose {
		t.Fatal("goose_db_version must be stored in ctx_next schema, not public")
	}
	assertRowInt(t, ctx, app.db, "SELECT schema_version FROM ctx_next.desk_meta", SupportedSchemaVersion)
	assertTablesExist(t, ctx, app.db,
		"ctx_next.desk_meta", "ctx_next.reply", "ctx_next.question", "ctx_next.work_run", "ctx_next.run_handoff",
		"ctx_next.desk_commands", "ctx_next.desk_blobs", "ctx_next.context_zones", "ctx_next.run_telemetry", "ctx_next.message_provenance",
		"ctx_next.claim", "ctx_next.claim_evidence", "ctx_next.desk_result_risk", "ctx_next.search_chunks", "ctx_next.search_chunk_embeddings",
		"ctx_next.harness_merge_log", "ctx_next.git_main_cursor", "ctx_next.git_oob_commit", "ctx_next.review_diff_comment", "ctx_next.coordinator_settings",
		"ctx_next.coordinator_dispatch", "ctx_next.coordinator_session", "ctx_next.coordinator_turn", "ctx_next.coordinator_action_card", "ctx_next.coordinator_intake_job", "ctx_next.autonomy_audit_log", "ctx_next.run_write_blob_snapshot", "ctx_next.run_live_snapshot",
	)
	initialTasks := assertRowInt(t, ctx, app.db, "SELECT count(*) FROM ctx_next.task", -1)
	assertRepeatMigrateNoop(t, ctx, app)
	app.Close()
	app2, err := Open(ctx, dataDir, "", "main")
	if err != nil {
		t.Fatalf("re-Open failed: %v", err)
	}
	defer app2.Close()
	if v := appliedGooseVersions(t, ctx, app2); !slices.Equal(v, []int64{1, 2, 3, 4}) {
		t.Fatalf("expected goose versions [1 2 3 4] after restart, got %v", v)
	}
	assertRowInt(t, ctx, app2.db, "SELECT count(*) FROM ctx_next.task", initialTasks)
}

func TestMigrationsOpenProjectAndWrongModeRejected(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_HUB_REPO", "")
	ctx := t.Context()
	dataDir, repo := newTempDeskDir(t, "ctx-mig-proj-"), initTestGitRepo(t)
	app, err := OpenProject(ctx, dataDir, repo, "main")
	if err != nil {
		t.Fatalf("OpenProject failed: %v", err)
	}
	if v := appliedGooseVersions(t, ctx, app); !slices.Equal(v, []int64{1, 2, 3, 4}) {
		t.Fatalf("expected goose versions [1 2 3 4], got %v", v)
	}
	var boundRepo string
	if err := app.db.QueryRow(ctx, "SELECT repo FROM ctx_next.desk_project").Scan(&boundRepo); err != nil {
		t.Fatalf("expected desk_project row: %v", err)
	}
	if boundRepo == "" {
		t.Fatal("expected non-empty desk_project.repo")
	}
	app.Close()
	if bad, err := Open(ctx, dataDir, "", "main"); err == nil {
		bad.Close()
		t.Fatal("expected demo Open on project directory to fail")
	}
	app2, err := OpenProject(ctx, dataDir, repo, "main")
	if err != nil {
		t.Fatalf("re-OpenProject failed: %v", err)
	}
	defer app2.Close()
	if res, err := migrationsFor(app2).migrate(ctx); err != nil || len(res) != 0 {
		t.Fatalf("expected 0 migrations on reopened project, got len=%d err=%v", len(res), err)
	}
}

func TestMigrationsUpgradeLegacyDBWithoutGooseTable(t *testing.T) {
	t.Setenv("VRN_OV_HUB_REPO", "")
	ctx := t.Context()
	bin, dataDir, pgData := bootstrapLocalPGData(t, "ctx-mig-leg-")
	if err := os.WriteFile(filepath.Join(dataDir, "desk.v1"), []byte("vernier"), 0600); err != nil {
		t.Fatal(err)
	}
	stopPG, err := pgops.EnsureLocalRunning(ctx, bin, dataDir, pgData)
	if err != nil {
		t.Fatalf("start legacy PG: %v", err)
	}
	conn, err := pgops.ConnectLocal(ctx, dataDir)
	if err != nil {
		stopPG()
		t.Fatalf("connect legacy PG: %v", err)
	}
	legacyTaskID := "11111111-1111-1111-1111-111111111111"
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if _, e := tx.Exec(ctx, deskschema.SchemaSQL+"\n"+deskschema.TablesSQL); e != nil {
			return e
		}
		if _, e := tx.Exec(ctx, "INSERT INTO ctx_next.task(id, kind, title, owner_id) VALUES ($1, 'work', 'Legacy preserved task CTX-101', 'tester')", legacyTaskID); e != nil {
			return e
		}
		_, e := tx.Exec(ctx, "INSERT INTO ctx_next.item(task_id) VALUES ($1)", legacyTaskID)
		return e
	})
	_ = conn.Close(ctx)
	stopPG()
	if err != nil {
		t.Fatalf("seed legacy DB: %v", err)
	}
	app, err := Open(ctx, dataDir, "", "main")
	if err != nil {
		t.Fatalf("Open on legacy DB failed: %v", err)
	}
	closed := false
	defer func() {
		if !closed {
			app.Close()
		}
	}()
	if v := appliedGooseVersions(t, ctx, app); !slices.Equal(v, []int64{1, 2, 3, 4}) {
		t.Fatalf("expected goose versions [1 2 3 4] after legacy upgrade, got %v", v)
	}
	var title string
	if err := app.db.QueryRow(ctx, "SELECT title FROM ctx_next.task WHERE id = $1", legacyTaskID).Scan(&title); err != nil || title != "Legacy preserved task VRN-101" {
		t.Fatalf("legacy task title after VRN migration: (%q, %v)", title, err)
	}
	assertRowInt(t, ctx, app.db, "SELECT count(*) FROM ctx_next.task", 1)
	assertTablesExist(t, ctx, app.db, "ctx_next.reply", "ctx_next.work_run")
	assertRowInt(t, ctx, app.db, "SELECT schema_version FROM ctx_next.desk_meta", SupportedSchemaVersion)
	if results, err := migrationsFor(app).migrate(ctx); err != nil || len(results) != 0 {
		t.Fatalf("repeat migrate failed: len=%d err=%v", len(results), err)
	}
	assertMigrationsRejectUnknownSchemaVersion(t, app, &closed, dataDir)
}

func assertMigrationsRejectUnknownSchemaVersion(t *testing.T, app *App, closed *bool, dataDir string) {
	t.Helper()
	mustExec(t, t.Context(), app.db, "UPDATE ctx_next.desk_meta SET schema_version = 99")
	app.Close()
	*closed = true
	if bad, err := Open(t.Context(), dataDir, "", "main"); err == nil {
		bad.Close()
		t.Fatal("expected unknown schema_version to fail Open")
	} else if !strings.Contains(err.Error(), "версия хранилища") {
		t.Fatalf("unexpected error for unknown schema_version: %v", err)
	}
}

func assertNoDuplicateMigrations(t *testing.T, executed []string) {
	t.Helper()
	seen := make(map[string]int, len(executed))
	for _, name := range executed {
		if seen[name]++; seen[name] > 1 {
			t.Fatalf("migration %s executed %d times in a single migrate run: %v", name, seen[name], executed)
		}
	}
}

func assertNoSchemaDDLReapplied(t *testing.T, executed []string) {
	t.Helper()
	allowed := map[string]bool{"000_create_schema.sql": true, "011_trgm_extension.sql": true, "012_search_trgm_index.sql": true}
	for _, name := range executed {
		if !allowed[name] {
			t.Fatalf("unexpected schema migration %s re-applied on already-migrated DB: %v", name, executed)
		}
	}
}

func bootstrapLocalPGData(t *testing.T, prefix string) (bin, dataDir, pgData string) {
	t.Helper()
	requireDeskPostgres(t)
	dataDir = newTempDeskDir(t, prefix)
	pgData = filepath.Join(dataDir, "postgres")
	var err error
	if bin, err = pgops.BinDir(t.Context(), pgData); err != nil {
		t.Fatalf("pgBinDir: %v", err)
	}
	if err := pgops.InitLocal(t.Context(), bin, pgData, false); err != nil {
		t.Fatalf("initdb: %v", err)
	}
	conf, err := os.OpenFile(filepath.Join(pgData, "postgresql.conf"), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprintf(conf, "\nlisten_addresses = ''\nunix_socket_directories = '%s'\nunix_socket_permissions = 0700\nmax_connections = 14\nshared_buffers = '16MB'\n", dataDir)
	conf.Close()
	if err != nil {
		t.Fatal(err)
	}
	return bin, dataDir, pgData
}

func initTempPGPool(t *testing.T, prefix string) (*pgxpool.Pool, string) {
	t.Helper()
	requireDeskPostgres(t)
	if sharedPG != nil {
		_, pool := createSharedTestDB(t, "")
		return pool, sharedPG.Socket()
	}
	bin, dataDir, pgData := bootstrapLocalPGData(t, prefix)
	stopPG, err := pgops.EnsureLocalRunning(t.Context(), bin, dataDir, pgData)
	if err != nil {
		t.Fatalf("start PG: %v", err)
	}
	t.Cleanup(stopPG)
	cfg, err := pgxpool.ParseConfig("user=ctx_local dbname=postgres sslmode=disable port=5432")
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Host, cfg.ConnConfig.Fallbacks = dataDir, nil
	cfg.ConnConfig.RuntimeParams = map[string]string{"search_path": "ctx_next,pg_catalog", "statement_timeout": "6000", "jit": "off"}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, dataDir
}

func TestMigrationsNoDuplicatesOnFreshStart(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-mig-fresh-")
	app := &App{db: pool}
	results, trace, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil {
		t.Fatalf("fresh migrateWithTrace failed: %v", err)
	}
	if len(results) != 4 {
		t.Fatalf("expected 4 goose migrations on fresh DB, got %d", len(results))
	}
	assertNoDuplicateMigrations(t, trace)
	for _, want := range []string{
		"000_create_schema.sql", "001_reply.sql", "002_commands_and_tree_sha.sql", "003_desk_blobs.sql", "004_zones_and_telemetry.sql",
		"005_task_close_columns.sql", "006_provenance_and_claims.sql", "007_result_risk.sql", "008_hybrid_search.sql", "009_work_run_modes_and_waves.sql",
		"010_track3_git_tables.sql", "015_rebrand_vrn_task_keys.sql", "016_item_task_rev.sql", "017_review_diff_comments.sql", "018_coordinator_tables.sql",
		"019_coordinator_chief_and_intake.sql", "020_coordinator_dispatch_resume.sql", "024_crash_only_durability.sql", "025_coordinator_journal.sql", "026_unlimited_wave_budget.sql", "027_autonomy_dial.sql",
	} {
		if !slices.Contains(trace, want) {
			t.Fatalf("expected migration %s to run on fresh DB, trace=%v", want, trace)
		}
	}
	assertRepeatMigrateNoop(t, ctx, app)
}

func TestMigrationsNoDuplicatesOnUpgradeFromV3(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-mig-v3-")
	app := &App{db: pool}
	if err := migrationsFor(app).execMigration(ctx, "000_create_schema.sql"); err != nil {
		t.Fatal(err)
	}
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	provider, err := newMigrationProvider(sqlDB, newMigrationSession())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 3); err != nil {
		t.Fatalf("UpTo(3) failed: %v", err)
	}
	taskID := "22222222-2222-2222-2222-222222222222"
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.task(id, kind, title, owner_id) VALUES ($1, 'work', 'Upgrade task CTX-202', 'tester')", taskID)
	results, trace, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil {
		t.Fatalf("upgrade migrateWithTrace failed: %v", err)
	}
	if len(results) != 1 || results[0].Source.Version != 4 {
		t.Fatalf("expected only goose version 4 on v3 upgrade, got %d", len(results))
	}
	assertNoDuplicateMigrations(t, trace)
	var title string
	if err := pool.QueryRow(ctx, "SELECT title FROM ctx_next.task WHERE id = $1", taskID).Scan(&title); err != nil {
		t.Fatal(err)
	}
	if title != "Upgrade task VRN-202" {
		t.Fatalf("expected rebranded title, got %q", title)
	}
	assertTablesExist(t, ctx, pool, "ctx_next.desk_result_risk", "ctx_next.search_chunks", "ctx_next.harness_merge_log", "ctx_next.git_oob_commit")
	assertRepeatMigrateNoop(t, ctx, app)
}

func TestMigrationsItemTaskRevUpgradeOnV4DB(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-mig-taskrev-")
	app := &App{db: pool}
	if _, _, err := migrationsFor(app).migrateWithTrace(ctx); err != nil {
		t.Fatalf("initial migrate: %v", err)
	}
	taskID := "33333333-3333-3333-3333-333333333333"
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.task(id, kind, title, owner_id) VALUES ($1, 'work', 'Existing V4 task', 'tester')", taskID)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.item(task_id) VALUES ($1)", taskID)
	mustExec(t, ctx, pool, "UPDATE ctx_next.desk_meta SET rev = 42")
	mustExec(t, ctx, pool, "ALTER TABLE ctx_next.item DROP COLUMN task_rev, DROP COLUMN updated_rev")
	_, trace, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil {
		t.Fatalf("upgrade migrate: %v", err)
	}
	if !slices.Contains(trace, "016_item_task_rev.sql") {
		t.Fatalf("expected 016_item_task_rev.sql in trace, got %v", trace)
	}
	var taskRev, updatedRev int64
	if err := pool.QueryRow(ctx, "SELECT task_rev, updated_rev FROM ctx_next.item WHERE task_id = $1", taskID).Scan(&taskRev, &updatedRev); err != nil {
		t.Fatalf("read task_rev/updated_rev: %v", err)
	}
	if taskRev != 1 || updatedRev != 42 {
		t.Fatalf("got task_rev=%d updated_rev=%d, want 1/42", taskRev, updatedRev)
	}
	assertRepeatMigrateNoop(t, ctx, app)
}

func TestMigrationsCoordinatorChiefUpgradeOnV4DB(t *testing.T) {
	ctx := t.Context()
	app := migrateHistoricalDesk(t, 18)
	pool := app.db
	if versions := appliedGooseVersions(t, ctx, app); !slices.Equal(versions, []int64{1, 2, 3, 4}) {
		t.Fatalf("initial Goose versions = %v, want [1 2 3 4]", versions)
	}
	assertRowInt(t, ctx, pool, "SELECT (to_regclass('ctx_next.coordinator_session') IS NULL)::int", 1)
	if _, trace, err := migrationsFor(app).migrateWithTrace(ctx); err != nil || !slices.Contains(trace, "019_coordinator_chief_and_intake.sql") {
		t.Fatalf("upgrade migrate 019 err=%v trace=%v", err, trace)
	}
	assertRepeatMigrateNoop(t, ctx, app)
	q := dbgen.New(pool)
	settings, err := q.CoordinatorChiefGetSettings(ctx)
	if err != nil || settings.ChiefEnabled || settings.CoalesceWindowMs != 3000 || settings.MaxTurnsPerSession != 20 || settings.InterventionBudgetPct != 15 {
		t.Fatalf("unexpected chief settings defaults: (%+v, %v)", settings, err)
	}
	sess, err := q.CoordinatorChiefCreateSession(ctx, dbgen.CoordinatorChiefCreateSessionParams{ProjectKey: "proj-1", ProfileID: "codex"})
	if err != nil {
		t.Fatalf("CoordinatorChiefCreateSession: %v", err)
	}
	if _, dupErr := q.CoordinatorChiefCreateSession(ctx, dbgen.CoordinatorChiefCreateSessionParams{ProjectKey: "proj-1", ProfileID: "codex"}); dupErr == nil {
		t.Fatal("expected unique active session violation for same project_key")
	}
	turn, err := q.CoordinatorChiefInsertTurn(ctx, dbgen.CoordinatorChiefInsertTurnParams{SessionID: sess.ID, TriggerBatchID: "batch-1", TriggerKinds: json.RawMessage(`["decision"]`), TriggerRev: 7, InputDigest: "sha256:abc", PacketBytes: 512})
	if err != nil {
		t.Fatalf("CoordinatorChiefInsertTurn: %v", err)
	}
	card := dbgen.CoordinatorCardInsertParams{TurnID: turn.ID, Kind: "dispatch_batch", Priority: 2, RiskLevel: "low", Confidentiality: "public", DedupeKey: "dispatch:VRN-372:R1", StateDigest: "sha256:abc", TaskKey: "VRN-372", PartKey: "R1", Title: "Dispatch R1", Rationale: json.RawMessage(`[]`), ProposedAction: json.RawMessage(`{}`)}
	if _, err := q.CoordinatorCardInsert(ctx, card); err != nil {
		t.Fatalf("CoordinatorCardInsert: %v", err)
	}
	if _, dupErr := q.CoordinatorCardInsert(ctx, card); dupErr == nil {
		t.Fatal("expected pending dedupe_key uniqueness violation")
	}
	if err := q.CoordinatorCardSupersedePendingByDedupeKey(ctx, card.DedupeKey); err != nil {
		t.Fatalf("CoordinatorCardSupersedePendingByDedupeKey: %v", err)
	}
	if _, err := q.CoordinatorCardInsert(ctx, card); err != nil {
		t.Fatalf("CoordinatorCardInsert after supersede: %v", err)
	}
	job, err := q.CoordinatorIntakeInsertJob(ctx, dbgen.CoordinatorIntakeInsertJobParams{SourceKind: "eml", SourceRef: "msg-457", SourceBlobSha256: "sha256:blob", InputDigest: "sha256:in", Confidentiality: "private"})
	if err != nil || job.Integrity != "untrusted" || job.Confidentiality != "private" {
		t.Fatalf("CoordinatorIntakeInsertJob got (%+v, %v), want integrity=untrusted confidentiality=private", job, err)
	}
	app = migrateHistoricalDesk(t, 23)
	pool = app.db
	_, traceUp, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil || !slices.Contains(traceUp, "024_crash_only_durability.sql") || !slices.Contains(traceUp, "026_unlimited_wave_budget.sql") || !slices.Contains(traceUp, "027_autonomy_dial.sql") {
		t.Fatalf("upgrade migrate 024/026/027 err=%v trace=%v", err, traceUp)
	}
	assertRepeatMigrateNoop(t, ctx, app)
	for _, okVal := range []int{0, 500} {
		mustExec(t, ctx, pool, "UPDATE ctx_next.coordinator_settings SET wave_budget = $1 WHERE id = 1", okVal)
	}
	for _, badVal := range []int{-1, 501} {
		if _, err := pool.Exec(ctx, "UPDATE ctx_next.coordinator_settings SET wave_budget = $1 WHERE id = 1", badVal); err == nil {
			t.Fatalf("wave_budget=%d must violate 026 CHECK", badVal)
		}
	}
	if _, err := pool.Exec(ctx, "UPDATE ctx_next.coordinator_settings SET last_synthesized_intake_id = -1 WHERE id = 1"); err == nil {
		t.Fatal("negative last_synthesized_intake_id must violate 024 CHECK")
	}
}

func TestMigrationsExtraAutoDiscoveryAndIdempotency(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-mig-extra-")
	app := &App{db: pool}
	if ran, err := pgops.ApplyExtraMigrationsFromFS(ctx, pool, fstest.MapFS{"sql/migrations/extra/.gitkeep": {}}, extraMigrationsDir); err != nil || len(ran) != 0 {
		t.Fatalf("empty extra dir: ran=%v err=%v", ran, err)
	}
	extraFS := fstest.MapFS{
		"sql/migrations/extra/.gitkeep":             {Data: []byte("")},
		"sql/migrations/extra/probe_ignored.sql":    {Data: []byte("INVALID SQL MUST BE IGNORED")},
		"sql/migrations/extra/028_second_extra.sql": {Data: []byte("ALTER TABLE extra_autodiscover_demo ADD COLUMN label text NOT NULL DEFAULT 'v2';")},
		"sql/migrations/extra/027_test_extra.sql":   {Data: []byte("CREATE TABLE extra_autodiscover_demo (id text PRIMARY KEY);")},
	}
	_, trace, err := migrationsFor(app).migrateWithExtraFS(ctx, extraFS, extraMigrationsDir)
	if err != nil {
		t.Fatalf("migrateWithExtraFS failed: %v", err)
	}
	assertNoDuplicateMigrations(t, trace)
	i27, i28 := slices.Index(trace, "027_test_extra.sql"), slices.Index(trace, "028_second_extra.sql")
	if i27 < 0 || i28 < 0 || i27 >= i28 || slices.Contains(trace, ".gitkeep") || slices.Contains(trace, "probe_ignored.sql") {
		t.Fatalf("unexpected extra migration trace order/entries: %v", trace)
	}
	if v := appliedGooseVersions(t, ctx, app); !slices.Equal(v, []int64{1, 2, 3, 4}) {
		t.Fatalf("expected goose versions [1 2 3 4], got %v", v)
	}
	assertTablesExist(t, ctx, pool, "ctx_next.desk_extra_migrations", "ctx_next.extra_autodiscover_demo")
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.extra_autodiscover_demo(id) VALUES ('row-1')")
	res2, trace2, err := migrationsFor(app).migrateWithExtraFS(ctx, extraFS, extraMigrationsDir)
	if err != nil || len(res2) != 0 {
		t.Fatalf("repeat migrateWithExtraFS: len=%d err=%v", len(res2), err)
	}
	assertNoDuplicateMigrations(t, trace2)
	assertNoSchemaDDLReapplied(t, trace2)
	extraFS["sql/migrations/extra/026_backfill_extra.sql"] = &fstest.MapFile{Data: []byte("ALTER TABLE extra_autodiscover_demo ADD COLUMN origin text NOT NULL DEFAULT 'extra';")}
	extraFS["sql/migrations/extra/029_third_extra.sql"] = &fstest.MapFile{Data: []byte("CREATE INDEX extra_autodiscover_demo_label_idx ON extra_autodiscover_demo(label);")}
	_, trace3, err := migrationsFor(app).migrateWithExtraFS(ctx, extraFS, extraMigrationsDir)
	if err != nil {
		t.Fatalf("incremental migrateWithExtraFS failed: %v", err)
	}
	i26, i29 := slices.Index(trace3, "026_backfill_extra.sql"), slices.Index(trace3, "029_third_extra.sql")
	if i26 < 0 || i29 < 0 || i26 >= i29 || slices.Contains(trace3, "027_test_extra.sql") || slices.Contains(trace3, "028_second_extra.sql") {
		t.Fatalf("expected only 026 then 029 in incremental trace, got %v", trace3)
	}
	var label, origin string
	if err := pool.QueryRow(ctx, "SELECT label, origin FROM ctx_next.extra_autodiscover_demo WHERE id = 'row-1'").Scan(&label, &origin); err != nil || label != "v2" || origin != "extra" {
		t.Fatalf("extra row after incremental migrations: label=%q origin=%q err=%v", label, origin, err)
	}
}

func TestMigrationsExtraValidationAndSQLCConfig(t *testing.T) {
	if _, err := pgops.DiscoverExtraMigrations(fstest.MapFS{"d/no_prefix.sql": {Data: []byte("SELECT 1;")}}, "d"); err == nil {
		t.Fatal("expected error for extra migration without numeric prefix")
	}
	if _, err := pgops.DiscoverExtraMigrations(fstest.MapFS{"d/027_a.sql": {Data: []byte("SELECT 1;")}, "d/027_b.sql": {Data: []byte("SELECT 1;")}}, "d"); err == nil {
		t.Fatal("expected error for duplicate extra migration numeric version")
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "sqlc.yaml"))
	if err != nil {
		t.Fatalf("read sqlc.yaml: %v", err)
	}
	var cfg struct{ SQL []struct{ Schema []string } }
	if err := yaml.Unmarshal(raw, &cfg); err != nil || len(cfg.SQL) == 0 {
		t.Fatalf("parse sqlc.yaml: entries=%d err=%v", len(cfg.SQL), err)
	}
	for i, target := range cfg.SQL {
		if !slices.Contains(target.Schema, "internal/desk/sql/migrations/extra") {
			t.Fatalf("sqlc.yaml sql[%d].schema missing internal/desk/sql/migrations/extra: %v", i, target.Schema)
		}
	}
	pol := reviewpolicy.LoadRepoPolicy(filepath.Join("..", ".."))
	if pol.Invalid {
		t.Fatalf("LoadRepoPolicy failed: %s", pol.ParseError)
	}
	warnings := reviewpolicy.EvaluatePolicyCoupling(pol.PlanCoupling, "R1", []string{"internal/desk/sql/migrations/extra/027_test_extra.sql"})
	if len(warnings) != 1 || slices.Contains(warnings[0].Candidates, "internal/desk/migrations.go") || slices.Contains(warnings[0].Candidates, "sqlc.yaml") {
		t.Fatalf("unexpected coupling warnings for extra migration: %+v", warnings)
	}
}

func TestMigrations058HotPathIndexes(t *testing.T) {
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-mig-058-")
	app := &App{db: pool}
	_, trace, err := migrationsFor(app).migrateWithTrace(ctx)
	if err != nil || !slices.Contains(trace, "058_hot_path_indexes.sql") {
		t.Fatalf("migrate 058 err=%v trace=%v", err, trace)
	}
	assertTablesExist(t, ctx, pool, "ctx_next.idx_message_thread_key", "ctx_next.idx_task_open_id", "ctx_next.idx_item_repo_branch", "ctx_next.idx_item_updated_rev_number", "ctx_next.idx_review_request_task_id_desc", "ctx_next.idx_review_request_plan_rev_desc", "ctx_next.idx_run_check_outcome_part_check_id_desc", "ctx_next.idx_git_proof_repo_branch", "ctx_next.idx_git_oob_commit_detected_at_desc")
	assertRepeatMigrateNoop(t, ctx, app)
}
