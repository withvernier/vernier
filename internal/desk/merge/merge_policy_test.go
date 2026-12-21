package merge_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/desktest"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/mergepolicy"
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

func TestHoldoutAndCanaryAlwaysRunFiltering(t *testing.T) {
	checks := map[string]mergepolicy.Check{
		"*": {Command: "go test ./internal/desk/merge"},
		"web": {
			Command: "bun --cwd web test",
			Paths:   []string{"web/"},
		},
		"holdout-auth": {
			Command:        "go test ./internal/auth -run TestHoldout",
			Paths:          []string{"internal/auth/"},
			Holdout:        true,
			ProtectedPaths: []string{"tests/holdout/"},
		},
		"canary-api": {
			Command:        "go test ./internal/api -run TestCanary",
			Paths:          []string{"internal/api/"},
			Canary:         true,
			ProtectedPaths: []string{"tests/canary/**/*.go"},
		},
	}

	// Even when candidates omit holdout/canary checks and changedFiles don't match their Paths,
	// holdout and canary checks are deterministically included in selected and never skipped.
	selected, skipped := merge.FilterChecksByPaths(checks, []string{"*", "web"}, []string{"docs/guide.md"})
	if !slices.Equal(selected, []string{"*", "canary-api", "holdout-auth"}) || !slices.Equal(skipped, []string{"web"}) {
		t.Fatalf("omitted holdout/canary: selected=%v skipped=%v", selected, skipped)
	}

	// Duplicate candidates containing holdout/canary checks stay deduplicated and never skipped.
	selected, skipped = merge.FilterChecksByPaths(
		checks,
		[]string{"web", "holdout-auth", "canary-api", "holdout-auth", "*"},
		[]string{"README.md"},
	)
	if !slices.Equal(selected, []string{"*", "canary-api", "holdout-auth"}) || !slices.Equal(skipped, []string{"web"}) {
		t.Fatalf("duplicate candidates: selected=%v skipped=%v", selected, skipped)
	}

	// Even with empty candidates, holdout/canary checks from checks still run.
	selected, skipped = merge.FilterChecksByPaths(checks, nil, []string{"docs/guide.md"})
	if !slices.Equal(selected, []string{"canary-api", "holdout-auth"}) || len(skipped) != 0 {
		t.Fatalf("empty candidates: selected=%v skipped=%v", selected, skipped)
	}

	// Empty changedFiles fails closed and runs every candidate plus always-run checks.
	selected, skipped = merge.FilterChecksByPaths(checks, []string{"*", "web"}, nil)
	if !slices.Equal(selected, []string{"*", "canary-api", "holdout-auth", "web"}) || len(skipped) != 0 {
		t.Fatalf("empty changedFiles: selected=%v skipped=%v", selected, skipped)
	}
}

func TestCheckHoldoutIntegrity(t *testing.T) {
	checks := map[string]mergepolicy.Check{
		"*": {
			Command:        "go test ./...",
			ProtectedPaths: []string{"docs/regular.md"},
		},
		"holdout-auth": {
			Command:        "go test ./internal/auth -run TestHoldout",
			Holdout:        true,
			ProtectedPaths: []string{"tests/holdout/", "internal/auth/frozen_*.go"},
		},
		"canary-api": {
			Command:        "go test ./internal/api -run TestCanary",
			Canary:         true,
			ProtectedPaths: []string{"tests/canary/**/*.go"},
		},
	}

	if err := merge.CheckHoldoutIntegrity(checks, nil); err != nil {
		t.Fatalf("nil changedFiles must pass: %v", err)
	}
	if err := merge.CheckHoldoutIntegrity(checks, []string{"internal/service/handler.go", "docs/regular.md"}); err != nil {
		t.Fatalf("clean diff must pass: %v", err)
	}

	err := merge.CheckHoldoutIntegrity(checks, []string{"internal/auth/handler.go", "tests/holdout/auth_test.go"})
	if err == nil {
		t.Fatal("expected holdout ProtectedPaths violation error")
	}
	if !strings.Contains(err.Error(), "tests/holdout/auth_test.go") || !strings.Contains(err.Error(), "holdout-auth") {
		t.Fatalf("holdout error missing file or check name: %v", err)
	}

	err = merge.CheckHoldoutIntegrity(checks, []string{"tests/canary/v1/regression_test.go", "internal/auth/frozen_policy_test.go"})
	if err == nil {
		t.Fatal("expected combined holdout/canary ProtectedPaths violation error")
	}
	for _, want := range []string{
		"canary-api",
		"tests/canary/v1/regression_test.go",
		"holdout-auth",
		"internal/auth/frozen_policy_test.go",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("combined error %q missing %q", err.Error(), want)
		}
	}
}

func initHoldoutTestRepo(t *testing.T) (gitcheck.Repository, string, func(string, string, string) string) {
	t.Helper()
	dir := t.TempDir()
	desktest.RunGit(t, dir, "init", "--template=", "-b", "main")
	commitOn := func(branch, rel, body string) string {
		t.Helper()
		if branch != "" {
			desktest.RunGit(t, dir, "switch", "-c", branch, "main")
		}
		if rel == "" {
			desktest.RunGit(t, dir, "commit", "--allow-empty", "-m", "empty commit")
			return desktest.RunGit(t, dir, "rev-parse", "HEAD")
		}
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		desktest.RunGit(t, dir, "add", rel)
		desktest.RunGit(t, dir, "commit", "-m", "update "+rel)
		return desktest.RunGit(t, dir, "rev-parse", "HEAD")
	}
	base := commitOn("", "README.md", "base\n")
	return gitcheck.Repository{Key: "repo", Path: dir, Branch: "main"}, base, commitOn
}

func buildPolicyTestSuite(t *testing.T, repo gitcheck.Repository, targetHead string, plans []gitcheck.Integration, isBatch bool) (merge.Suite, error) {
	t.Helper()
	type part struct {
		Commit   string
		Required []string
	}
	type review struct{}
	return merge.BuildIntegrationSuite(
		t.Context(),
		repo,
		func(p part, _ string) (string, []string) { return p.Commit, p.Required },
		func(part, []review, string, string, string) (string, bool) {
			t.Fatal("unexpected proof lookup")
			return "", false
		},
		func(name string) error { return errors.New("missing:" + name) },
		targetHead,
		plans,
		json.RawMessage(`{}`),
		isBatch,
	)
}

func TestBuildIntegrationSuiteHoldoutAndCanaryEnforcement(t *testing.T) {
	repo, base, commitOn := initHoldoutTestRepo(t)
	docsSHA := commitOn("feat/docs", "docs/guide.md", "docs update\n")
	webSHA := commitOn("feat/web", "web/src/app.ts", "export const ok = true;\n")
	emptySHA := commitOn("feat/empty", "", "")
	holdoutTamperSHA := commitOn("feat/tamper-holdout", "tests/holdout/auth_test.go", "package holdout\n")
	canaryTamperSHA := commitOn("feat/tamper-canary", "tests/canary/v1/api_test.go", "package canary\n")

	docsPlan := gitcheck.Integration{TargetHead: base, SHA: docsSHA, Commits: []string{docsSHA}}
	webPlan := gitcheck.Integration{TargetHead: base, SHA: webSHA, Commits: []string{webSHA}}
	emptyPlan := gitcheck.Integration{TargetHead: base, SHA: emptySHA, Commits: []string{emptySHA}}
	holdoutTamperPlan := gitcheck.Integration{TargetHead: base, SHA: holdoutTamperSHA, Commits: []string{holdoutTamperSHA}}
	canaryTamperPlan := gitcheck.Integration{TargetHead: base, SHA: canaryTamperSHA, Commits: []string{canaryTamperSHA}}

	t.Setenv("VRN_MERGE_CHECKS", `{
		"*": "echo base",
		"web": {"command": "echo web", "paths": ["web/"]},
		"holdout-auth": {
			"command": "echo holdout-auth",
			"holdout": true,
			"protected_paths": ["tests/holdout/"]
		},
		"canary-api": {
			"command": "echo canary-api",
			"paths": ["internal/api/"],
			"canary": true,
			"protected_paths": ["tests/canary/**/*.go"]
		}
	}`)

	// Single clean branch skips path-scoped "web" but keeps holdout and canary checks.
	suite, err := buildPolicyTestSuite(t, repo, base, []gitcheck.Integration{docsPlan}, false)
	if err != nil {
		t.Fatalf("clean single suite failed: %v", err)
	}
	if !slices.Equal(suite.Scenarios, []string{"git diff --check", "*", "canary-api", "holdout-auth"}) ||
		!slices.Equal(suite.SkippedByPaths, []string{"web"}) {
		t.Fatalf("clean single suite = %+v", suite)
	}

	// Single branch touching holdout ProtectedPaths fails closed.
	if _, err := buildPolicyTestSuite(t, repo, base, []gitcheck.Integration{holdoutTamperPlan}, false); err == nil ||
		!strings.Contains(err.Error(), "tests/holdout/auth_test.go") || !strings.Contains(err.Error(), "holdout-auth") {
		t.Fatalf("expected holdout tamper rejection, got: %v", err)
	}

	// Single branch touching canary ProtectedPaths fails closed.
	if _, err := buildPolicyTestSuite(t, repo, base, []gitcheck.Integration{canaryTamperPlan}, false); err == nil ||
		!strings.Contains(err.Error(), "tests/canary/v1/api_test.go") || !strings.Contains(err.Error(), "canary-api") {
		t.Fatalf("expected canary tamper rejection, got: %v", err)
	}

	// Clean batch runs all matched checks plus holdout/canary.
	batchSuite, err := buildPolicyTestSuite(t, repo, base, []gitcheck.Integration{docsPlan, webPlan}, true)
	if err != nil {
		t.Fatalf("clean batch suite failed: %v", err)
	}
	if !slices.Equal(batchSuite.Scenarios, []string{"git diff --check", "*", "canary-api", "holdout-auth", "web"}) ||
		len(batchSuite.SkippedByPaths) != 0 {
		t.Fatalf("clean batch suite = %+v", batchSuite)
	}

	// Batch containing a branch touching ProtectedPaths fails closed (including alongside an empty commit).
	if _, err := buildPolicyTestSuite(t, repo, base, []gitcheck.Integration{docsPlan, holdoutTamperPlan}, true); err == nil ||
		!strings.Contains(err.Error(), "tests/holdout/auth_test.go") {
		t.Fatalf("expected batch holdout tamper rejection, got: %v", err)
	}
	if _, err := buildPolicyTestSuite(t, repo, base, []gitcheck.Integration{emptyPlan, canaryTamperPlan}, true); err == nil ||
		!strings.Contains(err.Error(), "tests/canary/v1/api_test.go") {
		t.Fatalf("expected batch canary tamper rejection after empty commit, got: %v", err)
	}

	// Unavailable DiffStats with ProtectedPaths fails closed.
	noPathRepo := gitcheck.Repository{Key: "repo"}
	if _, err := buildPolicyTestSuite(t, noPathRepo, base, []gitcheck.Integration{docsPlan}, false); err == nil {
		t.Fatal("expected fail-closed error when DiffStats unavailable with ProtectedPaths")
	}

	// Policy without paths filtering still deterministically includes holdout checks without duplicates.
	t.Setenv("VRN_MERGE_CHECKS", `{
		"*": "echo base",
		"holdout-only": {"command": "echo holdout-only", "holdout": true}
	}`)
	noPathsSuite, err := buildPolicyTestSuite(t, noPathRepo, base, []gitcheck.Integration{docsPlan}, false)
	if err != nil {
		t.Fatalf("holdout-only suite without paths failed: %v", err)
	}
	if !slices.Equal(noPathsSuite.Scenarios, []string{"git diff --check", "*", "holdout-only"}) {
		t.Fatalf("holdout-only suite scenarios = %v", noPathsSuite.Scenarios)
	}
}
