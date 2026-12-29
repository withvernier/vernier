package desk

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/pgops"
	"vernier/internal/desk/project"
	deskschema "vernier/internal/desk/sql/schema"
)

const extraMigrationsDir = "sql/migrations/extra"

//go:embed all:sql/migrations/extra
var extraMigrationFS embed.FS

const gooseTableName = "ctx_next.goose_db_version"

//go:embed sql/migrations/*.sql
var migrationFS embed.FS

// createTrgmExtensionSQL is shared with backup restore (without trailing semicolon).
var createTrgmExtensionSQL = strings.TrimRight(strings.TrimSpace(mustLoadMigrationSQL("011_trgm_extension.sql")), ";")

func mustLoadMigrationSQL(name string) string {
	sqlText, err := loadMigrationSQL(name)
	if err != nil {
		panic(err)
	}
	return sqlText
}

func loadMigrationSQL(name string) (string, error) {
	raw, err := migrationFS.ReadFile("sql/migrations/" + name)
	if err != nil {
		return "", fmt.Errorf("read embedded migration %s: %w", name, err)
	}
	return string(raw), nil
}

func execTxMigration(ctx context.Context, tx *sql.Tx, name string) error {
	query, err := loadMigrationSQL(name)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, query); err != nil {
		return fmt.Errorf("exec migration %s: %w", name, err)
	}
	return nil
}

func (a *startupMigrations) execMigration(ctx context.Context, name string) error {
	query, err := loadMigrationSQL(name)
	if err != nil {
		return err
	}
	if _, err := a.db.Exec(ctx, query); err != nil {
		return fmt.Errorf("exec migration %s: %w", name, err)
	}
	return nil
}

type migrationSession struct {
	executed []string
	seen     map[string]bool
}

func newMigrationSession() *migrationSession {
	return &migrationSession{seen: make(map[string]bool)}
}

func (s *migrationSession) execTxOnce(ctx context.Context, tx *sql.Tx, name string) error {
	if s.seen[name] {
		return nil
	}
	if err := execTxMigration(ctx, tx, name); err != nil {
		return err
	}
	s.seen[name] = true
	s.executed = append(s.executed, name)
	return nil
}

func (s *migrationSession) execOnce(ctx context.Context, app *startupMigrations, name string) error {
	if s.seen[name] {
		return nil
	}
	if err := app.execMigration(ctx, name); err != nil {
		return err
	}
	s.seen[name] = true
	s.executed = append(s.executed, name)
	return nil
}

func deskMigrations(session *migrationSession) []*goose.Migration {
	return []*goose.Migration{
		goose.NewGoMigration(1, &goose.GoFunc{RunTx: upBaseSchema}, nil),
		goose.NewGoMigration(2, &goose.GoFunc{RunTx: session.upExtensions}, nil),
		goose.NewGoMigration(3, &goose.GoFunc{RunTx: session.upProvenanceAndClaims}, nil),
		goose.NewGoMigration(4, &goose.GoFunc{RunTx: session.upRebrandVRNTaskKeys}, nil),
	}
}

func newMigrationProvider(sqlDB *sql.DB, session *migrationSession) (*goose.Provider, error) {
	return goose.NewProvider(
		goose.DialectPostgres,
		sqlDB,
		nil,
		goose.WithTableName(gooseTableName),
		goose.WithDisableGlobalRegistry(true),
		goose.WithGoMigrations(deskMigrations(session)...),
	)
}

func (a *startupMigrations) migrate(ctx context.Context) ([]*goose.MigrationResult, error) {
	results, _, err := a.migrateWithTrace(ctx)
	return results, err
}

func (a *startupMigrations) ensureTrgm(ctx context.Context, session *migrationSession) {
	if err := session.execOnce(ctx, a, "011_trgm_extension.sql"); err == nil {
		if idxErr := session.execOnce(ctx, a, "012_search_trgm_index.sql"); idxErr == nil {
			*a.hasTrgm = true
		}
	}
}

func (a *startupMigrations) migrateWithTrace(ctx context.Context) ([]*goose.MigrationResult, []string, error) {
	return a.migrateWithExtraFS(ctx, extraMigrationFS, extraMigrationsDir)
}

func (a *startupMigrations) migrateWithExtraFS(ctx context.Context, extraFS fs.FS, extraDir string) ([]*goose.MigrationResult, []string, error) {
	session := newMigrationSession()
	if err := session.execOnce(ctx, a, "000_create_schema.sql"); err != nil {
		return nil, nil, fmt.Errorf("create ctx_next schema: %w", err)
	}
	var hadDeskMeta bool
	if err := a.db.QueryRow(ctx, mustLoadMigrationSQL("probe_desk_meta.sql")).Scan(&hadDeskMeta); err != nil {
		return nil, nil, fmt.Errorf("inspect base schema state: %w", err)
	}
	// If an older test or manual restore dropped ctx_next.reply while keeping goose_db_version,
	// allow migration 00002 to re-run cleanly and restore the extension schema.
	var hasGoose, hasReply bool
	if err := a.db.QueryRow(ctx, mustLoadMigrationSQL("probe_goose_state.sql")).Scan(&hasGoose, &hasReply, nil); err != nil {
		return nil, nil, fmt.Errorf("inspect migration state: %w", err)
	}
	if hasGoose && !hasReply {
		if _, err := a.db.Exec(ctx, mustLoadMigrationSQL("reset_goose_ext.sql")); err != nil {
			return nil, nil, fmt.Errorf("reset missing extension migration: %w", err)
		}
	}
	sqlDB := stdlib.OpenDBFromPool(a.db)
	defer sqlDB.Close()

	provider, err := newMigrationProvider(sqlDB, session)
	if err != nil {
		return nil, nil, fmt.Errorf("init goose provider: %w", err)
	}
	results, err := provider.Up(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("apply migrations: %w", err)
	}
	a.ensureTrgm(ctx, session)
	if hadDeskMeta {
		if err := a.reconcileLegacyExtraMigrations(ctx, extraFS, extraDir); err != nil {
			return nil, nil, err
		}
	}
	extraExecuted, err := pgops.ApplyExtraMigrationsFromFS(ctx, a.db, extraFS, extraDir)
	if err != nil {
		return nil, nil, err
	}
	for _, name := range extraExecuted {
		if !session.seen[name] {
			session.seen[name] = true
			session.executed = append(session.executed, name)
		}
	}
	return results, session.executed, nil
}

func upBaseSchema(ctx context.Context, tx *sql.Tx) error {
	var exists bool
	if err := tx.QueryRowContext(ctx, mustLoadMigrationSQL("probe_desk_meta.sql")).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	baseSchema := strings.Replace(deskschema.SchemaSQL, "CREATE SCHEMA ctx_next;", "CREATE SCHEMA IF NOT EXISTS ctx_next;", 1)
	if _, err := tx.ExecContext(ctx, baseSchema+"\n"+deskschema.TablesSQL); err != nil {
		return err
	}
	return nil
}

func (s *migrationSession) upExtensions(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "SET LOCAL search_path = ctx_next, pg_catalog"); err != nil {
		return err
	}
	if err := s.execTxOnce(ctx, tx, "001_reply.sql"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, deskschema.ExtensionsSQL); err != nil {
		return err
	}
	for _, name := range []string{
		"002_commands_and_tree_sha.sql",
		"003_desk_blobs.sql",
		"004_zones_and_telemetry.sql",
		"005_task_close_columns.sql",
	} {
		if err := s.execTxOnce(ctx, tx, name); err != nil {
			return err
		}
	}
	return nil
}

func (s *migrationSession) upProvenanceAndClaims(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "SET LOCAL search_path = ctx_next, pg_catalog"); err != nil {
		return err
	}
	for _, name := range []string{
		"003_desk_blobs.sql",
		"006_provenance_and_claims.sql",
	} {
		if err := s.execTxOnce(ctx, tx, name); err != nil {
			return err
		}
	}
	return nil
}

func (s *migrationSession) upRebrandVRNTaskKeys(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "SET LOCAL search_path = ctx_next, pg_catalog"); err != nil {
		return err
	}
	for _, name := range []string{
		"002_commands_and_tree_sha.sql",
		"003_desk_blobs.sql",
		"004_zones_and_telemetry.sql",
		"005_task_close_columns.sql",
		"007_result_risk.sql",
		"008_hybrid_search.sql",
		"009_work_run_modes_and_waves.sql",
		"010_track3_git_tables.sql",
		"015_rebrand_vrn_task_keys.sql",
	} {
		if err := s.execTxOnce(ctx, tx, name); err != nil {
			return err
		}
	}
	return nil
}

func (a *startupMigrations) migrateOnOpen(ctx context.Context, root string, exists bool) error {
	if !exists {
		return a.applyStartupMigrations(ctx)
	}
	pending, err := a.migrationsPending(ctx)
	if err != nil {
		return fmt.Errorf("проверка миграций хранилища: %w", err)
	}
	if !pending {
		// Optional search support may become available between restarts.
		a.ensureTrgm(ctx, newMigrationSession())
		return nil
	}
	dir, err := a.backupBeforeMigration(ctx, root)
	if err != nil {
		return fmt.Errorf("миграция не начата, не удалось сохранить резервную копию: %w", err)
	}
	slog.Info(fmt.Sprintf("Резервная копия перед миграцией: %s", dir))
	if err := a.applyStartupMigrations(ctx); err != nil {
		return fmt.Errorf("ошибка миграции, резервная копия сохранена в %s: %w", dir, err)
	}
	if res, err := pgops.PrunePreMigrationBackups(ctx, root, pgops.PreMigrationRetentionOptions{
		Keep:        pgops.DefaultPreMigrationBackupKeep,
		ProtectPath: dir,
	}); err != nil {
		slog.Warn(fmt.Sprintf("Очистка устаревших pre-migration копий: %v", err))
	} else if len(res.Removed) > 0 {
		slog.Info(fmt.Sprintf("Очищены устаревшие pre-migration копии: удалено=%d, освобождено=%d", len(res.Removed), res.FreedBytes))
	}
	if res, err := pgops.RotatePostgresLog(ctx, root, pgops.PostgresLogRotateOptions{}); err != nil {
		slog.Warn(fmt.Sprintf("Ротация postgres.log после миграции: %v", err))
	} else if res.Rotated || res.FreedBytes > 0 {
		slog.Info(fmt.Sprintf("Ротация postgres.log: освобождено=%d", res.FreedBytes))
	}
	return nil
}

func (a *startupMigrations) applyStartupMigrations(ctx context.Context) error {
	markStartupPhase("migrate")
	if _, err := a.migrate(ctx); err != nil {
		return err
	}
	markStartupPhase("complete")
	return nil
}

// Startup clients own the private directory and can leave at any point. The
// markers are optional diagnostics and do not participate in backup durability.
func markStartupPhase(phase string) string {
	dir := os.Getenv("VRN_DESK_STARTUP_DIR")
	if dir == "" {
		return ""
	}
	marker := filepath.Join(dir, phase)
	if err := os.Mkdir(marker, 0700); err != nil {
		return ""
	}
	return marker
}

func watchStartupDumpGrowth(ctx context.Context, dumpPath, marker string) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var size int64
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if dump, err := os.Stat(dumpPath); err == nil && dump.Size() > size {
				size = dump.Size()
				if err := os.Chtimes(marker, now, now); err != nil {
					return
				}
			}
		}
	}
}

func (a *startupMigrations) migrationsPending(ctx context.Context) (bool, error) {
	// Even HasPending creates missing Goose tables. Detect legacy databases
	// first, including the missing-reply case that resets the version history.
	var base, reply, extra bool
	if err := a.db.QueryRow(ctx, mustLoadMigrationSQL("probe_goose_state.sql")).Scan(&base, &reply, &extra); err != nil {
		return false, err
	}
	if !base || !reply || !extra {
		return true, nil
	}

	sqlDB := stdlib.OpenDBFromPool(a.db)
	defer sqlDB.Close()
	provider, err := newMigrationProvider(sqlDB, newMigrationSession())
	if err != nil {
		return false, err
	}
	if pending, err := provider.HasPending(ctx); err != nil || pending {
		return pending, err
	}
	if pending, err := a.legacyProbesPending(ctx); err != nil || pending {
		return pending, err
	}
	discovered, err := pgops.DiscoverExtraMigrations(extraMigrationFS, extraMigrationsDir)
	if err != nil || len(discovered) == 0 {
		return false, err
	}
	var executed []string
	extras, err := pgops.NewExtraMigrationProvider(sqlDB, discovered, &executed)
	if err != nil {
		return false, err
	}
	return extras.HasPending(ctx)
}

// Keep upgrade snapshots out of the scheduler's rotation. Publish only verified
// backups, and retain them even when a later migration fails.
func (a *startupMigrations) backupBeforeMigration(ctx context.Context, root string) (string, error) {
	bin, err := a.pg.DumpClient(ctx)
	if err != nil {
		return "", err
	}
	parent := filepath.Join(root, "backups", "pre-migration")
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(parent, ".pending-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if marker := markStartupPhase("backup"); marker != "" {
		progressCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		go watchStartupDumpGrowth(progressCtx, filepath.Join(tmp, BackupDumpFile+".tmp"), marker)
	}
	if _, err := pgops.CreateRunningBackup(ctx, root, bin, BackupCreateOptions{BackupDir: tmp}); err != nil {
		return "", err
	}
	markStartupPhase("verify")
	manifest, err := BackupVerify(ctx, tmp)
	if err != nil {
		return "", err
	}
	if manifest.SizeBytes <= 0 {
		return "", fmt.Errorf("pg_dump создал пустой дамп")
	}
	if manifest.Project != a.project {
		return "", fmt.Errorf("проект резервной копии не совпадает с проектом хранилища")
	}
	for _, name := range []string{manifest.DumpFile, BackupManifestFile} {
		if err := syncBackupFile(filepath.Join(tmp, name)); err != nil {
			return "", err
		}
	}
	if err := pgops.SyncDirDurable(tmp); err != nil {
		return "", err
	}
	dir := filepath.Join(parent, "backup-"+time.Now().UTC().Format("20060102T150405.000000000Z"))
	if err := os.Rename(tmp, dir); err != nil {
		return "", err
	}
	for _, path := range []string{parent, filepath.Dir(parent), root} {
		if err := pgops.SyncDirDurable(path); err != nil {
			return "", fmt.Errorf("синхронизация %s: %w", path, err)
		}
	}
	return dir, nil
}

func syncBackupFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := pgops.SyncFileDurable(f); err != nil {
		_ = f.Close()
		return fmt.Errorf("синхронизация %s: %w", filepath.Base(path), err)
	}
	return f.Close()
}

type startupMigrations struct {
	db      *pgxpool.Pool
	pg      *pgops.Server
	project string
	hasTrgm *bool
}

func migrationsFor(a *App) *startupMigrations {
	return &startupMigrations{db: a.db, pg: &a.pg, project: a.project, hasTrgm: &a.hasTrgm}
}

func mustLoadExtraMigrationSQL(name string) string {
	raw, err := extraMigrationFS.ReadFile(path.Join(extraMigrationsDir, name))
	if err != nil {
		panic(fmt.Sprintf("read embedded extra migration %s: %v", name, err))
	}
	return string(raw)
}

func bindProject(a *App, ctx context.Context, tx pgx.Tx, fresh bool) error {
	q := dbgen.New(tx)
	if fresh {
		if _, err := tx.Exec(ctx, mustLoadMigrationSQL("013_create_desk_project.sql")); err != nil {
			return err
		}
		if err := q.InsertDeskProject(ctx, a.project); err != nil {
			return err
		}
	}
	// Both IDs are assigned once in the same transaction, including on legacy databases.
	if _, err := tx.Exec(ctx, mustLoadMigrationSQL("014_alter_desk_project_ids.sql")); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, mustLoadExtraMigrationSQL("032_project_branches.sql")); err != nil {
		return err
	}
	repo, _ := branchesFor(a).PrimaryRepo()
	binding, err := project.LoadBinding(ctx, q, a.project, repo.Branch)
	if err != nil {
		return err
	}
	a.identity = binding.Identity
	branchesFor(a).SetBranchMirror(binding.BaseBranch, binding.ActiveBranch)
	return nil
}

type legacyExtraMigration struct {
	version int64
	probe   string
	file    string
	label   string
}

var legacyExtraMigrations = []legacyExtraMigration{
	{16, "probe_item_task_rev.sql", "016_item_task_rev.sql", "item task_rev"},
	{17, "probe_review_diff_comments.sql", "017_review_diff_comments.sql", "review_diff_comment"},
	{18, "probe_coordinator_tables.sql", "018_coordinator_tables.sql", "coordinator tables"},
	{19, "probe_coordinator_chief_and_intake.sql", "019_coordinator_chief_and_intake.sql", "coordinator chief tables"},
	{20, "probe_coordinator_dispatch_resume.sql", "020_coordinator_dispatch_resume.sql", "coordinator dispatch resume"},
	{21, "probe_optimization_metrics.sql", "021_optimization_metrics.sql", "optimization metrics"},
	{22, "probe_research_cache.sql", "022_research_cache.sql", "research cache"},
	{23, "probe_agent_friction_reports.sql", "023_agent_friction_reports.sql", "agent friction reports"},
	{24, "probe_crash_only_durability.sql", "024_crash_only_durability.sql", "crash-only durability"},
	{25, "probe_coordinator_journal.sql", "025_coordinator_journal.sql", "coordinator journal"},
	{26, "probe_unlimited_wave_budget.sql", "026_unlimited_wave_budget.sql", "unlimited wave_budget"},
	{27, "probe_autonomy_dial.sql", "027_autonomy_dial.sql", "autonomy dial"},
}

func (a *startupMigrations) migrationApplied(ctx context.Context, probeFile, label string) (bool, error) {
	var applied bool
	if err := a.db.QueryRow(ctx, mustLoadMigrationSQL(probeFile)).Scan(&applied); err != nil {
		return false, fmt.Errorf("inspect %s state: %w", label, err)
	}
	return applied, nil
}

func (a *startupMigrations) legacyProbesPending(ctx context.Context) (bool, error) {
	for _, m := range legacyExtraMigrations {
		applied, err := a.migrationApplied(ctx, m.probe, m.label)
		if err != nil {
			return false, err
		}
		if !applied {
			return true, nil
		}
	}
	return false, nil
}

// reconcileLegacyExtraMigrations synchronizes probed migrations 016..027 with
// ctx_next.desk_extra_migrations before goose runs extra/ migrations. Already
// applied objects are backfilled as applied so 023/027 never overwrite newer
// objects from 034; missing objects clear stale version rows for repair.
func (a *startupMigrations) reconcileLegacyExtraMigrations(ctx context.Context, extraFS fs.FS, extraDir string) error {
	if extraFS == nil {
		return nil
	}
	var hasExtraTable bool
	if err := a.db.QueryRow(ctx, mustLoadMigrationSQL("probe_goose_state.sql")).Scan(nil, nil, &hasExtraTable); err != nil {
		return fmt.Errorf("inspect desk_extra_migrations presence: %w", err)
	}
	for _, m := range legacyExtraMigrations {
		if _, err := fs.Stat(extraFS, path.Join(extraDir, m.file)); err != nil {
			continue
		}
		applied, err := a.migrationApplied(ctx, m.probe, m.label)
		if err != nil {
			return err
		}
		if applied {
			if !hasExtraTable {
				if _, err := a.db.Exec(ctx, mustLoadMigrationSQL("ensure_extra_migrations_table.sql")); err != nil {
					return fmt.Errorf("ensure ctx_next.desk_extra_migrations: %w", err)
				}
				hasExtraTable = true
			}
			if _, err := a.db.Exec(ctx, mustLoadMigrationSQL("backfill_extra_migration.sql"), m.version); err != nil {
				return fmt.Errorf("backfill extra migration %d (%s): %w", m.version, m.label, err)
			}
			continue
		}
		if hasExtraTable {
			if _, err := a.db.Exec(ctx, mustLoadMigrationSQL("delete_extra_migration.sql"), m.version); err != nil {
				return fmt.Errorf("clear missing extra migration %d (%s): %w", m.version, m.label, err)
			}
		}
	}
	return nil
}
