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

var probedMigrations = []struct{ probe, file, label string }{
	{"probe_item_task_rev.sql", "016_item_task_rev.sql", "item task_rev"},
	{"probe_review_diff_comments.sql", "017_review_diff_comments.sql", "review_diff_comment"},
	{"probe_coordinator_tables.sql", "018_coordinator_tables.sql", "coordinator tables"},
	{"probe_coordinator_chief_and_intake.sql", "019_coordinator_chief_and_intake.sql", "coordinator chief tables"},
	{"probe_coordinator_dispatch_resume.sql", "020_coordinator_dispatch_resume.sql", "coordinator dispatch resume"},
	{"probe_optimization_metrics.sql", "021_optimization_metrics.sql", "optimization metrics"},
	{"probe_research_cache.sql", "022_research_cache.sql", "research cache"},
	{"probe_agent_friction_reports.sql", "023_agent_friction_reports.sql", "agent friction reports"},
	{"probe_crash_only_durability.sql", "024_crash_only_durability.sql", "crash-only durability"},
	{"probe_coordinator_journal.sql", "025_coordinator_journal.sql", "coordinator journal"},
	{"probe_unlimited_wave_budget.sql", "026_unlimited_wave_budget.sql", "unlimited wave_budget"},
	{"probe_autonomy_dial.sql", "027_autonomy_dial.sql", "autonomy dial"},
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

// MigrateWithTrace re-applies probed and extra Desk SQL migrations on a pre-migrated
// test database and returns the trace of executed SQL filenames.
func MigrateWithTrace(t testing.TB, ctx context.Context, db *pgxpool.Pool) ([]*goose.MigrationResult, []string, error) {
	t.Helper()
	var executed []string
	seen := map[string]bool{}
	record := func(name string) {
		if !seen[name] {
			seen[name] = true
			executed = append(executed, name)
		}
	}
	for _, m := range probedMigrations {
		var applied bool
		if err := db.QueryRow(ctx, LoadMigrationSQL(t, m.probe)).Scan(&applied); err != nil {
			return nil, nil, fmt.Errorf("inspect %s state: %w", m.label, err)
		}
		if !applied {
			if _, err := db.Exec(ctx, LoadMigrationSQL(t, m.file)); err != nil {
				return nil, nil, fmt.Errorf("apply %s migration: %w", m.label, err)
			}
			record(m.file)
		}
	}
	deskRoot := filepath.Join(ModuleRoot(t), "internal", "desk")
	extraExecuted, err := pgops.ApplyExtraMigrationsFromFS(ctx, db, os.DirFS(deskRoot), "sql/migrations/extra")
	if err != nil {
		return nil, nil, err
	}
	for _, name := range extraExecuted {
		record(name)
	}
	return nil, executed, nil
}
