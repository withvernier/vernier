package merge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"vernier/internal/gitcheck"
)

type testSuitePart struct {
	Commit   string
	Required []string
}
type testSuiteReview struct{}

func TestBuildIntegrationSuite(t *testing.T) {
	sha := strings.Repeat("a", 40)
	repo := gitcheck.Repository{Key: "repo"}
	plans := []gitcheck.Integration{{TargetHead: sha, SHA: "abc", Commits: []string{"abc"}}}
	t.Setenv("VRN_MERGE_CHECKS", `{"check":"go test ./..."}`)
	part := func(p testSuitePart, _ string) (string, []string) { return p.Commit, p.Required }
	verify := func(testSuitePart, []testSuiteReview, string, string, string) (string, bool) {
		t.Fatal("unexpected proof lookup")
		return "", false
	}
	missing := func(name string) error { return errors.New(name) }
	data := json.RawMessage(`{"tasks":[{"parts":[{"Commit":"abc","Required":["check"]}]}]}`)
	suite, err := BuildIntegrationSuite(context.Background(), repo, part, verify, missing, sha, plans, data, false)
	if err != nil || len(suite.Commands) != 2 || suite.Commands[1] != "go test ./..." || suite.ID == "" {
		t.Fatalf("suite %+v: %v", suite, err)
	}
	batch, err := BuildIntegrationSuite(context.Background(), repo, part, verify, missing, sha, plans, data, true)
	if err != nil || batch.ID == suite.ID {
		t.Fatalf("batch %+v: %v", batch, err)
	}
	if _, err = BuildIntegrationSuite(context.Background(), repo, part, verify, missing, "invalid", plans, data, true); err == nil {
		t.Fatal("accepted invalid target")
	}
	bad := json.RawMessage(`{"tasks":[{"parts":[{"Commit":"abc","Required":["unknown"]}]}]}`)
	if _, err = BuildIntegrationSuite(context.Background(), repo, part, verify, missing, sha, plans, bad, false); err == nil || err.Error() != "unknown" {
		t.Fatalf("missing check: %v", err)
	}
}

func suiteGitEnv() []string {
	base := os.Environ()
	env := make([]string, 0, len(base)+8)
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch {
		case k == "LC_ALL",
			k == "GIT_CONFIG_GLOBAL",
			k == "GIT_CONFIG_NOSYSTEM",
			k == "GIT_CONFIG_COUNT",
			strings.HasPrefix(k, "GIT_CONFIG_KEY_"),
			strings.HasPrefix(k, "GIT_CONFIG_VALUE_"),
			k == "GIT_TERMINAL_PROMPT",
			k == "GIT_AUTHOR_NAME",
			k == "GIT_AUTHOR_EMAIL",
			k == "GIT_COMMITTER_NAME",
			k == "GIT_COMMITTER_EMAIL":
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func initSuiteGitRepo(t *testing.T) (gitcheck.Repository, func(...string) string, func(string, string) string) {
	t.Helper()
	dir := t.TempDir()
	env := suiteGitEnv()
	runGit := func(args ...string) string {
		t.Helper()
		fullArgs := append([]string{
			"-C", dir,
			"-c", "core.hooksPath=/dev/null",
			"-c", "core.fsmonitor=false",
			"-c", "commit.gpgSign=false",
			"-c", "tag.gpgSign=false",
		}, args...)
		cmd := exec.CommandContext(t.Context(), "git", fullArgs...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commitFile := func(rel, body string) string {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit("add", rel)
		runGit("commit", "-m", "update "+rel)
		return runGit("rev-parse", "HEAD")
	}
	runGit("init", "--template=", "-b", "main")
	commitFile("README.md", "base\n")
	return gitcheck.Repository{Key: "repo", Path: dir, Branch: "main"}, runGit, commitFile
}

func buildTestSuite(t *testing.T, repo gitcheck.Repository, targetHead string, plans []gitcheck.Integration, data json.RawMessage, isBatch bool) (Suite, error) {
	t.Helper()
	part := func(p testSuitePart, _ string) (string, []string) { return p.Commit, p.Required }
	verify := func(testSuitePart, []testSuiteReview, string, string, string) (string, bool) {
		t.Fatal("unexpected proof lookup")
		return "", false
	}
	missing := func(name string) error { return errors.New("missing:" + name) }
	return BuildIntegrationSuite(t.Context(), repo, part, verify, missing, targetHead, plans, data, isBatch)
}

func TestBuildIntegrationSuitePathsFiltering(t *testing.T) {
	repo, runGit, commitFile := initSuiteGitRepo(t)
	base := runGit("rev-parse", "main")

	// Branch 1: docs-only change.
	runGit("switch", "-c", "feat/docs", base)
	docsSHA := commitFile("docs/guide.md", "updated docs\n")

	// Branch 2: web change.
	runGit("switch", "-c", "feat/web", base)
	webSHA := commitFile("web/src/app.ts", "export const ok = true;\n")

	// Branch 3: empty commit (changedFiles is empty -> fail-closed).
	runGit("switch", "-c", "feat/empty", base)
	runGit("commit", "--allow-empty", "-m", "empty commit")
	emptySHA := runGit("rev-parse", "HEAD")

	t.Setenv("VRN_MERGE_CHECKS", `{
		"*": "echo always",
		"web": {"command": "echo web-check", "paths": ["web/", "web/**/*.ts"]}
	}`)

	// 1. Docs-only diff skips "web" and runs unconditional "*".
	docsPlan := []gitcheck.Integration{{TargetHead: base, SHA: docsSHA, Commits: []string{docsSHA}}}
	docsSuite, err := buildTestSuite(t, repo, base, docsPlan, json.RawMessage(`{}`), false)
	if err != nil {
		t.Fatalf("docs suite failed: %v", err)
	}
	if !slices.Equal(docsSuite.Scenarios, []string{"git diff --check", "*"}) ||
		!slices.Equal(docsSuite.SkippedByPaths, []string{"web"}) {
		t.Fatalf("docs suite = %+v, want only * and skipped [web]", docsSuite)
	}

	// 2. Web diff runs both "*" and "web".
	webPlan := []gitcheck.Integration{{TargetHead: base, SHA: webSHA, Commits: []string{webSHA}}}
	webSuite, err := buildTestSuite(t, repo, base, webPlan, json.RawMessage(`{}`), false)
	if err != nil {
		t.Fatalf("web suite failed: %v", err)
	}
	if !slices.Equal(webSuite.Scenarios, []string{"git diff --check", "*", "web"}) || len(webSuite.SkippedByPaths) != 0 {
		t.Fatalf("web suite = %+v, want [git diff --check * web] with no skips", webSuite)
	}
	if webSuite.ID == docsSuite.ID {
		t.Fatal("expected distinct suite IDs for docs vs web diffs")
	}

	// 3. Fail-closed on empty commit diff (changedFiles empty).
	emptyPlan := []gitcheck.Integration{{TargetHead: base, SHA: emptySHA, Commits: []string{emptySHA}}}
	emptySuite, err := buildTestSuite(t, repo, base, emptyPlan, json.RawMessage(`{}`), false)
	if err != nil {
		t.Fatalf("empty suite failed: %v", err)
	}
	if !slices.Equal(emptySuite.Scenarios, []string{"git diff --check", "*", "web"}) || len(emptySuite.SkippedByPaths) != 0 {
		t.Fatalf("empty commit must fail closed and run web check: %+v", emptySuite)
	}

	// 4. Fail-closed when repository path is unavailable (DiffStats unavailable).
	noPathRepo := gitcheck.Repository{Key: "repo"}
	unknownSuite, err := buildTestSuite(t, noPathRepo, base, docsPlan, json.RawMessage(`{}`), false)
	if err != nil {
		t.Fatalf("unknown diff suite failed: %v", err)
	}
	if !slices.Equal(unknownSuite.Scenarios, []string{"git diff --check", "*", "web"}) || len(unknownSuite.SkippedByPaths) != 0 {
		t.Fatalf("unavailable DiffStats must fail closed and run web check: %+v", unknownSuite)
	}

	// 5. Batch suite unions changed paths across branches: docs + web runs "web".
	batchPlans := []gitcheck.Integration{docsPlan[0], webPlan[0]}
	batchSuite, err := buildTestSuite(t, repo, base, batchPlans, json.RawMessage(`{}`), true)
	if err != nil {
		t.Fatalf("batch suite failed: %v", err)
	}
	if !slices.Equal(batchSuite.Scenarios, []string{"git diff --check", "*", "web"}) || len(batchSuite.SkippedByPaths) != 0 {
		t.Fatalf("batch suite = %+v, want web check triggered by second branch", batchSuite)
	}

	// 6. All-scoped policy on docs-only diff skips all scoped checks and leaves only git diff --check.
	t.Setenv("VRN_MERGE_CHECKS", `{"web": {"command": "echo web-check", "paths": ["web/"]}}`)
	onlyScopedSuite, err := buildTestSuite(t, repo, base, docsPlan, json.RawMessage(`{}`), false)
	if err != nil {
		t.Fatalf("all-scoped docs suite failed: %v", err)
	}
	if !slices.Equal(onlyScopedSuite.Scenarios, []string{"git diff --check"}) ||
		!slices.Equal(onlyScopedSuite.SkippedByPaths, []string{"web"}) {
		t.Fatalf("all-scoped docs suite = %+v, want only diff check and skipped [web]", onlyScopedSuite)
	}
}

func TestBuildIntegrationSuiteProofCacheNoFalseHitAcrossPaths(t *testing.T) {
	repo, runGit, commitFile := initSuiteGitRepo(t)
	base := runGit("rev-parse", "main")

	runGit("switch", "-c", "feat/docs-a", base)
	docsASHA := commitFile("docs/a.md", "same content\n")

	runGit("switch", "-c", "feat/docs-b", base)
	docsBSHA := commitFile("docs/b.md", "same content\n")

	runLog := filepath.Join(t.TempDir(), "runs.log")
	cmd := "echo run >> " + shellQuote(runLog)
	countRuns := func() int {
		raw, err := os.ReadFile(runLog)
		if err != nil || strings.TrimSpace(string(raw)) == "" {
			return 0
		}
		return len(strings.Split(strings.TrimSpace(string(raw)), "\n"))
	}

	// Same policy on two branches with different touched paths produces distinct suite IDs.
	policy1, err := json.Marshal(map[string]any{"*": map[string]any{"command": cmd, "paths": []string{"docs/"}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRN_MERGE_CHECKS", string(policy1))
	planA := []gitcheck.Integration{{TargetHead: base, SHA: docsASHA, Commits: []string{docsASHA}}}
	planB := []gitcheck.Integration{{TargetHead: base, SHA: docsBSHA, Commits: []string{docsBSHA}}}
	suiteA1, err := buildTestSuite(t, repo, base, planA, json.RawMessage(`{}`), false)
	if err != nil {
		t.Fatal(err)
	}
	suiteB, err := buildTestSuite(t, repo, base, planB, json.RawMessage(`{}`), false)
	if err != nil {
		t.Fatal(err)
	}
	if suiteA1.ID == suiteB.ID {
		t.Fatalf("expected distinct suite IDs for different changed paths: %s", suiteA1.ID)
	}

	// First run executes; identical suite+tree hits cache.
	if _, err := suiteA1.Run(repo)(t.Context(), docsASHA); err != nil {
		t.Fatal(err)
	}
	if _, err := suiteA1.Run(repo)(t.Context(), docsASHA); err != nil {
		t.Fatal(err)
	}
	if got := countRuns(); got != 1 {
		t.Fatalf("expected cache hit on identical suite+tree, got %d runs", got)
	}

	// Changing policy paths for the exact same commit/tree MUST change suite ID and miss proof cache.
	policy2, err := json.Marshal(map[string]any{"*": map[string]any{"command": cmd, "paths": []string{"docs/", "*.md"}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRN_MERGE_CHECKS", string(policy2))
	suiteA2, err := buildTestSuite(t, repo, base, planA, json.RawMessage(`{}`), false)
	if err != nil {
		t.Fatal(err)
	}
	if suiteA2.ID == suiteA1.ID {
		t.Fatal("expected policy paths change to invalidate suite ID")
	}
	if _, err := suiteA2.Run(repo)(t.Context(), docsASHA); err != nil {
		t.Fatal(err)
	}
	if got := countRuns(); got != 2 {
		t.Fatalf("expected cache miss after paths policy change on same tree, got %d runs", got)
	}
}

func TestVerifyDocsOnlyDiffIgnoresUnrelatedMainGoCommit(t *testing.T) {
	repo, runGit, commitFile := initSuiteGitRepo(t)
	base := runGit("rev-parse", "main")

	// Docs-only 3-way branch.
	runGit("switch", "-c", "feat/docs-3way", base)
	docsSHA := commitFile("docs/notes.md", "docs update\n")

	// Code 3-way branch.
	runGit("switch", "-c", "feat/code-3way", base)
	codeSHA := commitFile("pkg/code.go", "package pkg\n")

	// Advance main with a Go commit so two-dot diff(mainHead, docsSHA) would include main_only.go.
	runGit("switch", "main")
	mainHead := commitFile("main_only.go", "package main\n")

	t.Setenv("VRN_MERGE_CHECKS", "")
	if err := os.Unsetenv("VRN_MERGE_CHECKS"); err != nil {
		t.Fatal(err)
	}

	docsPlan := []gitcheck.Integration{{TargetHead: mainHead, SHA: docsSHA, Commits: []string{docsSHA}}}
	suite, err := buildTestSuite(t, repo, mainHead, docsPlan, json.RawMessage(`{}`), false)
	if err != nil {
		t.Fatalf("expected docs-only 3-way branch to pass when main added .go file, got: %v", err)
	}
	if !slices.Equal(suite.Scenarios, []string{"git diff --check"}) {
		t.Fatalf("unexpected scenarios for docs-only 3-way suite: %+v", suite)
	}

	codePlan := []gitcheck.Integration{{TargetHead: mainHead, SHA: codeSHA, Commits: []string{codeSHA}}}
	if _, err := buildTestSuite(t, repo, mainHead, codePlan, json.RawMessage(`{}`), false); err == nil || err.Error() != "missing:*" {
		t.Fatalf("expected code 3-way branch without checks to fail with missing:*, got %v", err)
	}
}

func TestBuildIntegrationSuiteStructuredErrors(t *testing.T) {
	repo, runGit, _ := initSuiteGitRepo(t)
	base := runGit("rev-parse", "main")
	plans := []gitcheck.Integration{{TargetHead: base, SHA: base, Commits: []string{base}}}
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"true"}`)

	t.Run("invalid snapshot json maps to 400", func(t *testing.T) {
		_, err := buildTestSuite(t, repo, base, plans, json.RawMessage(`{not-json`), false)
		requireHTTPStatus(t, err, http.StatusBadRequest)
	})

	t.Run("invalid non-batch targetHead in readMigrationConfig maps to 400", func(t *testing.T) {
		_, err := buildTestSuite(t, repo, "not-a-sha", plans, json.RawMessage(`{}`), false)
		requireHTTPStatus(t, err, http.StatusBadRequest)
	})

	t.Run("deadline exceeded maps to 504 and preserves sentinel", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
		defer cancel()
		part := func(p testSuitePart, _ string) (string, []string) { return p.Commit, p.Required }
		verify := func(testSuitePart, []testSuiteReview, string, string, string) (string, bool) { return "", false }
		missing := func(name string) error { return errors.New("missing:" + name) }
		_, err := BuildIntegrationSuite(ctx, repo, part, verify, missing, base, plans, json.RawMessage(`{}`), false)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
		requireHTTPStatus(t, err, http.StatusGatewayTimeout)
	})

	t.Run("canceled maps to 408 and preserves sentinel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		part := func(p testSuitePart, _ string) (string, []string) { return p.Commit, p.Required }
		verify := func(testSuitePart, []testSuiteReview, string, string, string) (string, bool) { return "", false }
		missing := func(name string) error { return errors.New("missing:" + name) }
		_, err := BuildIntegrationSuite(ctx, repo, part, verify, missing, base, plans, json.RawMessage(`{}`), false)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		requireHTTPStatus(t, err, http.StatusRequestTimeout)
	})
}
