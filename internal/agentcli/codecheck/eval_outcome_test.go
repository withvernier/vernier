package codecheck

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/eval"
)

func initOutcomeTestGitRepo(t *testing.T) (dir, commitSHA, treeSHA string) {
	t.Helper()
	dir = t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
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
	runGit("init", "--template=", "-b", "feat/eval-outcome-test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "init")
	commitSHA = runGit("rev-parse", "HEAD")
	treeSHA = runGit("rev-parse", "HEAD^{tree}")
	if realDir, err := filepath.EvalSymlinks(dir); err == nil {
		dir = realDir
	}
	return dir, commitSHA, treeSHA
}

func testEvalReport(commitSHA, treeSHA string) eval.Report {
	return eval.Report{
		Ref:            "HEAD",
		CommitSHA:      commitSHA,
		TreeSHA:        treeSHA,
		Passed:         true,
		DirtyAfterEval: false,
		EvidenceSHA256: strings.Repeat("a", 64),
		Checks: []eval.CheckResult{{
			Command:    "go test ./internal/schedule/...",
			ExitCode:   0,
			Passed:     true,
			DurationMS: 50,
			Output:     "ok",
		}},
	}
}

func writeHookBindingResponse(w http.ResponseWriter, rev int64, repoDir, commitSHA string) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"rev":       rev,
		"project":   "proj-1",
		"repo_root": repoDir,
		"binding": map[string]any{
			"run_id":        701,
			"task_id":       "task-1412",
			"task_key":      "VRN-1412",
			"task_number":   1412,
			"part":          "R1",
			"plan":          1,
			"phase":         "implement",
			"verdict":       "approve",
			"worktree_path": repoDir,
			"branch":        "feat/eval-outcome-test",
			"base_sha":      commitSHA,
			"holder":        "agent-r1",
		},
	})
}

func TestRecordEvalReportOutcomeRetriesOnDeskclientErrStale(t *testing.T) {
	repoDir, commitSHA, treeSHA := initOutcomeTestGitRepo(t)
	var rev atomic.Int64
	rev.Store(41)
	var postCount atomic.Int32
	var lastRev int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/hook/binding":
			writeHookBindingResponse(w, rev.Load(), repoDir, commitSHA)
		case r.Method == http.MethodPost && r.URL.Path == "/api/check-outcome":
			attempt := postCount.Add(1)
			var body struct {
				Rev int64 `json:"rev"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			lastRev = body.Rev
			if attempt == 1 {
				rev.Store(42)
				// Empty Content-Type on 409 causes deskclient.RequestForPart to return deskclient.ErrStale.
				w.WriteHeader(http.StatusConflict)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"recorded": 1, "run": 701, "part": "R1"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := deskclient.Client{Origin: srv.URL, Actor: "agent", HTTP: srv.Client()}
	recorded, errMsg := RecordEvalReportOutcomeWithError(c, t.Context(), repoDir, testEvalReport(commitSHA, treeSHA))
	if !recorded || errMsg != "" {
		t.Fatalf("RecordEvalReportOutcomeWithError = (%v, %q), want (true, \"\")", recorded, errMsg)
	}
	if got := postCount.Load(); got != 2 {
		t.Fatalf("postCount = %d, want 2", got)
	}
	if lastRev != 42 {
		t.Fatalf("retried rev = %d, want 42", lastRev)
	}
}

func TestRecordEvalReportOutcomeDoesNotRetrySubstringOnlyError(t *testing.T) {
	repoDir, commitSHA, treeSHA := initOutcomeTestGitRepo(t)
	var postCount atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/hook/binding":
			writeHookBindingResponse(w, 41, repoDir, commitSHA)
		case r.Method == http.MethodPost && r.URL.Path == "/api/check-outcome":
			postCount.Add(1)
			// HTTP 400 with refusal text mentioning "снимок устарел" is NOT deskclient.ErrStale.
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"detail": "снимок устарел"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := deskclient.Client{Origin: srv.URL, Actor: "agent", HTTP: srv.Client()}
	recorded, errMsg := RecordEvalReportOutcomeWithError(c, t.Context(), repoDir, testEvalReport(commitSHA, treeSHA))
	if recorded || errMsg == "" {
		t.Fatalf("RecordEvalReportOutcomeWithError = (%v, %q), want (false, non-empty)", recorded, errMsg)
	}
	if got := postCount.Load(); got != 1 {
		t.Fatalf("postCount = %d, want 1 (must not retry non-ErrStale error)", got)
	}
}

func TestRecordEvalReportOutcomeLegacyFallbackRetriesOnErrStale(t *testing.T) {
	repoDir, commitSHA, treeSHA := initOutcomeTestGitRepo(t)
	var rev atomic.Int64
	rev.Store(50)
	var postCount atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/hook/binding":
			writeHookBindingResponse(w, rev.Load(), repoDir, commitSHA)
		case r.Method == http.MethodPost && r.URL.Path == "/api/check-outcome":
			switch postCount.Add(1) {
			case 1:
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusUnprocessableEntity)
				_ = json.NewEncoder(w).Encode(map[string]any{"detail": "unexpected property command"})
			case 2:
				rev.Store(51)
				w.WriteHeader(http.StatusConflict)
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"recorded": 1, "run": 701, "part": "R1"})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := deskclient.Client{Origin: srv.URL, Actor: "agent", HTTP: srv.Client()}
	recorded, errMsg := RecordEvalReportOutcomeWithError(c, t.Context(), repoDir, testEvalReport(commitSHA, treeSHA))
	if !recorded || errMsg != "" {
		t.Fatalf("RecordEvalReportOutcomeWithError = (%v, %q), want (true, \"\")", recorded, errMsg)
	}
	if got := postCount.Load(); got != 3 {
		t.Fatalf("postCount = %d, want 3 (422 -> legacy 409 ErrStale -> retry 200)", got)
	}
}

func TestIsConnectionRefusedUsesSyscallECONNREFUSED(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()

	_, dialErr := net.Dial("tcp", closedAddr)
	if dialErr == nil {
		t.Fatalf("expected dial error to closed listener %s", closedAddr)
	}

	wrappedURL := &url.Error{
		Op:  "Get",
		URL: "http://" + closedAddr,
		Err: &net.OpError{
			Op:  "dial",
			Net: "tcp",
			Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED},
		},
	}

	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil error", err: nil, want: false},
		{name: "direct ECONNREFUSED", err: syscall.ECONNREFUSED, want: true},
		{name: "wrapped ECONNREFUSED", err: fmt.Errorf("connect failed: %w", syscall.ECONNREFUSED), want: true},
		{name: "url.Error wrapping ECONNREFUSED", err: wrappedURL, want: true},
		{name: "real closed tcp dial", err: dialErr, want: true},
		{name: "plain string without syscall error", err: errors.New("dial tcp 127.0.0.1:8791: connect: connection refused"), want: false},
		{name: "unrelated syscall error", err: syscall.EPERM, want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := deskclient.IsConnectionRefused(tc.err); got != tc.want {
				t.Fatalf("IsConnectionRefused(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestDeskclientSentinelErrors(t *testing.T) {
	t.Parallel()

	sentinels := []error{
		deskclient.ErrProjectIsolationMismatch,
		deskclient.ErrAmbiguousDeskTarget,
		deskclient.ErrNoMatchingDesk,
		deskclient.ErrStale,
	}
	for i, err := range sentinels {
		if err == nil || err.Error() == "" {
			t.Fatalf("sentinel[%d] must be non-nil with non-empty message", i)
		}
		for j, other := range sentinels {
			if i != j && errors.Is(err, other) {
				t.Fatalf("sentinel %q must not match %q", err, other)
			}
		}
	}
}
