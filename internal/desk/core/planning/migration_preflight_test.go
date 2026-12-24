package planning

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/core/action"
	"vernier/internal/gitcheck/gitcmd"
)

func TestMigrationPreflightTargetBranch(t *testing.T) {
	dir := t.TempDir()
	repo := gitcmd.Repo{Path: dir}
	git := func(args ...string) {
		t.Helper()
		if _, err := repo.Run(t.Context(), args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	writeMigration := func(name string) {
		t.Helper()
		file := filepath.Join(dir, extraMigrationDir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("SELECT 1;\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	git("init", "--template=", "-b", "main")
	writeMigration("027_existing.sql")
	git("add", "--", extraMigrationDir)
	git("commit", "-m", "Add main migration")
	git("switch", "-c", "feature")
	writeMigration("028_feature.sql")
	git("add", "--", extraMigrationDir)
	git("commit", "-m", "Add feature migration")
	writeMigration("029_untracked.sql")
	rows := []action.Criteria{
		{Paths: []string{
			extraMigrationDir + "027_existing.sql",
			extraMigrationDir + "28_next.sql",
			extraMigrationDir + "29_next.sql",
		}},
		{Paths: []string{"./" + extraMigrationDir + "27.new.sql", extraMigrationDir + "27.new.sql"}},
	}

	for _, branch := range []string{"main", ""} {
		warnings := MigrationPreflightWarnings(t.Context(), dir, branch, rows, nil)
		if len(warnings) != 1 {
			t.Fatalf("branch %q: got warnings %+v, want one", branch, warnings)
		}
		warning := warnings[0]
		if warning.Code != "duplicate_migration_version" || warning.Part != "R2" || warning.Path != extraMigrationDir+"27.new.sql" {
			t.Fatalf("branch %q: unexpected warning %+v", branch, warning)
		}
		if !strings.Contains(warning.Message, "27") || !strings.Contains(warning.Message, "main") ||
			!strings.Contains(warning.Message, "027_existing.sql") || warning.Suggestion == "" {
			t.Errorf("branch %q: warning does not identify the conflict and remedy: %+v", branch, warning)
		}
	}
}

func TestMigrationPreflightReservations(t *testing.T) {
	planned := extraMigrationDir + "0027_new.sql"
	existing := extraMigrationDir + "27_reserved.sql"
	peers := []MigrationReservation{
		{Label: "VRN-42:R2", Paths: []string{existing, existing}},
		{Label: "VRN-18:R1", Paths: []string{planned, extraMigrationDir + "28_folder/"}},
	}
	rows := []action.Criteria{{Paths: []string{
		planned,
		extraMigrationDir + "28_new.sql",
		extraMigrationDir + "27_nested/27_new.sql",
		extraMigrationDir + "27_invalid.txt",
		extraMigrationDir + "27bad.sql",
		extraMigrationDir + "27_dir.sql/",
		extraMigrationDir + "9223372036854775808_bad.sql",
		"internal/desk/sql/migrations/27_elsewhere.sql",
	}}}

	// Peer conflicts remain available even if the target Git branch is unavailable.
	warnings := MigrationPreflightWarnings(t.Context(), t.TempDir(), "main", rows, peers)
	if len(warnings) != 1 {
		t.Fatalf("got warnings %+v, want one", warnings)
	}
	warning := warnings[0]
	want := []string{"VRN-18:R1 (" + planned + ")", "VRN-42:R2 (" + existing + ")"}
	if warning.Path != planned || warning.Part != "R1" || !slices.Equal(warning.Overlaps, want) {
		t.Fatalf("unexpected warning %+v, want overlaps %v", warning, want)
	}
	if !IsInformationalWarning(warning.Code) || CountBlockingWarnings(warnings) != 0 {
		t.Fatalf("warning should be advisory: %+v", warning)
	}
}
