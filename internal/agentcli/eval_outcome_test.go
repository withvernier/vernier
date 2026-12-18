package agentcli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"vernier/internal/eval"
)

func initEvalTestRepo(t *testing.T) (dir, commitSHA, treeSHA string) {
	t.Helper()
	dir = t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(cmd.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-b", "feat/eval-outcome")
	writeTestFile(t, dir, "README.md", "hello\n")
	runGit("add", "README.md")
	runGit("commit", "-m", "init")
	commitSHA = runGit("rev-parse", "HEAD")
	treeSHA = runGit("rev-parse", "HEAD^{tree}")
	if realDir, err := filepath.EvalSymlinks(dir); err == nil {
		dir = realDir
	}
	return dir, commitSHA, treeSHA
}

func withMockEvalOutcomeClient(t *testing.T, srv *httptest.Server) {
	t.Helper()
	prev := evalOutcomeClientFn
	evalOutcomeClientFn = func() client {
		return client{
			origin: srv.URL,
			actor:  "agent",
			http:   srv.Client(),
		}
	}
	t.Cleanup(func() { evalOutcomeClientFn = prev })
}

func TestRecordEvalReportOutcomePostsTreeSHAAndRetriesStaleRev(t *testing.T) {
	repoDir, commitSHA, treeSHA := initEvalTestRepo(t)
	var rev atomic.Int64
	rev.Store(41)
	var postCount atomic.Int32
	var received map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/hook/binding":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rev":       rev.Load(),
				"project":   "proj-1",
				"repo_root": repoDir,
				"binding": map[string]any{
					"run_id":        533,
					"task_id":       "task-423",
					"task_key":      "VRN-423",
					"task_number":   423,
					"part":          "R1",
					"plan":          1,
					"phase":         "implement",
					"verdict":       "approve",
					"worktree_path": repoDir,
					"branch":        "feat/eval-outcome",
					"base_sha":      commitSHA,
					"holder":        "agy-vrn-423-r1",
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/check-outcome":
			attempt := postCount.Add(1)
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode check-outcome body: %v", err)
			}
			if attempt == 1 {
				rev.Store(42)
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "снимок устарел"})
				return
			}
			received = body
			_ = json.NewEncoder(w).Encode(map[string]any{
				"recorded": 1,
				"passed":   true,
				"rev":      43,
				"run":      533,
				"part":     "R1",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	withMockEvalOutcomeClient(t, srv)

	evDigest := strings.Repeat("a", 64)
	report := eval.Report{
		Ref:            "HEAD",
		CommitSHA:      commitSHA,
		TreeSHA:        treeSHA,
		Passed:         true,
		DirtyAfterEval: false,
		EvidenceSHA256: evDigest,
		Checks: []eval.CheckResult{{
			Command:    "go test -race ./internal/agentcli/...",
			ExitCode:   0,
			Passed:     true,
			DurationMS: 120,
			Output:     "ok",
		}},
	}

	if !recordEvalReportOutcome(t.Context(), repoDir, report) {
		t.Fatal("expected recordEvalReportOutcome to succeed after stale-rev retry")
	}
	if got := postCount.Load(); got != 2 {
		t.Fatalf("expected 2 POST attempts (stale retry), got %d", got)
	}
	if received["source"] != "evaluate" {
		t.Fatalf("expected source=evaluate, got %v", received["source"])
	}
	if received["tree_sha"] != treeSHA || received["sha"] != commitSHA {
		t.Fatalf("unexpected sha/tree_sha: %+v", received)
	}
	if int64(received["rev"].(float64)) != 42 {
		t.Fatalf("expected refreshed rev=42, got %v", received["rev"])
	}
	checks, ok := received["checks"].([]any)
	if !ok || len(checks) != 1 {
		t.Fatalf("expected 1 check item, got %#v", received["checks"])
	}
	first := checks[0].(map[string]any)
	if first["evidence_ref"] != "sha256:"+evDigest || first["check_key"] != "eval-1" {
		t.Fatalf("unexpected check item: %+v", first)
	}
}

func TestRecordEvalReportOutcomeSkipsFailedDirtyMismatchedAndStandalone(t *testing.T) {
	repoDir, commitSHA, treeSHA := initEvalTestRepo(t)
	var postCount atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/hook/binding" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rev":       10,
				"project":   "proj-1",
				"repo_root": repoDir,
				"binding": map[string]any{
					"run_id":        533,
					"task_id":       "task-423",
					"task_key":      "VRN-423",
					"part":          "R1",
					"plan":          1,
					"worktree_path": repoDir,
					"branch":        "feat/eval-outcome",
					"base_sha":      commitSHA,
				},
			})
			return
		}
		if r.URL.Path == "/api/check-outcome" {
			postCount.Add(1)
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	withMockEvalOutcomeClient(t, srv)

	base := eval.Report{
		CommitSHA:      commitSHA,
		TreeSHA:        treeSHA,
		Passed:         true,
		EvidenceSHA256: strings.Repeat("b", 64),
		Checks:         []eval.CheckResult{{Command: "go test ./...", Passed: true}},
	}

	failed := base
	failed.Passed = false
	if recordEvalReportOutcome(t.Context(), repoDir, failed) {
		t.Fatal("failed report must not record check-outcome")
	}

	dirty := base
	dirty.DirtyAfterEval = true
	if recordEvalReportOutcome(t.Context(), repoDir, dirty) {
		t.Fatal("dirty report must not record check-outcome")
	}

	otherCommit := base
	otherCommit.CommitSHA = strings.Repeat("1", 40)
	if recordEvalReportOutcome(t.Context(), repoDir, otherCommit) {
		t.Fatal("mismatched HEAD commit must not record check-outcome")
	}

	if postCount.Load() != 0 {
		t.Fatalf("expected 0 check-outcome POSTs for rejected cases, got %d", postCount.Load())
	}

	// Standalone mode (closed server) must silently return false.
	srv.Close()
	if recordEvalReportOutcome(t.Context(), repoDir, base) {
		t.Fatal("standalone mode with unreachable server must return false")
	}
}

func TestRecordRegressionReportOutcomePostsEvalRegressionCheck(t *testing.T) {
	repoDir, commitSHA, treeSHA := initEvalTestRepo(t)
	var received map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/hook/binding":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rev":       20,
				"project":   "proj-1",
				"repo_root": repoDir,
				"binding": map[string]any{
					"run_id":        534,
					"task_id":       "task-423",
					"task_key":      "VRN-423",
					"part":          "R1",
					"plan":          1,
					"worktree_path": repoDir,
					"branch":        "feat/eval-outcome",
					"base_sha":      commitSHA,
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/check-outcome":
			_ = json.NewDecoder(r.Body).Decode(&received)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"recorded": 1,
				"passed":   true,
				"rev":      21,
				"run":      534,
				"part":     "R1",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	withMockEvalOutcomeClient(t, srv)

	rep := eval.RegressionReport{
		Head:           eval.VersionRef{CommitSHA: commitSHA, TreeSHA: treeSHA},
		Passed:         true,
		Verdict:        eval.VerdictConfirmed,
		EvidenceSHA256: strings.Repeat("c", 64),
		HeadRun:        eval.RegressionRunResult{Passed: true, DurationMS: 45, Output: "PASS"},
	}

	if !recordRegressionReportOutcome(t.Context(), repoDir, rep) {
		t.Fatal("expected regression report outcome to be recorded")
	}
	checks := received["checks"].([]any)
	first := checks[0].(map[string]any)
	if first["check_key"] != "eval-regression" || received["tree_sha"] != treeSHA {
		t.Fatalf("unexpected regression payload: %+v", received)
	}
}
