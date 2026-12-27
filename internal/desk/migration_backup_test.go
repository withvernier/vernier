package desk

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"

	"vernier/internal/desk/desktest"
	"vernier/internal/desk/pgops"
)

func cloneFastLocalPGData(t *testing.T, prefix, sourcePGData string) (bin, dataDir, pgData string) {
	t.Helper()
	requireDeskPostgres(t)
	if sourcePGData == "" && (sharedPG == nil || sharedPG.BlankPGData() == "") {
		return bootstrapLocalPGData(t, prefix)
	}
	dataDir = newTempDeskDir(t, prefix)
	pgData = filepath.Join(dataDir, "postgres")
	if sourcePGData != "" {
		if err := desktest.ClonePGDataDir(sourcePGData, pgData); err != nil {
			t.Fatalf("clone pgdata template %s: %v", sourcePGData, err)
		}
	} else if err := sharedPG.CloneBlankPGData(pgData); err != nil {
		t.Fatalf("clone shared blank pgdata: %v", err)
	}
	conf, err := os.OpenFile(filepath.Join(pgData, "postgresql.conf"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	escaped := strings.ReplaceAll(dataDir, "'", "''")
	_, err = fmt.Fprintf(conf, "\nlisten_addresses = ''\nunix_socket_directories = '%s'\nunix_socket_permissions = 0700\nmax_connections = 14\nshared_buffers = '16MB'\nfsync = off\nsynchronous_commit = off\nfull_page_writes = off\nautovacuum = off\nwal_level = minimal\nmax_wal_senders = 0\njit = off\n", escaped)
	closeErr := conf.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("write test postgresql.conf: %v (close: %v)", err, closeErr)
	}
	if sharedPG != nil && sharedPG.ShimBin() != "" {
		return sharedPG.ShimBin(), dataDir, pgData
	}
	bin, err = pgops.BinDir(t.Context(), pgData)
	if err != nil {
		t.Fatalf("pgBinDir: %v", err)
	}
	return bin, dataDir, pgData
}

func buildBaseMigratedPGDataTemplate(t *testing.T, version int64) string {
	t.Helper()
	ctx := t.Context()
	bin, root, data := cloneFastLocalPGData(t, "vrn-up-tpl-", "")
	stop, err := pgops.EnsureLocalRunning(ctx, bin, root, data)
	if err != nil {
		t.Fatal(err)
	}
	db, err := desktest.OpenPool(ctx, root, "postgres")
	if err != nil {
		stop()
		t.Fatal(err)
	}
	app := &App{db: db, pg: pgops.Server{PGResolution: PGResolution{BinDir: bin}, Root: root}}
	if err := migrationsFor(app).execMigration(ctx, "000_create_schema.sql"); err != nil {
		db.Close()
		stop()
		t.Fatal(err)
	}
	sqlDB := stdlib.OpenDBFromPool(db)
	base, err := newMigrationProvider(sqlDB, newMigrationSession())
	if err != nil {
		_ = sqlDB.Close()
		db.Close()
		stop()
		t.Fatal(err)
	}
	if _, err := base.UpTo(ctx, max(1, version)); err != nil {
		_ = sqlDB.Close()
		db.Close()
		stop()
		t.Fatal(err)
	}
	migrationsFor(app).ensureTrgm(ctx, newMigrationSession())
	_ = sqlDB.Close()
	db.Close()
	stop()
	if _, err := os.Stat(filepath.Join(data, "postmaster.pid")); !os.IsNotExist(err) {
		t.Fatalf("base template postmaster.pid survived shutdown: %v", err)
	}
	return data
}

// pg_dump targets the postgres database, so never use the shared test server.
func migrationFixture(t *testing.T, version int64, extra []pgops.ExtraMigration, baseTemplatePGData ...string) (*App, string) {
	t.Helper()
	ctx := t.Context()
	tpl := ""
	if len(baseTemplatePGData) > 0 {
		tpl = baseTemplatePGData[0]
	}
	bin, root, data := cloneFastLocalPGData(t, "vrn-up-", tpl)
	if err := os.WriteFile(filepath.Join(root, "desk.v1"), []byte("vernier"), 0600); err != nil {
		t.Fatal(err)
	}
	stop, err := pgops.EnsureLocalRunning(ctx, bin, root, data)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	db, err := desktest.OpenPool(ctx, root, "postgres")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	app := &App{db: db, pg: pgops.Server{PGResolution: PGResolution{BinDir: bin}, Root: root}}
	sqlDB := stdlib.OpenDBFromPool(db)
	defer sqlDB.Close()
	if tpl == "" {
		if err := migrationsFor(app).execMigration(ctx, "000_create_schema.sql"); err != nil {
			t.Fatal(err)
		}
		base, err := newMigrationProvider(sqlDB, newMigrationSession())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := base.UpTo(ctx, max(1, version)); err != nil {
			t.Fatal(err)
		}
		if version == 0 {
			mustExec(t, ctx, db, "DROP TABLE ctx_next.goose_db_version")
		}
	}
	if len(extra) > 0 {
		if tpl == "" {
			migrationsFor(app).ensureTrgm(ctx, newMigrationSession())
		}
		var executed []string
		provider, err := pgops.NewExtraMigrationProvider(sqlDB, extra, &executed)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := provider.Up(ctx); err != nil {
			t.Fatal(err)
		}
	}
	const id = "77777777-1111-2222-3333-444444444444"
	mustExec(t, ctx, db, "INSERT INTO task(id,kind,title,owner_id) VALUES ($1,'work','Сохранить данные','tester')", id)
	mustExec(t, ctx, db, "INSERT INTO item(task_id,repo,branch) VALUES ($1,'example','main')", id)
	return app, root
}

func assertUpgradeData(t *testing.T, a *App) {
	t.Helper()
	assertRowInt(t, t.Context(), a.db, `SELECT count(*) FROM task JOIN item ON task.id=item.task_id
		WHERE task.id='77777777-1111-2222-3333-444444444444' AND title='Сохранить данные'
		AND owner_id='tester' AND repo='example' AND branch='main'`, 1)
}

func migrationSnapshots(t *testing.T, root string, want int) string {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(root, "backups", "pre-migration", "*"))
	if err != nil || len(dirs) != want {
		t.Fatalf("want %d snapshots, got %v (%v)", want, dirs, err)
	}
	if want == 0 {
		return ""
	}
	if _, err := BackupVerify(t.Context(), dirs[0]); err != nil {
		t.Fatal(err)
	}
	return dirs[0]
}

func TestMigrationBackupUpgradeMatrix(t *testing.T) {
	requireDeskPostgres(t)
	all, err := pgops.DiscoverExtraMigrations(extraMigrationFS, extraMigrationsDir)
	if err != nil {
		t.Fatal(err)
	}
	bases := deskMigrations(newMigrationSession())
	last := bases[len(bases)-1].Version
	baseLastPGData := buildBaseMigratedPGDataTemplate(t, last)
	sem := make(chan struct{}, max(2, min(runtime.GOMAXPROCS(0), 6)))

	check := func(t *testing.T, version int64, extra []pgops.ExtraMigration, templatePGData string) {
		t.Parallel()
		sem <- struct{}{}
		defer func() { <-sem }()

		ctx := t.Context()
		old, root := migrationFixture(t, version, extra, templatePGData)
		hasIndex := len(extra) > 0 && extra[len(extra)-1].Version >= 30
		if hasIndex {
			mustExec(t, ctx, old.db, `INSERT INTO rag_sources(source_key,title,root_path,authority,trust)
				VALUES ('manual','Руководство','docs',1,'trusted');
				INSERT INTO rag_documents(source_key,rel_path,uri,title,content_sha256,raw_markdown)
				VALUES ('manual','a.md','docs:a','Документ','abc','# Версия 1');
				INSERT INTO rag_chunks(doc_id,source_key,chunk_idx,content,embed_text)
				SELECT id,source_key,0,raw_markdown,raw_markdown FROM rag_documents`)
		}
		checkData := func(a *App) {
			t.Helper()
			assertUpgradeData(t, a)
			if hasIndex {
				assertRowInt(t, ctx, a.db, `SELECT count(*) FROM rag_documents d JOIN rag_chunks c ON d.id=c.doc_id
					WHERE d.source_key='manual' AND d.raw_markdown='# Версия 1' AND c.content=d.raw_markdown`, 1)
			}
		}
		upgraded := &App{pg: old.pg}
		defer func() {
			if upgraded.db != nil {
				upgraded.db.Close()
			}
		}()
		if err := connectAndInitializeDB(upgraded, ctx, root, false); err != nil {
			t.Fatal(err)
		}
		checkData(upgraded)
		assertRowInt(t, ctx, upgraded.db, "SELECT max(version_id) FROM goose_db_version", int(last))
		assertRowInt(t, ctx, upgraded.db, "SELECT count(*) FROM desk_extra_migrations WHERE version_id > 0", len(all))
		if err := migrationsFor(upgraded).migrateOnOpen(ctx, root, true); err != nil {
			t.Fatal(err)
		}
		dir := migrationSnapshots(t, root, 1)
		// Restore in the disposable fixture, then inspect it before any new startup.
		if _, err := BackupRestore(ctx, BackupRestoreOptions{BackupDir: dir, DataDir: root}); err != nil {
			t.Fatal(err)
		}
		checkData(old)
		if version == 0 {
			assertRowInt(t, ctx, old.db, "SELECT (to_regclass('ctx_next.goose_db_version') IS NULL)::int", 1)
		} else {
			assertRowInt(t, ctx, old.db, "SELECT max(version_id) FROM goose_db_version", int(version))
		}
		if len(extra) == 0 {
			assertRowInt(t, ctx, old.db, "SELECT (to_regclass('ctx_next.desk_extra_migrations') IS NULL)::int", 1)
		} else {
			assertRowInt(t, ctx, old.db, "SELECT count(*) FROM desk_extra_migrations WHERE version_id > 0", len(extra))
		}
	}
	t.Run("legacy", func(t *testing.T) { check(t, 0, nil, "") })
	for _, base := range bases {
		baseVer := base.Version
		t.Run(fmt.Sprintf("base-%d", baseVer), func(t *testing.T) { check(t, baseVer, nil, "") })
	}
	for i := 1; i < len(all); i++ {
		prefix := all[:i]
		t.Run(fmt.Sprintf("extra-%d", prefix[len(prefix)-1].Version), func(t *testing.T) {
			check(t, last, prefix, baseLastPGData)
		})
	}
}

func TestMigrationBackupProjectRestart(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_HUB_REPO", "")
	ctx := t.Context()
	root, repo := newTempDeskDir(t, "vrn-up-project-"), initTestGitRepo(t)
	open := func() *App {
		a, err := OpenProject(ctx, root, repo, "main")
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	func() {
		a := open()
		defer a.Close()
		migrationSnapshots(t, root, 0)
		mustExec(t, ctx, a.db, "DELETE FROM desk_extra_migrations WHERE version_id=31")
		mustExec(t, ctx, a.db, "ALTER TABLE coordinator_turn DROP COLUMN operator_instruction")
	}()
	startupDir := t.TempDir()
	t.Setenv("VRN_DESK_STARTUP_DIR", startupDir)
	func() {
		a := open()
		defer a.Close()
		dir := migrationSnapshots(t, root, 1)
		m, err := BackupVerify(ctx, dir)
		if err != nil || m.Project == "" || m.Project != a.project {
			t.Fatalf("snapshot project %q, want %q: %v", m.Project, a.project, err)
		}
		assertRowInt(t, ctx, a.db, "SELECT count(*) FROM desk_extra_migrations WHERE version_id=31", 1)
		mustExec(t, ctx, a.db, "SELECT operator_instruction FROM coordinator_turn")
	}()
	for _, phase := range []string{"backup", "verify", "migrate", "complete"} {
		if info, err := os.Stat(filepath.Join(startupDir, phase)); err != nil || !info.IsDir() {
			t.Fatalf("startup marker %s: %v", phase, err)
		}
	}
	startupDir = t.TempDir()
	t.Setenv("VRN_DESK_STARTUP_DIR", startupDir)
	a := open()
	defer a.Close()
	migrationSnapshots(t, root, 1)
	if entries, err := os.ReadDir(startupDir); err != nil || len(entries) != 0 {
		t.Fatalf("no pending migration, got startup markers %v (%v)", entries, err)
	}
}

func TestMigrationBackupFailureStopsUpgrade(t *testing.T) {
	startupDir := t.TempDir()
	t.Setenv("VRN_DESK_STARTUP_DIR", startupDir)
	ctx := t.Context()
	a, root := migrationFixture(t, 0, nil)
	if err := os.WriteFile(filepath.Join(root, "backups"), []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	err := migrationsFor(a).migrateOnOpen(ctx, root, true)
	if err == nil || !strings.Contains(err.Error(), "миграция не начата") {
		t.Fatalf("want backup error, got %v", err)
	}
	assertRowInt(t, ctx, a.db, "SELECT (to_regclass('ctx_next.goose_db_version') IS NULL)::int", 1)
	assertRowInt(t, ctx, a.db, "SELECT (to_regclass('ctx_next.reply') IS NULL)::int", 1)
	assertUpgradeData(t, a)
	if _, err := os.Stat(filepath.Join(startupDir, "migrate")); !os.IsNotExist(err) {
		t.Fatalf("failed backup must not announce migration: %v", err)
	}
}

func TestMigrationBackupRetainedAfterFailure(t *testing.T) {
	ctx := t.Context()
	a, root := migrationFixture(t, 4, nil)
	mustExec(t, ctx, a.db, "CREATE TABLE review_artifacts (id bigint)")
	err := migrationsFor(a).migrateOnOpen(ctx, root, true)
	dir := migrationSnapshots(t, root, 1)
	if err == nil || !strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), "028_review_artifacts.sql") {
		t.Fatalf("want failed migration and recovery path, got %v", err)
	}
	assertUpgradeData(t, a)
}

func TestMigrationBackupProbedRepair(t *testing.T) {
	ctx := t.Context()
	all, err := pgops.DiscoverExtraMigrations(extraMigrationFS, extraMigrationsDir)
	if err != nil {
		t.Fatal(err)
	}
	a, root := migrationFixture(t, 4, all)
	// CASCADE drops the dependent FK from 061_operator_hunk_notes.sql while keeping the table schema probe intact.
	mustExec(t, ctx, a.db, "DROP TABLE review_diff_comment CASCADE")
	if err := migrationsFor(a).migrateOnOpen(ctx, root, true); err != nil {
		t.Fatal(err)
	}
	migrationSnapshots(t, root, 1)
	assertTablesExist(t, ctx, a.db, "ctx_next.review_diff_comment")
	assertUpgradeData(t, a)
}

func TestMigrationBackupInitDBTemplateCache(t *testing.T) {
	requireDeskPostgres(t)
	cacheRoot := t.TempDir()
	binDir := sharedPG.BinDir()

	var initCalls atomic.Int32
	fakeInit := func(_ context.Context, dst string) error {
		initCalls.Add(1)
		for _, sub := range []string{"base", "global"} {
			if err := os.MkdirAll(filepath.Join(dst, sub), 0o700); err != nil {
				return err
			}
		}
		if err := os.WriteFile(filepath.Join(dst, "PG_VERSION"), []byte("17\n"), 0o600); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, "postgresql.conf"), []byte("# test\n"), 0o600)
	}

	dst1 := filepath.Join(t.TempDir(), "pgdata-1")
	if err := desktest.CloneInitDBTemplate(t.Context(), cacheRoot, binDir, dst1, fakeInit); err != nil {
		t.Fatalf("first CloneInitDBTemplate failed: %v", err)
	}
	dst2 := filepath.Join(t.TempDir(), "pgdata-2")
	if err := desktest.CloneInitDBTemplate(t.Context(), cacheRoot, binDir, dst2, fakeInit); err != nil {
		t.Fatalf("second CloneInitDBTemplate failed: %v", err)
	}
	if got := initCalls.Load(); got != 1 {
		t.Fatalf("initFn called %d times, want 1 (cached template reuse)", got)
	}
	for _, dst := range []string{dst1, dst2} {
		if raw, err := os.ReadFile(filepath.Join(dst, "PG_VERSION")); err != nil || strings.TrimSpace(string(raw)) != "17" {
			t.Fatalf("cloned PG_VERSION in %s: %q, err=%v", dst, raw, err)
		}
	}

	// Corrupt cached template with postmaster.pid -> must rebuild automatically.
	tplDir, err := desktest.EnsureInitDBTemplate(t.Context(), cacheRoot, binDir, fakeInit)
	if err != nil {
		t.Fatalf("EnsureInitDBTemplate failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tplDir, "postmaster.pid"), []byte("12345\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst3 := filepath.Join(t.TempDir(), "pgdata-3")
	if err := desktest.CloneInitDBTemplate(t.Context(), cacheRoot, binDir, dst3, fakeInit); err != nil {
		t.Fatalf("rebuild CloneInitDBTemplate failed: %v", err)
	}
	if got := initCalls.Load(); got != 2 {
		t.Fatalf("initFn called %d times after invalidation, want 2", got)
	}
	if _, err := os.Stat(filepath.Join(dst3, "postmaster.pid")); !os.IsNotExist(err) {
		t.Fatalf("rebuilt clone must not contain postmaster.pid: %v", err)
	}

	// Replace cached template path with a symlink -> must fail closed without touching target.
	victim := t.TempDir()
	if err := os.RemoveAll(tplDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, tplDir); err != nil {
		t.Fatal(err)
	}
	if err := desktest.CloneInitDBTemplate(t.Context(), cacheRoot, binDir, filepath.Join(t.TempDir(), "pgdata-4"), fakeInit); err == nil {
		t.Fatal("expected symlink template path to fail closed")
	}

	// Verify sharedPG.CloneBlankPGData clones a real clean initdb directory.
	realClone := filepath.Join(t.TempDir(), "pgdata-real")
	if err := sharedPG.CloneBlankPGData(realClone); err != nil {
		t.Fatalf("sharedPG.CloneBlankPGData failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(realClone, "PG_VERSION")); err != nil {
		t.Fatalf("real blank clone missing PG_VERSION: %v", err)
	}
}
