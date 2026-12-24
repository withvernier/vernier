package planning

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/desk/core/action"
	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/gitcmd"
	"vernier/internal/openspec"
)

const (
	DuplicateMigrationVersionCode = "duplicate_migration_version"
	extraMigrationDir             = "internal/desk/sql/migrations/extra/"
)

// MigrationReservation describes the declared paths of a part in another open or approved plan.
type MigrationReservation struct {
	Label string
	Paths []string
}

func PlansExtraMigration(rows []action.Criteria) bool {
	return slices.ContainsFunc(rows, func(row action.Criteria) bool {
		return slices.ContainsFunc(row.Paths, func(raw string) bool {
			return extraMigrationVersion(normalizeIntentPath(raw)) != 0
		})
	})
}

// MigrationPreflightWarnings checks new paths against the target tree and other plans.
func MigrationPreflightWarnings(ctx context.Context, repoPath, branch string, rows []action.Criteria, peers []MigrationReservation) []openspec.PlanPreflightWarning {
	if !PlansExtraMigration(rows) {
		return nil
	}
	branch, existing := targetMigrationPaths(ctx, repoPath, branch)
	byVersion := make(map[int64][]string)
	for file := range existing {
		version := extraMigrationVersion(file)
		byVersion[version] = append(byVersion[version], fmt.Sprintf("ветка %s (%s)", branch, file))
	}
	for _, peer := range peers {
		for _, file := range normalizeIntentPaths(peer.Paths) {
			if version := extraMigrationVersion(file); version != 0 {
				byVersion[version] = append(byVersion[version], fmt.Sprintf("%s (%s)", peer.Label, file))
			}
		}
	}
	for version, conflicts := range byVersion {
		slices.Sort(conflicts)
		byVersion[version] = slices.Compact(conflicts)
	}

	var warnings []openspec.PlanPreflightWarning
	for i, row := range rows {
		for _, file := range normalizeIntentPaths(row.Paths) {
			version := extraMigrationVersion(file)
			conflicts := byVersion[version]
			if version == 0 || existing[file] || len(conflicts) == 0 {
				continue
			}
			warnings = append(warnings, openspec.PlanPreflightWarning{
				Code:       DuplicateMigrationVersionCode,
				Part:       "R" + strconv.Itoa(i+1),
				Path:       file,
				Overlaps:   slices.Clone(conflicts),
				Message:    fmt.Sprintf("Номер SQL-миграции %d уже занят: %s", version, strings.Join(conflicts, ", ")),
				Suggestion: "Выберите свободный номер SQL-миграции и обновите путь в плане.",
			})
		}
	}
	return warnings
}

func targetMigrationPaths(ctx context.Context, repoPath, branch string) (string, map[string]bool) {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		repo, err := gitcheck.Open(ctx, repoPath, "")
		if err != nil {
			return "", nil
		}
		branch = repo.Branch
	}
	repo := gitcmd.Repo{Path: repoPath}
	head, err := repo.Head(ctx, branch)
	if err != nil {
		return branch, nil
	}
	listing, err := repo.Raw(ctx, "--literal-pathspecs", "ls-tree", "-z", "--full-tree", head, "--", extraMigrationDir)
	if err != nil {
		return branch, nil
	}
	paths := make(map[string]bool)
	for entry := range strings.SplitSeq(string(listing), "\x00") {
		metadata, file, ok := strings.Cut(entry, "\t")
		if ok && strings.Contains(metadata, " blob ") && extraMigrationVersion(file) != 0 {
			paths[file] = true
		}
	}
	return branch, paths
}

func extraMigrationVersion(file string) int64 {
	name, ok := strings.CutPrefix(file, extraMigrationDir)
	if !ok || strings.Contains(name, "/") || !strings.HasSuffix(name, ".sql") {
		return 0
	}
	// Match the prefix accepted by the extra migration loader and the Git tree check.
	i := 0
	for i < len(name) && name[i] >= '0' && name[i] <= '9' {
		i++
	}
	if i == 0 || i == len(name) || (name[i] != '_' && name[i] != '.') {
		return 0
	}
	version, err := strconv.ParseInt(name[:i], 10, 64)
	if err != nil {
		return 0
	}
	return version
}
