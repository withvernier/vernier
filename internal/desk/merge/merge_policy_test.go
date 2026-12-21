package merge_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/merge"
	"vernier/internal/gitcheck"
)

func isolateMergeHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VRN_MERGE_CHECKS", "")
	if err := os.Unsetenv("VRN_MERGE_CHECKS"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".vernier", "merge-checks")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestProjectCheckPersistence(t *testing.T) {
	dir := isolateMergeHome(t)
	repo := gitcheck.Repository{Key: "local-" + strings.Repeat("a", 64), Path: t.TempDir()}
	p := filepath.Join(dir, repo.Key+".json")
	if err := os.WriteFile(p, []byte(`{"*":"git status"}`), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		got, err := merge.ApprovedChecks(repo)
		if err != nil || got["*"].Command != "git status" {
			t.Fatal(got, err)
		}
		delete(got, "*")
	}
	other := repo
	other.Key = "local-" + strings.Repeat("b", 64)
	if got, err := merge.ApprovedChecks(other); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	if err := os.WriteFile(p, []byte(`{"*":"git diff"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := merge.ApprovedChecks(repo); err != nil || got["*"].Command != "git diff" {
		t.Fatal(got, err)
	}
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"git diff --check"}`)
	if got, err := merge.ApprovedChecks(repo); err != nil || got["*"].Command != "git diff --check" {
		t.Fatal(got, err)
	}
	t.Setenv("VRN_MERGE_CHECKS", "")
	if _, err := merge.ApprovedChecks(repo); err == nil {
		t.Fatal("invalid override ignored")
	}
}

func TestRejectUnsafeProjectChecks(t *testing.T) {
	dir := isolateMergeHome(t)
	repo := gitcheck.Repository{Key: "local-" + strings.Repeat("f", 64), Path: t.TempDir()}
	p := filepath.Join(dir, repo.Key+".json")
	file := filepath.Join(repo.Path, "checks.json")
	if err := os.WriteFile(file, []byte(`{"*":"untrusted"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, p); err != nil {
		t.Fatal(err)
	}
	reject := func() {
		t.Helper()
		if got, err := merge.ApprovedChecks(repo); err == nil || len(got) != 0 || strings.Contains(err.Error(), "untrusted") {
			t.Fatal(got, err)
		}
	}
	reject()
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(file, p); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"*":"untrusted"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0644); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.Chmod(p, 0600); err != nil {
		t.Fatal(err)
	}
	repo.Path = filepath.Dir(dir)
	reject()
}

func TestDerivedArtifactsPolicyValidation(t *testing.T) {
	dir := isolateMergeHome(t)
	repo := gitcheck.Repository{Key: "local-" + strings.Repeat("c", 64), Path: t.TempDir()}
	p := filepath.Join(dir, repo.Key+".json")

	validJSON := `{
		"*": {"command": "go test ./...", "accept_verified_scenarios": true},
		"derived_artifacts": [
			{
				"triggers": ["web/src/", "web/package.json"],
				"outputs": ["internal/desk/ui/"],
				"command": "make web-build"
			}
		]
	}`
	if err := os.WriteFile(p, []byte(validJSON), 0600); err != nil {
		t.Fatal(err)
	}
	checks, err := merge.ApprovedChecks(repo)
	if err != nil || checks["*"].Command != "go test ./..." || !checks["*"].AcceptVerified {
		t.Fatalf("approvedMergeChecks failed with derived_artifacts: %+v, err=%v", checks, err)
	}
	if _, exists := checks["derived_artifacts"]; exists {
		t.Fatal("derived_artifacts must not leak into merge check map")
	}
	rules, err := merge.ApprovedDerivedArtifactRules(repo)
	if err != nil || len(rules) != 1 {
		t.Fatalf("approvedDerivedArtifactRules failed: %+v, err=%v", rules, err)
	}
	if !slices.Equal(rules[0].Triggers, []string{"web/package.json", "web/src/"}) ||
		!slices.Equal(rules[0].Outputs, []string{"internal/desk/ui/"}) ||
		rules[0].Command != "make web-build" {
		t.Fatalf("unexpected normalized derived rule: %+v", rules[0])
	}

	// Reject insecure permissions (0644) for derived_artifacts too.
	if err := os.Chmod(p, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := merge.ApprovedDerivedArtifactRules(repo); err == nil {
		t.Fatal("expected 0644 policy with derived_artifacts to be rejected")
	}
	if err := os.Chmod(p, 0600); err != nil {
		t.Fatal(err)
	}

	// Fail-closed validation on invalid derived_artifacts rules.
	badConfigs := []string{
		`{"*":"true","derived_artifacts":null}`,
		`{"*":"true","derived_artifacts":{}}`,
		`{"derived_artifacts":[]}`,
		`{"*":"true","derived_artifacts":[{"triggers":["web/src/"],"outputs":["internal/desk/ui/"],"command":"   "}]}`,
		`{"*":"true","derived_artifacts":[{"triggers":[],"outputs":["internal/desk/ui/"],"command":"make web-build"}]}`,
		`{"*":"true","derived_artifacts":[{"triggers":["web/src/"],"outputs":[],"command":"make web-build"}]}`,
		`{"*":"true","derived_artifacts":[{"triggers":["../escape"],"outputs":["internal/desk/ui/"],"command":"make web-build"}]}`,
		`{"*":"true","derived_artifacts":[{"triggers":["web/src/"],"outputs":[".git/hooks"],"command":"make web-build"}]}`,
		`{"*":"true","derived_artifacts":[{"triggers":["web/src/*.ts"],"outputs":["internal/desk/ui/"],"command":"make web-build"}]}`,
		`{"*":"true","derived_artifacts":[{"triggers":["web/src/"],"outputs":["internal/desk/ui/\u0000x"],"command":"make web-build"}]}`,
		`{"*":"true","derived_artifacts":[{"triggers":["web/src/"],"outputs":["internal/desk/ui/"],"command":"echo \u0000"}]}`,
		`{"*":"true","derived_artifacts":[{"triggers":["web/src/"],"outputs":["internal/desk/ui/"],"command":"make","extra":1}]}`,
	}
	for _, raw := range badConfigs {
		if err := os.WriteFile(p, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := merge.ApprovedDerivedArtifactRules(repo); err == nil {
			t.Errorf("accepted invalid derived_artifacts config: %s", raw)
		}
		if _, err := merge.ApprovedChecks(repo); err == nil {
			t.Errorf("approvedMergeChecks accepted invalid derived_artifacts config: %s", raw)
		}
	}
}

func TestPathsScopedPolicyAndFiltering(t *testing.T) {
	dir := isolateMergeHome(t)
	repo := gitcheck.Repository{Key: "local-" + strings.Repeat("d", 64), Path: t.TempDir()}
	p := filepath.Join(dir, repo.Key+".json")

	validJSON := `{
		"*": "go test ./internal/desk/merge",
		"web": {"command": "bun --cwd web test", "paths": ["web/", "./web/package.json"]},
		"sql": {"command": "make sqlc-check", "paths": ["**/*.sql", "Makefile"]}
	}`
	if err := os.WriteFile(p, []byte(validJSON), 0600); err != nil {
		t.Fatal(err)
	}
	checks, err := merge.ApprovedChecks(repo)
	if err != nil {
		t.Fatalf("ApprovedChecks failed: %v", err)
	}
	if !slices.Equal(merge.PathScopedCheckNames(checks), []string{"sql", "web"}) {
		t.Fatalf("PathScopedCheckNames = %v, want [sql web]", merge.PathScopedCheckNames(checks))
	}
	candidates := []string{"*", "sql", "web"}
	if !merge.HasPathScopedChecks(checks, candidates) {
		t.Fatal("expected HasPathScopedChecks=true")
	}

	// Docs-only diff skips both paths-scoped checks while keeping unconditional "*".
	selected, skipped := merge.FilterChecksByPaths(checks, candidates, []string{"docs/guide.md"})
	if !slices.Equal(selected, []string{"*"}) || !slices.Equal(skipped, []string{"sql", "web"}) {
		t.Fatalf("docs diff: selected=%v skipped=%v", selected, skipped)
	}

	// Web diff selects "*" and "web", skipping "sql".
	selected, skipped = merge.FilterChecksByPaths(checks, candidates, []string{"web/src/App.tsx"})
	if !slices.Equal(selected, []string{"*", "web"}) || !slices.Equal(skipped, []string{"sql"}) {
		t.Fatalf("web diff: selected=%v skipped=%v", selected, skipped)
	}

	// SQL glob and exact Makefile match select "sql".
	selected, skipped = merge.FilterChecksByPaths(checks, candidates, []string{"internal/desk/sql/migrations/001.sql"})
	if !slices.Equal(selected, []string{"*", "sql"}) || !slices.Equal(skipped, []string{"web"}) {
		t.Fatalf("sql diff: selected=%v skipped=%v", selected, skipped)
	}

	// Fail-closed: empty or nil changedFiles runs every check.
	for _, empty := range [][]string{nil, {}} {
		selected, skipped = merge.FilterChecksByPaths(checks, candidates, empty)
		if !slices.Equal(selected, []string{"*", "sql", "web"}) || len(skipped) != 0 {
			t.Fatalf("empty changedFiles (%v): selected=%v skipped=%v", empty, selected, skipped)
		}
	}

	// Invalid paths configs fail closed.
	for _, raw := range []string{
		`{"web":{"command":"bun test","paths":[]}}`,
		`{"web":{"command":"bun test","paths":["/etc/passwd"]}}`,
		`{"web":{"command":"bun test","paths":["../web/"]}}`,
		`{"web":{"command":"bun test","paths":[""]}}`,
	} {
		if err := os.WriteFile(p, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := merge.ApprovedChecks(repo); err == nil {
			t.Errorf("ApprovedChecks accepted invalid paths config: %s", raw)
		}
	}
}
