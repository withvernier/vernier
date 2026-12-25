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

const (
	desk       = "vernier/internal/desk"
	humaModule = "github.com/danielgtaylor/huma/v2"
)

// humaAllowedFile reports whether a non-test Go file under internal/desk/ is an
// HTTP/API boundary file permitted to import github.com/danielgtaylor/huma/v2.
// Domain, store, and service packages must return structured deskkit.Error values instead.
func humaAllowedFile(relPath string) bool {
	dir := path.Dir(relPath)
	base := path.Base(relPath)
	if dir == "." || dir == "routes" || dir == "desktest/harness" {
		return true
	}
	if relPath == "deskkit/huma.go" {
		return true
	}
	// Pure domain/infrastructure packages must never import huma/v2.
	from := owner(dir)
	switch from {
	case "integrations", "knowledge", "merge", "onboarding", "runtime", "workspace",
		"orchestration/branches", "orchestration/coordination", "orchestration/intake",
		"orchestration/mail", "orchestration/reports", "orchestration/search":
	default:
		return false
	}
	if base == "api.go" || base == "routes.go" || strings.HasPrefix(base, "api_") || strings.HasSuffix(base, "_api.go") {
		return true
	}
	switch relPath {
	case "orchestration/branches/project_branch.go",
		"orchestration/coordination/autonomy_override.go",
		"orchestration/coordination/coordinator_intake.go",
		"orchestration/intake/ingest.go",
		"orchestration/mail/detail.go",
		"orchestration/reports/metrics.go":
		return true
	}
	return false
}

// Treat a subtree as one domain, including the two existing merge helpers.
// New subtrees are independent by default, so a new package cannot silently
// acquire the right to import all of its siblings.
func owner(rel string) string {
	name, rest, _ := strings.Cut(rel, "/")
	if (name == "core" || name == "orchestration") && rest != "" {
		domain, _, _ := strings.Cut(rest, "/")
		return name + "/" + domain
	}
	if name == "desktest" && (rest == "harness" || strings.HasPrefix(rest, "harness/")) {
		return "desktest/harness"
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
	if to == "desktest/harness" && from != to {
		return test && (from == "" || from == "transaction" || strings.HasPrefix(from, "orchestration/"))
	}
	if to == "desktest" && from != to {
		return test || from == "desktest/harness"
	}
	if from == "" || from == to {
		return true
	}
	if to == "" || to == "archtest" {
		return false
	}
	if from == "desktest/harness" {
		return foundation(to) || harnessImports[to]
	}
	// Generated SQL, path rules and shared contracts remain independent leaves.
	if from == "dbgen" || from == "riskpath" || from == "deskkit" {
		return false
	}
	// Application adapters compose named domains. No adapter can depend on
	// another adapter or on the HTTP host, even through platform-specific code.
	if (strings.HasPrefix(from, "orchestration/") || from == "transaction") && foundation(to) {
		return true
	}
	if strings.HasPrefix(from, "orchestration/") || from == "transaction" {
		if applicationImports[from][to] {
			return true
		}
		if test {
			return testHarnessImports(from, to)
		}
		return false
	}
	if to == "core/action" {
		return from == "core/revision" || from == "core/planning" || from == "core/review"
	}
	// Pure read-only state projections remain a leaf package (importing only foundation);
	// explicit Desk readers may consume projection without inverting C4 boundaries.
	if to == "projection" {
		return from == "integrations" || from == "observability"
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
		isTest := strings.HasSuffix(base, "_test.go")
		for _, imp := range file.Imports {
			target, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			if !isTest && (target == humaModule || strings.HasPrefix(target, humaModule+"/")) {
				if !humaAllowedFile(name) {
					t.Errorf("%s imports %q in non-HTTP domain file (return deskkit.Error instead)", files.Position(imp.Pos()), target)
				}
				continue
			}
			sub, nested := strings.CutPrefix(target, desk+"/")
			if !nested {
				if target != desk {
					continue
				}
				sub = ""
			}
			if !allowed(from, owner(sub), isTest) {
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
		{"orchestration/branches", "project", false, true},
		{"orchestration/coordination", "orchestration/integration", false, false},
		{"transaction", "orchestration/coordination", false, false},
		{"coord", "transaction", false, false},
		{"merge", "orchestration/integration", true, false},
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
		{"", "desktest/harness", false, false},
		{"", "desktest/harness", true, true},
		{"transaction", "desktest/harness", false, false},
		{"transaction", "desktest/harness", true, true},
		{"orchestration/mail", "desktest/harness", false, false},
		{"orchestration/mail", "desktest/harness", true, true},
		{"knowledge", "desktest/harness", true, false},
		{"desktest", "desktest/harness", true, false},
		{"desktest/harness", "", false, false},
		{"desktest/harness", "orchestration/mail", false, false},
		{"desktest/harness", "transaction", false, true},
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
		{"integrations", "projection", false, true},
		{"observability", "projection", false, true},
		{"orchestration/reports", "projection", false, true},
		{"transaction", "projection", false, true},
		{"projection", "dbgen", false, true},
		{"projection", "riskpath", false, true},
		{"projection", "transaction", false, false},
		{"projection", "integrations", false, false},
		{"coord", "projection", false, false},
		{"pgops", "projection", false, false},
		{"core/action", "projection", false, false},
	} {
		if got := allowed(owner(tc.from), owner(tc.to), tc.test); got != tc.want {
			t.Errorf("%q -> %q (test=%v): allowed=%v, want %v", tc.from, tc.to, tc.test, got, tc.want)
		}
	}
}

func TestHumaImportBoundaryRules(t *testing.T) {
	for _, tc := range []struct {
		file string
		want bool
	}{
		{"api.go", true},
		{"routes/registry.go", true},
		{"deskkit/huma.go", true},
		{"deskkit/errors.go", false},
		{"commands/commands.go", false},
		{"reviewpolicy/plan_diff.go", false},
		{"transaction/writecheck.go", false},
		{"transaction/hook_checks.go", false},
		{"orchestration/integration/merge.go", false},
		{"orchestration/search/service.go", false},
		{"orchestration/search/routes.go", true},
		{"integrations/api_pr.go", true},
		{"integrations/pr_publish.go", false},
		{"integrations/pr_review_sync.go", false},
		{"knowledge/api_claims.go", true},
		{"knowledge/document.go", false},
		{"knowledge/catalog.go", false},
		{"workspace/api.go", true},
		{"workspace/workspace.go", false},
		{"orchestration/coordination/autonomy.go", false},
		{"orchestration/coordination/api_coordinator.go", true},
		{"orchestration/coordination/live_diff.go", false},
		{"orchestration/coordination/api_live_diff.go", true},
		{"orchestration/reports/trace_import.go", false},
		{"orchestration/reports/api_trace_import.go", true},
	} {
		if got := humaAllowedFile(tc.file); got != tc.want {
			t.Errorf("humaAllowedFile(%q) = %v, want %v", tc.file, got, tc.want)
		}
	}
}

// Keep these edges explicit so adding a new dependency requires review.
var applicationImports = map[string]map[string]bool{
	"orchestration/branches":     {"project": true, "reviewpolicy": true},
	"orchestration/coordination": {"coord": true, "core/action": true, "knowledge": true, "locale": true, "merge": true, "observability": true, "onboarding": true, "reviewpolicy": true, "runtime": true, "transaction": true},
	"orchestration/delivery":     {"completion": true, "transaction": true},
	"orchestration/intake":       {"knowledge": true, "mail": true, "transaction": true},
	"orchestration/integration":  {"artifacts": true, "completion": true, "core/action": true, "knowledge": true, "merge": true, "project": true, "reviewpolicy": true, "runtime": true},
	"orchestration/mail":         {"core/action": true, "project": true, "reviewpolicy": true, "transaction": true},
	"orchestration/reports":      {"coord": true, "observability": true, "projection": true, "transaction": true},
	"orchestration/runners":      {"core/action": true, "core/planning": true, "runtime": true},
	"orchestration/search":       {"knowledge": true, "observability": true},
	"transaction":                {"artifacts": true, "coord": true, "core/action": true, "core/planning": true, "core/review": true, "knowledge": true, "mail": true, "merge": true, "projection": true, "reviewpolicy": true, "runtime": true},
}

// Explicit domain/infrastructure dependencies allowed for the test-only harness.
// Root desk and orchestration/* remain forbidden.
var harnessImports = map[string]bool{
	"auth":          true,
	"commands":      true,
	"coord":         true,
	"core/planning": true,
	"core/revision": true,
	"events":        true,
	"integrations":  true,
	"knowledge":     true,
	"project":       true,
	"projection":    true,
	"reviewpolicy":  true,
	"routes":        true,
	"transaction":   true,
}

// Application-layer tests may import only the narrow domain packages directly
// asserted by their test cases; shared HTTP/transaction wiring lives in desktest/harness.
func testHarnessImports(from, to string) bool {
	switch to {
	case "auth", "core/planning", "routes", "workspace":
		return from == "orchestration/coordination"
	case "commands":
		return from == "transaction" || from == "orchestration/integration"
	case "events":
		return from == "orchestration/coordination" || from == "orchestration/integration" || from == "orchestration/runners"
	case "integrations":
		return from == "orchestration/intake" || from == "orchestration/delivery"
	case "knowledge":
		return from == "orchestration/delivery"
	case "observability":
		return from == "orchestration/integration" || from == "orchestration/intake"
	case "transaction":
		return from == "orchestration/integration" || from == "orchestration/runners" || from == "orchestration/search"
	}
	return false
}
