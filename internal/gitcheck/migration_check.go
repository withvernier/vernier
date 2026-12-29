package gitcheck

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

const extraMigrationDir = "internal/desk/sql/migrations/extra/"

// CheckDuplicateExtraMigrations reports every duplicate extra migration version in treeish.
func CheckDuplicateExtraMigrations(ctx context.Context, repoPath, treeish string) error {
	repo := Repository{Path: repoPath}
	tree, err := repo.git(ctx, "rev-parse", "--verify", "--end-of-options", treeish+"^{tree}")
	if err != nil {
		return fmt.Errorf("resolve Git tree %q for extra migration check: %w", treeish, err)
	}
	listing, err := repo.git(ctx, "--literal-pathspecs", "ls-tree", "-z", "--full-tree", tree, "--", extraMigrationDir)
	if err != nil {
		return fmt.Errorf("list extra migrations in Git tree %q: %w", treeish, err)
	}
	var paths []string
	for entry := range strings.SplitSeq(listing, "\x00") {
		metadata, path, ok := strings.Cut(entry, "\t")
		if ok && strings.Contains(metadata, " blob ") {
			paths = append(paths, path)
		}
	}
	duplicates := FindDuplicateMigrationVersions(paths)
	if len(duplicates) == 0 {
		return nil
	}
	var conflicts strings.Builder
	for _, version := range slices.Sorted(maps.Keys(duplicates)) {
		fmt.Fprintf(&conflicts, "\n  version %d: %q", version, duplicates[version])
	}
	return fmt.Errorf("%ws in Git tree %q:%s", ErrDuplicateExtraMigrationVersion, treeish, conflicts.String())
}

// FindDuplicateMigrationVersions groups distinct repository-relative extra migration paths
// by duplicate version. Each list of conflicting paths is sorted.
func FindDuplicateMigrationVersions(paths []string) map[int64][]string {
	versions := make(map[int64][]string)
	for _, path := range paths {
		name, ok := strings.CutPrefix(path, extraMigrationDir)
		if !ok || strings.Contains(name, "/") || !strings.HasSuffix(name, ".sql") {
			continue
		}
		// Match the numeric prefix accepted by pgops.parseExtraMigrationVersion.
		i := 0
		for i < len(name) && name[i] >= '0' && name[i] <= '9' {
			i++
		}
		if i == 0 || i == len(name) || (name[i] != '_' && name[i] != '.') {
			continue
		}
		version, err := strconv.ParseInt(name[:i], 10, 64)
		if err != nil || version <= 0 {
			continue
		}
		versions[version] = append(versions[version], path)
	}
	for version, files := range versions {
		slices.Sort(files)
		files = slices.Compact(files)
		if len(files) < 2 {
			delete(versions, version)
			continue
		}
		versions[version] = files
	}
	return versions
}
