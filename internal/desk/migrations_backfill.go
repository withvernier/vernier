package desk

import (
	"context"
	"fmt"
	"io/fs"
	"path"
)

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
