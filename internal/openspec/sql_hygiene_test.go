package openspec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestCheckDeskInlineSQLFSDetectsRootAndSubpkg(t *testing.T) {
	fsys := fstest.MapFS{
		"internal/desk/api.go": &fstest.MapFile{
			Data: []byte("package desk\n\nconst q = `SELECT id FROM tasks WHERE id = $1`\n"),
		},
		"internal/desk/knowledge/store.go": &fstest.MapFile{
			Data: []byte("package knowledge\n\nfunc run() string {\n\treturn \"INSERT INTO docs (id) VALUES ($1)\"\n}\n"),
		},
		"internal/desk/pgops/clean.go": &fstest.MapFile{
			Data: []byte("package pgops\n\nconst msg = \"select a mode\"\nconst short = \"SELECT 1\"\n"),
		},
		"internal/openspec/other.go": &fstest.MapFile{
			Data: []byte("package openspec\n\nconst ignored = \"SELECT id FROM outside_desk\"\n"),
		},
	}

	rep, err := CheckDeskInlineSQLFS(fsys)
	if err != nil {
		t.Fatalf("CheckDeskInlineSQLFS: %v", err)
	}
	if rep.OK {
		t.Fatalf("expected OK=false when inline SQL exists, got %+v", rep)
	}
	if !rep.CheckedRoot || !rep.CheckedSubpkg {
		t.Fatalf("expected CheckedRoot=true and CheckedSubpkg=true, got root=%v subpkg=%v", rep.CheckedRoot, rep.CheckedSubpkg)
	}
	if rep.FilesChecked != 3 {
		t.Fatalf("expected FilesChecked=3, got %d", rep.FilesChecked)
	}
	// Note: "select a mode" is >= 12 chars and matches `select\s+` just like TestNoInlineSQLInDeskGoFiles.
	// Let's verify exact files and lines detected.
	if len(rep.Violations) != 3 {
		t.Fatalf("expected 3 violations, got %d: %+v", len(rep.Violations), rep.Violations)
	}
	if rep.Violations[0].File != "internal/desk/api.go" || rep.Violations[0].Line != 3 {
		t.Fatalf("unexpected violation[0]: %+v", rep.Violations[0])
	}
	if rep.Violations[1].File != "internal/desk/knowledge/store.go" || rep.Violations[1].Line != 4 {
		t.Fatalf("unexpected violation[1]: %+v", rep.Violations[1])
	}
	if rep.Violations[2].File != "internal/desk/pgops/clean.go" || rep.Violations[2].Line != 3 {
		t.Fatalf("unexpected violation[2]: %+v", rep.Violations[2])
	}
	if rep.Remediation == nil || rep.Remediation.RuleID != RuleDeskInlineSQL {
		t.Fatalf("expected remediation with rule %q, got %+v", RuleDeskInlineSQL, rep.Remediation)
	}
}

func TestCheckDeskInlineSQLFSExclusions(t *testing.T) {
	sqlSrc := []byte("package p\n\nconst q = `DELETE FROM tasks WHERE id = $1`\n")
	fsys := fstest.MapFS{
		"internal/desk/clean.go":                     &fstest.MapFile{Data: []byte("package desk\n\nconst ok = \"hello world\"\n")},
		"internal/desk/subpkg/clean.go":              &fstest.MapFile{Data: []byte("package subpkg\n\nconst ok = \"no sql here\"\n")},
		"internal/desk/dbgen/queries.sql.go":         &fstest.MapFile{Data: sqlSrc},
		"internal/desk/desktest/fixture.go":          &fstest.MapFile{Data: sqlSrc},
		"internal/desk/testdata/sample.go":           &fstest.MapFile{Data: sqlSrc},
		"internal/desk/subpkg/testdata/nested.go":    &fstest.MapFile{Data: sqlSrc},
		"internal/desk/ui/embed.go":                  &fstest.MapFile{Data: sqlSrc},
		"internal/desk/pgops/backup_ops.go":          &fstest.MapFile{Data: sqlSrc},
		"internal/desk/api_test.go":                  &fstest.MapFile{Data: sqlSrc},
		"internal/desk/knowledge/store_test.go":      &fstest.MapFile{Data: sqlSrc},
		"internal/desk/sql/queries/tasks.sql":        &fstest.MapFile{Data: []byte("SELECT * FROM tasks;\n")},
	}

	rep, err := CheckDeskInlineSQLFS(fsys)
	if err != nil {
		t.Fatalf("CheckDeskInlineSQLFS: %v", err)
	}
	if !rep.OK || len(rep.Violations) != 0 {
		t.Fatalf("expected clean report for excluded paths, got %+v", rep)
	}
	if rep.FilesChecked != 2 {
		t.Fatalf("expected only 2 non-excluded Go files checked, got %d", rep.FilesChecked)
	}
	if !rep.CheckedRoot || !rep.CheckedSubpkg {
		t.Fatalf("expected both root and subpkg checked, got root=%v subpkg=%v", rep.CheckedRoot, rep.CheckedSubpkg)
	}
}

func TestCheckDeskInlineSQLFSAllSQLStatementsAndUTF8Truncation(t *testing.T) {
	longUTF8 := "SELECT id, title FROM tasks WHERE title = '" + strings.Repeat("Привет", 20) + "'"
	fsys := fstest.MapFS{
		"internal/desk/sub/stmts.go": &fstest.MapFile{
			Data: []byte("package sub\n\nvar (\n" +
				"\ta = `WITH cte AS (SELECT 1) SELECT * FROM cte`\n" +
				"\tb = `UPDATE tasks SET status = 'done'`\n" +
				"\tc = `DELETE FROM runs WHERE id = $1`\n" +
				"\td = `CREATE TABLE foo (id int)`\n" +
				"\te = `CREATE UNIQUE INDEX idx_foo ON foo(id)`\n" +
				"\tf = `ALTER TABLE foo ADD COLUMN bar text`\n" +
				"\tg = `" + longUTF8 + "`\n" +
				")\n"),
		},
	}

	rep, err := CheckDeskInlineSQLFS(fsys)
	if err != nil {
		t.Fatalf("CheckDeskInlineSQLFS: %v", err)
	}
	if rep.OK || len(rep.Violations) != 7 {
		t.Fatalf("expected 7 violations, got ok=%v count=%d: %+v", rep.OK, len(rep.Violations), rep.Violations)
	}
	last := rep.Violations[len(rep.Violations)-1]
	if !strings.HasSuffix(last.Snippet, "...") {
		t.Fatalf("expected truncated snippet with ellipsis, got %q", last.Snippet)
	}
	if len([]rune(strings.TrimSuffix(last.Snippet, "..."))) != inlineSQLMaxRunes {
		t.Fatalf("expected %d runes before ellipsis, got %d", inlineSQLMaxRunes, len([]rune(strings.TrimSuffix(last.Snippet, "..."))))
	}
}

func TestCheckDeskInlineSQLFSMissingDeskDir(t *testing.T) {
	rep, err := CheckDeskInlineSQLFS(fstest.MapFS{
		"internal/other/main.go": &fstest.MapFile{Data: []byte("package other\n")},
	})
	if err != nil {
		t.Fatalf("CheckDeskInlineSQLFS: %v", err)
	}
	if !rep.OK || rep.FilesChecked != 0 || len(rep.Violations) != 0 {
		t.Fatalf("expected empty OK report when internal/desk is absent, got %+v", rep)
	}
}

func TestCheckDeskInlineSQLOnDisk(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "internal", "desk", "projection")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "query.go"), []byte("package projection\n\nconst q = `SELECT id FROM events`\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := CheckDeskInlineSQL(dir)
	if err != nil {
		t.Fatalf("CheckDeskInlineSQL: %v", err)
	}
	if rep.OK || len(rep.Violations) != 1 {
		t.Fatalf("expected 1 violation, got %+v", rep)
	}
	formatted := FormatDeskInlineSQLViolations(rep.Violations)
	if len(formatted) != 1 || formatted[0] != "internal/desk/projection/query.go:3: SELECT id FROM events" {
		t.Fatalf("unexpected formatted violations: %v", formatted)
	}
}

func TestCompareDeskInlineSQLFSRatchet(t *testing.T) {
	baseFS := fstest.MapFS{
		"internal/desk/legacy/store.go": &fstest.MapFile{
			Data: []byte("package legacy\n\nconst q1 = `SELECT id FROM tasks WHERE id = $1`\nconst q2 = `DELETE FROM runs WHERE id = $1`\n"),
		},
	}

	t.Run("unchanged and line-shifted baseline passes", func(t *testing.T) {
		headFS := fstest.MapFS{
			"internal/desk/legacy/store.go": &fstest.MapFile{
				Data: []byte("package legacy\n\n// comment shifts line numbers\n// without adding new SQL\nconst q1 = `SELECT id FROM tasks WHERE id = $1`\nconst q2 = `DELETE FROM runs WHERE id = $1`\n"),
			},
		}
		rep, err := CompareDeskInlineSQLFS(baseFS, headFS)
		if err != nil {
			t.Fatalf("CompareDeskInlineSQLFS: %v", err)
		}
		if !rep.OK {
			t.Fatalf("expected ratchet PASS on shifted baseline, got %+v", rep)
		}
		if rep.NewCount != 0 || rep.BaselineCount != 2 || rep.ResolvedCount != 0 {
			t.Fatalf("unexpected counts: new=%d baseline=%d resolved=%d", rep.NewCount, rep.BaselineCount, rep.ResolvedCount)
		}
		if len(rep.BaselineViolations) != 2 || rep.BaselineViolations[0].Status != "existing" {
			t.Fatalf("unexpected baseline violations: %+v", rep.BaselineViolations)
		}
	})

	t.Run("removed baseline violation passes with resolved count", func(t *testing.T) {
		headFS := fstest.MapFS{
			"internal/desk/legacy/store.go": &fstest.MapFile{
				Data: []byte("package legacy\n\nconst q1 = `SELECT id FROM tasks WHERE id = $1`\n"),
			},
		}
		rep, err := CompareDeskInlineSQLFS(baseFS, headFS)
		if err != nil {
			t.Fatalf("CompareDeskInlineSQLFS: %v", err)
		}
		if !rep.OK || rep.BaselineCount != 1 || rep.ResolvedCount != 1 {
			t.Fatalf("expected PASS with baseline=1 resolved=1, got %+v", rep)
		}
	})

	t.Run("new inline SQL in subpkg fails ratchet", func(t *testing.T) {
		headFS := fstest.MapFS{
			"internal/desk/legacy/store.go": &fstest.MapFile{
				Data: []byte("package legacy\n\nconst q1 = `SELECT id FROM tasks WHERE id = $1`\nconst q2 = `DELETE FROM runs WHERE id = $1`\n"),
			},
			"internal/desk/integrations/sync.go": &fstest.MapFile{
				Data: []byte("package integrations\n\nconst bad = `UPDATE tasks SET state = 'done'`\n"),
			},
		}
		rep, err := CompareDeskInlineSQLFS(baseFS, headFS)
		if err != nil {
			t.Fatalf("CompareDeskInlineSQLFS: %v", err)
		}
		if rep.OK {
			t.Fatalf("expected ratchet FAIL for new subpkg inline SQL, got %+v", rep)
		}
		if rep.NewCount != 1 || rep.BaselineCount != 2 || len(rep.Violations) != 1 {
			t.Fatalf("unexpected counts/violations: %+v", rep)
		}
		if rep.Violations[0].File != "internal/desk/integrations/sync.go" || rep.Violations[0].Status != "new" {
			t.Fatalf("unexpected new violation: %+v", rep.Violations[0])
		}
		if rep.Remediation == nil || rep.Remediation.RuleID != RuleDeskInlineSQL {
			t.Fatalf("expected remediation, got %+v", rep.Remediation)
		}
	})

	t.Run("duplicate of existing SQL in same file fails ratchet", func(t *testing.T) {
		headFS := fstest.MapFS{
			"internal/desk/legacy/store.go": &fstest.MapFile{
				Data: []byte("package legacy\n\nconst q1 = `SELECT id FROM tasks WHERE id = $1`\nconst q1Dup = `SELECT id FROM tasks WHERE id = $1`\nconst q2 = `DELETE FROM runs WHERE id = $1`\n"),
			},
		}
		rep, err := CompareDeskInlineSQLFS(baseFS, headFS)
		if err != nil {
			t.Fatalf("CompareDeskInlineSQLFS: %v", err)
		}
		if rep.OK || rep.NewCount != 1 || rep.BaselineCount != 2 {
			t.Fatalf("expected duplicate SQL to fail ratchet (new=1, baseline=2), got %+v", rep)
		}
	})

	t.Run("nil base enforces strict check", func(t *testing.T) {
		rep, err := CompareDeskInlineSQLFS(nil, baseFS)
		if err != nil {
			t.Fatalf("CompareDeskInlineSQLFS: %v", err)
		}
		if rep.OK || len(rep.Violations) != 2 {
			t.Fatalf("expected strict failure with 2 violations when baseFS is nil, got %+v", rep)
		}
	})
}

func TestIsDeskInlineSQLCheckedPath(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"internal/desk/api.go", true},
		{"internal/desk/knowledge/store.go", true},
		{"./internal/desk/pgops/other.go", true},
		{"internal/desk/pgops/backup_ops.go", false},
		{"internal/desk/dbgen/ops.sql.go", false},
		{"internal/desk/desktest/harness.go", false},
		{"internal/desk/testdata/x.go", false},
		{"internal/desk/knowledge/testdata/x.go", false},
		{"internal/desk/ui/assets.go", false},
		{"internal/desk/api_test.go", false},
		{"internal/desk/knowledge/store_test.go", false},
		{"internal/desk/sql/queries/ops.sql", false},
		{"internal/openspec/sql_hygiene.go", false},
	}
	for _, tc := range cases {
		if got := IsDeskInlineSQLCheckedPath(tc.path); got != tc.want {
			t.Errorf("IsDeskInlineSQLCheckedPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}
