package coord

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"vernier/internal/desk/pgops"
)

const (
	pgPreMigrationCleanerName = "pg-pre-migration-backups"
	pgPostgresLogCleanerName  = "pg-postgres-log"
)

// PGStorageCleanupOptions customizes retention and rotation thresholds for
// Desk PostgreSQL storage maintenance inside DiskCleanupRunner.
type PGStorageCleanupOptions struct {
	PreMigrationKeep           int
	PostgresLogMaxBytes        int64
	PostgresLogArchiveMaxBytes int64
	PostgresLogKeepArchives    int
}

func (r *DiskCleanupRunner) pgStorageOptions() PGStorageCleanupOptions {
	if r.opts.PGStorage == nil {
		return PGStorageCleanupOptions{}
	}
	return *r.opts.PGStorage
}

func (r *DiskCleanupRunner) pgopsCleaners(off func(string) bool) []DiskCleaner {
	if off("pgops") {
		return nil
	}
	var out []DiskCleaner
	if !off(pgPreMigrationCleanerName) {
		out = append(out, funcDiskCleaner{
			name:   pgPreMigrationCleanerName,
			detect: r.detectPreMigrationBackups,
			clean:  r.cleanPreMigrationBackups,
		})
	}
	if !off(pgPostgresLogCleanerName) {
		out = append(out, funcDiskCleaner{
			name:   pgPostgresLogCleanerName,
			detect: r.detectPostgresLog,
			clean:  r.cleanPostgresLog,
		})
	}
	return out
}

func (r *DiskCleanupRunner) resolvePGDataRoot(req DiskCleanupRequest) string {
	if v := strings.TrimSpace(req.DataRoot); v != "" {
		return v
	}
	if v := strings.TrimSpace(r.opts.DataRoot); v != "" {
		return v
	}
	if v, ok := r.opts.LookupEnv("VRN_DATA_DIR"); ok {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	if r.homeDirExplicit && strings.TrimSpace(r.opts.HomeDir) != "" {
		candidate := filepath.Join(r.opts.HomeDir, ".vernier")
		if isVernierDataRootCandidate(candidate) {
			return candidate
		}
	}
	return ""
}

func isVernierDataRootCandidate(dir string) bool {
	if !isExistingDir(dir) {
		return false
	}
	for _, rel := range []string{"desk.v1", filepath.Join("backups", pgops.PreMigrationBackupsSubdir), pgops.PostgresLogFileName} {
		if _, err := os.Lstat(filepath.Join(dir, rel)); err == nil {
			return true
		}
	}
	return false
}

func (r *DiskCleanupRunner) detectPreMigrationBackups(_ context.Context, req DiskCleanupRequest) bool {
	root := r.resolvePGDataRoot(req)
	if root == "" {
		return false
	}
	info, err := os.Lstat(pgops.PreMigrationBackupsDir(root))
	return err == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir()
}

func (r *DiskCleanupRunner) detectPostgresLog(_ context.Context, req DiskCleanupRequest) bool {
	root := r.resolvePGDataRoot(req)
	if root == "" {
		return false
	}
	info, err := os.Lstat(pgops.PostgresLogPath(root))
	return err == nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().IsRegular()
}

func (r *DiskCleanupRunner) cleanPreMigrationBackups(ctx context.Context, req DiskCleanupRequest) DiskCleanupItemResult {
	res := DiskCleanupItemResult{Name: pgPreMigrationCleanerName, Kind: "pgops", DryRun: req.DryRun}
	dataRoot := r.resolvePGDataRoot(req)
	if dataRoot == "" {
		res.Skipped, res.SkipReason = true, "no_data_root"
		return res
	}
	repoCanon := canonicalPath(req.RepoPath)
	preMigCanon := canonicalPath(pgops.PreMigrationBackupsDir(dataRoot))
	if isPathCoveredByProtected(preMigCanon, repoCanon, req.ProtectedPaths) {
		res.Skipped, res.SkipReason = true, "protected_path"
		return res
	}

	keep := r.pgStorageOptions().PreMigrationKeep
	plan, err := pgops.PrunePreMigrationBackups(ctx, dataRoot, pgops.PreMigrationRetentionOptions{
		Keep:   keep,
		DryRun: true,
	})
	if err != nil {
		res.Error = err.Error()
		return res
	}

	var eligible, protected []string
	for _, p := range plan.RemovedPaths {
		if isProtectedPath(canonicalPath(p), repoCanon, req.ProtectedPaths) {
			protected = append(protected, p)
			continue
		}
		eligible = append(eligible, p)
	}
	if len(eligible) == 0 {
		res.Skipped = true
		res.SkipReason = "within_retention"
		if len(protected) > 0 {
			res.SkipReason = "protected_path"
		}
		return res
	}

	if len(protected) <= 1 {
		var protectPath string
		if len(protected) == 1 {
			protectPath = protected[0]
		}
		if req.DryRun && protectPath == "" {
			res.FreedBytes, res.Targets = plan.FreedBytes, plan.RemovedPaths
			return res
		}
		out, runErr := pgops.PrunePreMigrationBackups(ctx, dataRoot, pgops.PreMigrationRetentionOptions{
			Keep:        keep,
			ProtectPath: protectPath,
			DryRun:      req.DryRun,
		})
		if runErr != nil {
			res.Error = runErr.Error()
			return res
		}
		res.FreedBytes, res.Targets = out.FreedBytes, out.RemovedPaths
		if len(res.Targets) == 0 {
			res.Skipped, res.SkipReason = true, "within_retention"
		}
		return res
	}

	res.FreedBytes, res.Targets, res.Error = removePreMigrationDirs(ctx, eligible, req.DryRun)
	if len(res.Targets) == 0 && res.Error == "" {
		res.Skipped, res.SkipReason = true, "within_retention"
	}
	return res
}

func removePreMigrationDirs(ctx context.Context, dirs []string, dryRun bool) (int64, []string, string) {
	var freed int64
	var targets, errs []string
	for _, p := range dirs {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err.Error())
			break
		}
		size := sumDirSizes(p)
		if !dryRun {
			st, err := os.Lstat(p)
			if err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", filepath.Base(p), err))
				continue
			}
			if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
				continue
			}
			if err := os.RemoveAll(p); err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", filepath.Base(p), err))
				continue
			}
		}
		freed += size
		targets = append(targets, p)
	}
	return freed, targets, strings.Join(errs, "; ")
}

func (r *DiskCleanupRunner) cleanPostgresLog(ctx context.Context, req DiskCleanupRequest) DiskCleanupItemResult {
	res := DiskCleanupItemResult{Name: pgPostgresLogCleanerName, Kind: "pgops", DryRun: req.DryRun}
	dataRoot := r.resolvePGDataRoot(req)
	if dataRoot == "" {
		res.Skipped, res.SkipReason = true, "no_data_root"
		return res
	}
	repoCanon := canonicalPath(req.RepoPath)
	logPath := pgops.PostgresLogPath(dataRoot)
	if isProtectedPath(canonicalPath(logPath), repoCanon, req.ProtectedPaths) {
		res.Skipped, res.SkipReason = true, "protected_path"
		return res
	}

	pgOpts := r.pgStorageOptions()
	rotOpts := pgops.PostgresLogRotateOptions{
		MaxBytes:        pgOpts.PostgresLogMaxBytes,
		ArchiveMaxBytes: pgOpts.PostgresLogArchiveMaxBytes,
		KeepArchives:    pgOpts.PostgresLogKeepArchives,
		DryRun:          true,
	}
	plan, err := pgops.RotatePostgresLog(ctx, dataRoot, rotOpts)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	if !plan.Rotated && len(plan.RemovedArchives) == 0 {
		res.Skipped, res.SkipReason = true, "below_threshold"
		return res
	}
	keepArchives := cmp.Or(pgOpts.PostgresLogKeepArchives, pgops.DefaultPostgresLogKeepArchives)
	if hasProtectedLogTargets(plan, keepArchives, repoCanon, req.ProtectedPaths) {
		res.Skipped, res.SkipReason = true, "protected_path"
		return res
	}

	if req.DryRun {
		res.FreedBytes, res.Targets = plan.FreedBytes, postgresLogTargets(plan)
		return res
	}
	rotOpts.DryRun = false
	out, err := pgops.RotatePostgresLog(ctx, dataRoot, rotOpts)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.FreedBytes, res.Targets = out.FreedBytes, postgresLogTargets(out)
	if !out.Rotated && len(out.RemovedArchives) == 0 {
		res.Skipped, res.SkipReason = true, "below_threshold"
	}
	return res
}

func hasProtectedLogTargets(plan pgops.PostgresLogRotateResult, keepArchives int, repoCanon string, protected map[string]struct{}) bool {
	if len(protected) == 0 && repoCanon == "" {
		return false
	}
	check := func(p string) bool {
		return p != "" && isProtectedPath(canonicalPath(p), repoCanon, protected)
	}
	if check(plan.Path) || check(plan.ArchivePath) {
		return true
	}
	if slices.ContainsFunc(plan.RemovedArchives, check) {
		return true
	}
	if plan.Rotated {
		for i := 1; i <= keepArchives; i++ {
			if check(fmt.Sprintf("%s.%d", plan.Path, i)) {
				return true
			}
		}
	}
	return false
}

func postgresLogTargets(out pgops.PostgresLogRotateResult) []string {
	var targets []string
	if out.Rotated && out.Path != "" {
		targets = append(targets, out.Path)
	}
	targets = append(targets, out.RemovedArchives...)
	return targets
}

func isPathCoveredByProtected(targetCanon, repoCanon string, protected map[string]struct{}) bool {
	if targetCanon == "" {
		return false
	}
	if repoCanon != "" && (targetCanon == repoCanon || slices.ContainsFunc([]string{".git", ".vernier", ".worktrees"}, func(seg string) bool {
		segPath := filepath.Join(repoCanon, seg)
		return targetCanon == segPath || isWithinDir(segPath, targetCanon)
	})) {
		return true
	}
	for raw := range protected {
		if p := canonicalPath(raw); p != "" && (targetCanon == p || isWithinDir(p, targetCanon)) {
			return true
		}
	}
	return false
}
