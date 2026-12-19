// Package archtest checks the boundaries inside the Desk C4 component (ADR-0031).
package archtest

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"testing"
)

const desk = "vernier/internal/desk"

// Treat a subtree as one domain, including the two existing merge helpers.
// New subtrees are independent by default, so a new package cannot silently
// acquire the right to import all of its siblings.
func owner(rel string) string {
	name, rest, _ := strings.Cut(rel, "/")
	if name == "core" && rest != "" {
		domain, _, _ := strings.Cut(rest, "/")
		return "core/" + domain
	}
	switch name {
	case "mergepolicy", "mergediag":
		return "merge"
	}
	return name
}

func foundation(name string) bool {
	switch name {
	case "deskkit", "dbgen", "pgops", "riskpath":
		return true
	}
	return false
}

func allowed(from, to string, test bool) bool {
	if to == "desktest" && from != to {
		return test
	}
	if from == "" || from == to {
		return true
	}
	if to == "" || to == "archtest" {
		return false
	}
	// Generated SQL, path rules and shared contracts remain independent leaves.
	if from == "dbgen" || from == "riskpath" || from == "deskkit" {
		return false
	}
	if to == "core/action" {
		return from == "core/revision" || from == "core/planning" || from == "core/review"
	}
	if from == "core/action" || from == "core/planning" || from == "core/review" {
		return to == "deskkit"
	}
	return foundation(to)
}

// Parse imports rather than go list for the current host so platform-specific
// source and files behind build tags are checked on every CI runner.
func TestDeskImportBoundaries(t *testing.T) {
	tree := os.DirFS("..")
	files := token.NewFileSet()
	err := fs.WalkDir(tree, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		base := entry.Name()
		if entry.IsDir() {
			if name != "." && (base == "testdata" || base == "vendor" || strings.HasPrefix(base, ".") || strings.HasPrefix(base, "_")) {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(base, ".go") || strings.HasPrefix(base, ".") || strings.HasPrefix(base, "_") {
			return nil
		}
		data, err := fs.ReadFile(tree, name)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(files, name, data, parser.ImportsOnly)
		if err != nil {
			return err
		}
		dir := path.Dir(name)
		from := owner(dir)
		if dir == "." {
			from = ""
		}
		for _, imp := range file.Imports {
			target, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			sub, nested := strings.CutPrefix(target, desk+"/")
			if !nested {
				if target != desk {
					continue
				}
				sub = ""
			}
			if !allowed(from, owner(sub), strings.HasSuffix(base, "_test.go")) {
				t.Errorf("%s imports %q across a Desk package boundary (ADR-0031)", files.Position(imp.Pos()), target)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestImportRules(t *testing.T) {
	for _, tc := range []struct {
		from, to   string
		test, want bool
	}{
		{"", "onboarding", false, true},
		{"onboarding", "", false, false},
		{"onboarding", "deskkit", false, true},
		{"coord/chief", "coord/policy", false, true},
		{"coord/chief", "merge", false, false},
		{"merge", "mergediag", false, true},
		{"knowledge", "mergepolicy", false, false},
		{"knowledge", "dbgen/metricsdb", false, true},
		{"dbgen", "deskkit", false, false},
		{"deskkit", "pgops", false, false},
		{"deskkit", "onboarding", false, false},
		{"desktest", "", false, false},
		{"desktest", "pgops", false, true},
		{"", "desktest", false, false},
		{"knowledge", "desktest", true, true},
		{"onboarding", "coord", true, false},
		{"new-domain", "onboarding", false, false},
		{"core/action", "dbgen", false, false},
		{"core/review", "dbgen", false, false},
		{"core/review", "core/action", false, true},
		{"core/revision", "core/action", false, true},
		{"core/planning", "core/action", false, true},
		{"core/planning", "core/revision", false, false},
		{"core/revision", "core/planning", false, false},
		{"coord", "core/action", false, false},
	} {
		if got := allowed(owner(tc.from), owner(tc.to), tc.test); got != tc.want {
			t.Errorf("%q -> %q (test=%v): allowed=%v, want %v", tc.from, tc.to, tc.test, got, tc.want)
		}
	}
}
