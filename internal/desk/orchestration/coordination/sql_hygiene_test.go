package coordination_test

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
	fset := token.NewFileSet()
	var violations []string
	var checkedRoot, checkedDomain bool
	err := filepath.WalkDir(".", func(name string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case "dbgen", "desktest", "testdata", "ui":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		// The backup filter rewrites pg_dump schema text without executing it.
		if filepath.ToSlash(name) == "pgops/backup_ops.go" {
			return nil
		}
		if filepath.Dir(name) == "." {
			checkedRoot = true
		} else {
			checkedDomain = true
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
				violations = append(violations, filepath.ToSlash(pos.Filename)+":"+strconv.Itoa(pos.Line)+": "+snippet)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !checkedRoot || !checkedDomain {
		t.Fatal("SQL guard must inspect both the Desk root and its Go subpackages")
	}
	if len(violations) > 0 {
		t.Fatalf("inline SQL found in internal/desk (move to internal/desk/sql/queries/*.sql + make sqlc):\n%s", strings.Join(violations, "\n"))
	}
}
