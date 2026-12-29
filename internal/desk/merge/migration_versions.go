package merge

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"unicode"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/pgops"
	"vernier/internal/gitcheck"
)

const migrationDirsPath = ".vernier/migration-dirs"

type migrationConfig struct {
	blob string
	dirs []string
}

type migrationTreeEntry struct {
	mode, kind, oid, name string
}

func listMigrationTree(ctx context.Context, repo gitcheck.Repository, tree string, paths ...string) ([]migrationTreeEntry, error) {
	args := append([]string{"--literal-pathspecs", "ls-tree", "-z", "--full-tree", tree, "--"}, paths...)
	raw, err := RunReadOnlyGit(ctx, repo.Path, args...)
	if ctxErr := wrapMergeContextError(ctx, err); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		return nil, wrapMergeError(ctx, "git ls-tree", err)
	}
	var entries []migrationTreeEntry
	for record := range strings.SplitSeq(raw, "\x00") {
		if record == "" {
			continue
		}
		meta, name, ok := strings.Cut(record, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 {
			return nil, deskkit.Problem(fmt.Sprintf("invalid git ls-tree entry %q", record))
		}
		entries = append(entries, migrationTreeEntry{mode: fields[0], kind: fields[1], oid: fields[2], name: name})
	}
	return entries, nil
}

func readMigrationConfig(ctx context.Context, repo gitcheck.Repository, target string) (migrationConfig, error) {
	var config migrationConfig
	if err := wrapMergeContextError(ctx, ctx.Err()); err != nil {
		return config, err
	}
	if repo.Path == "" || target == "" {
		return config, nil
	}
	if !validSHA(target) {
		return config, deskkit.Problem(fmt.Sprintf("invalid target commit for %s", migrationDirsPath))
	}
	entries, err := listMigrationTree(ctx, repo, target, migrationDirsPath)
	if err != nil {
		return config, wrapMergeError(ctx, fmt.Sprintf("read %s from target", migrationDirsPath), err)
	}
	if len(entries) == 0 {
		return config, nil
	}
	entry := entries[0]
	if entry.name != migrationDirsPath || entry.kind != "blob" || (entry.mode != "100644" && entry.mode != "100755") {
		return config, deskkit.Problem(fmt.Sprintf("%s in target must be a regular file", migrationDirsPath))
	}
	raw, err := RunReadOnlyGit(ctx, repo.Path, "cat-file", "blob", entry.oid)
	if ctxErr := wrapMergeContextError(ctx, err); ctxErr != nil {
		return config, ctxErr
	}
	if err != nil {
		return config, wrapMergeError(ctx, fmt.Sprintf("read %s from target", migrationDirsPath), err)
	}
	config.blob = entry.oid
	seen := make(map[string]bool)
	for line := range strings.SplitSeq(raw, "\n") {
		dir := strings.TrimSpace(line)
		if dir == "" || strings.HasPrefix(dir, "#") {
			continue
		}
		if !fs.ValidPath(dir) || dir == "." || strings.ContainsRune(dir, '\\') || strings.IndexFunc(dir, unicode.IsControl) >= 0 {
			return migrationConfig{}, deskkit.Problem(fmt.Sprintf("%s: invalid repository-relative migration directory %q", migrationDirsPath, dir))
		}
		if !seen[dir] {
			config.dirs = append(config.dirs, dir)
			seen[dir] = true
		}
	}
	return config, nil
}

func (c migrationConfig) checkVersions(ctx context.Context, repo gitcheck.Repository, tree string) error {
	if err := wrapMergeContextError(ctx, ctx.Err()); err != nil {
		return err
	}
	if len(c.dirs) == 0 {
		return nil
	}
	for _, dir := range c.dirs {
		matches, err := listMigrationTree(ctx, repo, tree, dir)
		if err != nil {
			return wrapMergeError(ctx, fmt.Sprintf("find migration directory %q in final tree", dir), err)
		}
		if len(matches) == 0 {
			continue
		}
		entry := matches[0]
		if entry.name != dir || entry.kind != "tree" {
			return deskkit.Problem(fmt.Sprintf("%s: %q is not a directory in the final tree", migrationDirsPath, dir))
		}
		entries, err := listMigrationTree(ctx, repo, entry.oid)
		if err != nil {
			return wrapMergeError(ctx, fmt.Sprintf("list migrations in %q", dir), err)
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.kind == "blob" {
				names = append(names, entry.name)
			}
		}
		if err := checkExtraMigrationVersions(dir, names); err != nil {
			return classifyMigrationVersionError(err)
		}
	}
	return wrapMergeContextError(ctx, ctx.Err())
}

type duplicateMigrationVersionError struct {
	err error
}

func (e duplicateMigrationVersionError) Error() string {
	return e.err.Error()
}

func (e duplicateMigrationVersionError) Unwrap() []error {
	return []error{gitcheck.ErrDuplicateExtraMigrationVersion, e.err}
}

func checkExtraMigrationVersions(dir string, names []string) error {
	err := pgops.CheckExtraMigrationVersions(dir, names)
	if err == nil {
		return nil
	}
	if errors.Is(err, gitcheck.ErrDuplicateExtraMigrationVersion) {
		return err
	}
	if hasDuplicateExtraMigrationVersion(names) {
		return duplicateMigrationVersionError{err: err}
	}
	return err
}

func classifyMigrationVersionError(err error) error {
	if errors.Is(err, gitcheck.ErrDuplicateExtraMigrationVersion) {
		return deskkit.Conflict(err.Error(), err)
	}
	return deskkit.Problem(err.Error())
}

func hasDuplicateExtraMigrationVersion(names []string) bool {
	seen := make(map[int64]struct{}, len(names))
	for _, name := range names {
		if !strings.HasSuffix(name, ".sql") || strings.HasPrefix(name, "probe_") {
			continue
		}
		i := 0
		for i < len(name) && name[i] >= '0' && name[i] <= '9' {
			i++
		}
		if i == 0 || i == len(name) || (name[i] != '_' && name[i] != '.') {
			return false
		}
		version, err := strconv.ParseInt(name[:i], 10, 64)
		if err != nil || version <= 0 {
			return false
		}
		if _, exists := seen[version]; exists {
			return true
		}
		seen[version] = struct{}{}
	}
	return false
}
