package gitcheck_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"vernier/internal/gitcheck"
)

const testExtraMigrationDir = "internal/desk/sql/migrations/extra/"

func TestDuplicateExtraMigrationsPaths(t *testing.T) {
	dir := testExtraMigrationDir
	paths := []string{
		dir + "7_third.sql",
		dir + "007_second.sql",
		dir + "007.sql",
		dir + "007.sql",
		dir + "2_second.sql",
		dir + "002_first.sql",
		dir + "009_only.sql",
		dir + "009_only.sql",
		dir + "009_other.SQL",
		dir + "009bad.sql",
		dir + "+009_invalid.sql",
		dir + "nested/009_other.sql",
		dir + "000_first.sql",
		dir + "0_second.sql",
		dir + "9223372036854775808_first.sql",
		dir + "9223372036854775808_second.sql",
		dir + "probe_009.sql",
		"internal/desk/sql/migrations/009_outside.sql",
		"internal/desk/sql/migrations/extra_other/009_outside.sql",
	}
	want := map[int64][]string{
		2: {dir + "002_first.sql", dir + "2_second.sql"},
		7: {dir + "007.sql", dir + "007_second.sql", dir + "7_third.sql"},
	}
	if got := gitcheck.FindDuplicateMigrationVersions(paths); !reflect.DeepEqual(got, want) {
		t.Errorf("FindDuplicateMigrationVersions() = %v, want %v", got, want)
	}
}

func TestDuplicateExtraMigrations(t *testing.T) {
	ctx := t.Context()
	repo := initTestRepo(t, "main", true)
	dir := testExtraMigrationDir
	writeMigration := func(path string) {
		t.Helper()
		fullPath := filepath.Join(repo, path)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte("SELECT 1;\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := gitcheck.CheckDuplicateExtraMigrations(ctx, repo, "HEAD"); err != nil {
		t.Fatalf("tree without extra migrations: %v", err)
	}
	for _, path := range []string{
		dir + "002_first.sql",
		dir + "010_first.sql",
		dir + "010_dir.sql/asset.txt",
		dir + "nested/002_ignored.sql",
		"internal/desk/sql/migrations/002_outside.sql",
	} {
		writeMigration(path)
	}
	runTestGit(t, repo, "add", ".")
	runTestGit(t, repo, "commit", "-m", "add unique migrations")
	conflictingPaths := []string{dir + "2_second file.sql", dir + "10_second\tfile.sql"}
	for _, path := range conflictingPaths {
		writeMigration(path)
	}
	runTestGit(t, repo, "add", ".")
	if err := gitcheck.CheckDuplicateExtraMigrations(ctx, repo, "HEAD"); err != nil {
		t.Fatalf("HEAD with unique migrations and staged duplicates: %v", err)
	}
	tree := runTestGit(t, repo, "write-tree")
	err := gitcheck.CheckDuplicateExtraMigrations(ctx, repo, tree)
	want := "duplicate extra migration versions in Git tree \"" + tree + "\":\n" +
		"  version 2: [\"" + dir + "002_first.sql\" \"" + dir + "2_second file.sql\"]\n" +
		"  version 10: [\"" + dir + "010_first.sql\" \"" + dir + "10_second\\tfile.sql\"]"
	if err == nil || err.Error() != want {
		t.Fatalf("CheckDuplicateExtraMigrations() = %v, want %s", err, want)
	}
}

func TestDuplicateExtraMigrationsInvalidTree(t *testing.T) {
	repo := initTestRepo(t, "main", true)
	for _, treeish := range []string{"missing-tree", "--help", ""} {
		err := gitcheck.CheckDuplicateExtraMigrations(t.Context(), repo, treeish)
		if err == nil || !strings.Contains(err.Error(), "resolve Git tree") {
			t.Errorf("CheckDuplicateExtraMigrations(%q) = %v, want tree resolution error", treeish, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := gitcheck.CheckDuplicateExtraMigrations(ctx, repo, "HEAD"); !errors.Is(err, context.Canceled) {
		t.Errorf("CheckDuplicateExtraMigrations() = %v, want context.Canceled", err)
	}
}
