package desktest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"vernier/internal/desk/pgops"
)

var legacyExtraMigrations = []struct {
	version int64
	probe   string
	label   string
}{
	{16, "probe_item_task_rev.sql", "item task_rev"},
	{17, "probe_review_diff_comments.sql", "review_diff_comment"},
	{18, "probe_coordinator_tables.sql", "coordinator tables"},
	{19, "probe_coordinator_chief_and_intake.sql", "coordinator chief tables"},
	{20, "probe_coordinator_dispatch_resume.sql", "coordinator dispatch resume"},
	{21, "probe_optimization_metrics.sql", "optimization metrics"},
	{22, "probe_research_cache.sql", "research cache"},
	{23, "probe_agent_friction_reports.sql", "agent friction reports"},
	{24, "probe_crash_only_durability.sql", "crash-only durability"},
	{25, "probe_coordinator_journal.sql", "coordinator journal"},
	{26, "probe_unlimited_wave_budget.sql", "unlimited wave_budget"},
	{27, "probe_autonomy_dial.sql", "autonomy dial"},
}

// LoadMigrationSQL reads a migration SQL file from internal/desk/sql/migrations/.
func LoadMigrationSQL(t testing.TB, name string) string {
	t.Helper()
	p := filepath.Join(ModuleRoot(t), "internal", "desk", "sql", "migrations", name)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read migration %s: %v", name, err)
	}
	return string(raw)
}

func reconcileLegacyExtraMigrations(t testing.TB, ctx context.Context, db *pgxpool.Pool) error {
	t.Helper()
	var hasExtraTable bool
	if err := db.QueryRow(ctx, LoadMigrationSQL(t, "probe_goose_state.sql")).Scan(nil, nil, &hasExtraTable); err != nil {
		return fmt.Errorf("inspect desk_extra_migrations presence: %w", err)
	}
	for _, m := range legacyExtraMigrations {
		var applied bool
		if err := db.QueryRow(ctx, LoadMigrationSQL(t, m.probe)).Scan(&applied); err != nil {
			return fmt.Errorf("inspect %s state: %w", m.label, err)
		}
		if applied {
			if !hasExtraTable {
				if _, err := db.Exec(ctx, LoadMigrationSQL(t, "ensure_extra_migrations_table.sql")); err != nil {
					return err
				}
				hasExtraTable = true
			}
			if _, err := db.Exec(ctx, LoadMigrationSQL(t, "backfill_extra_migration.sql"), m.version); err != nil {
				return fmt.Errorf("backfill extra migration %d (%s): %w", m.version, m.label, err)
			}
			continue
		}
		if hasExtraTable {
			if _, err := db.Exec(ctx, LoadMigrationSQL(t, "delete_extra_migration.sql"), m.version); err != nil {
				return fmt.Errorf("clear missing extra migration %d (%s): %w", m.version, m.label, err)
			}
		}
	}
	return nil
}

// MigrateWithTrace reconciles legacy extra migrations and runs Desk extra SQL
// migrations on a pre-migrated test database, returning executed SQL filenames.
func MigrateWithTrace(t testing.TB, ctx context.Context, db *pgxpool.Pool) ([]*goose.MigrationResult, []string, error) {
	t.Helper()
	if err := reconcileLegacyExtraMigrations(t, ctx, db); err != nil {
		return nil, nil, err
	}
	deskRoot := filepath.Join(ModuleRoot(t), "internal", "desk")
	extraExecuted, err := pgops.ApplyExtraMigrationsFromFS(ctx, db, os.DirFS(deskRoot), "sql/migrations/extra")
	if err != nil {
		return nil, nil, err
	}
	var executed []string
	seen := map[string]bool{}
	for _, name := range extraExecuted {
		if !seen[name] {
			seen[name] = true
			executed = append(executed, name)
		}
	}
	return nil, executed, nil
}
