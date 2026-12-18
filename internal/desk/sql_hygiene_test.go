package desk

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var inlineSQLPattern = regexp.MustCompile(`(?i)^\s*(?:with\s+[a-z_][a-z0-9_]*\s+as\s*\(|select\s+|insert\s+into\s+|update\s+[a-z_][a-z0-9_.]*\s+set\s+|delete\s+from\s+|create\s+(?:table|index|unique\s+index|view|trigger|function|or\s+replace)\s+|alter\s+table\s+)`)

// TestNoInlineSQLInDeskGoFiles enforces that all database queries and DDL live
// in sqlc/embedded .sql files rather than inline Go string literals.
func TestNoInlineSQLInDeskGoFiles(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read internal/desk: %v", err)
	}
	fset := token.NewFileSet()
	var violations []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		// backup_ops.go rewrites pg_dump schema text (not DB query execution).
		if name == "backup_ops.go" {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			trimmed := strings.TrimSpace(val)
			if len(trimmed) < 12 {
				return true
			}
			if inlineSQLPattern.MatchString(trimmed) {
				pos := fset.Position(lit.Pos())
				snippet := trimmed
				if len(snippet) > 80 {
					snippet = snippet[:80] + "..."
				}
				violations = append(violations, filepath.Base(pos.Filename)+":"+strconv.Itoa(pos.Line)+": "+snippet)
			}
			return true
		})
	}
	if len(violations) > 0 {
		t.Fatalf("inline SQL found in internal/desk/*.go (move to internal/desk/sql/queries/*.sql + make sqlc):\n%s", strings.Join(violations, "\n"))
	}
}
