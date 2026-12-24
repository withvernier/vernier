package coordination_test

import (
	"strings"
	"testing"

	"vernier/internal/openspec"
)

// TestNoInlineSQLInDeskGoFiles enforces that all database queries and DDL live
// in sqlc/embedded .sql files rather than inline Go string literals.
func TestNoInlineSQLInDeskGoFiles(t *testing.T) {
	repoRoot := findRepoRoot()
	if repoRoot == "" {
		t.Fatal("cannot locate repository root (go.mod)")
	}
	report, err := openspec.CheckDeskInlineSQL(repoRoot)
	if err != nil {
		t.Fatalf("CheckDeskInlineSQL: %v", err)
	}
	if !report.CheckedRoot || !report.CheckedSubpkg {
		t.Fatal("SQL guard must inspect both the Desk root and its Go subpackages")
	}
	if !report.OK {
		t.Fatalf("inline SQL found in internal/desk (move to internal/desk/sql/queries/*.sql + make sqlc):\n%s",
			strings.Join(openspec.FormatDeskInlineSQLViolations(report.Violations), "\n"))
	}
}
