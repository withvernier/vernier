package agentcli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/agentcli/deskcmd"
)

func initPairTestRepoWithWorktree(t *testing.T) (mainDir, wtDir, mainSHA, wtSHA string) {
	t.Helper()
	base := t.TempDir()
	mainDir = filepath.Join(base, "repo")
	wtDir = filepath.Join(base, "wt-pair")
	if err := os.MkdirAll(mainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	runGit(mainDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(mainDir, "a.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(mainDir, "add", "a.txt")
	runGit(mainDir, "commit", "-m", "base")
	mainSHA = runGit(mainDir, "rev-parse", "HEAD")

	runGit(mainDir, "worktree", "add", "-b", "pair/demo", wtDir, "main")
	if err := os.WriteFile(filepath.Join(wtDir, "a.txt"), []byte("updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(wtDir, "add", "a.txt")
	runGit(wtDir, "commit", "-m", "pair change")
	wtSHA = runGit(wtDir, "rev-parse", "HEAD")
	return mainDir, wtDir, mainSHA, wtSHA
}

func TestPairFinishRequiresExplicitCheckResult(t *testing.T) {
	t.Chdir(t.TempDir())
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/api/pair/finish" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		_, _ = io.Copy(w, r.Body)
	}))
	defer srv.Close()
	c := client{origin: srv.URL, http: srv.Client()}
	args := []string{"--run", "1", "--sha", strings.Repeat("a", 40), "--auto-merge"}
	for _, bad := range []string{"", "--checks-passed", "--checks-passed=maybe"} {
		in := args
		if bad != "" {
			in = append(in, bad)
		}
		if _, err := c.pairFinishCmd(t.Context(), "", in); err == nil || !strings.Contains(err.Error(), "checks-passed") {
			t.Errorf("finish %q: expected explicit check result error, got %v", bad, err)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid finish issued %d requests", calls.Load())
	}
	// Only this request may extend the default client's short timeout.
	c.http.Timeout = time.Nanosecond
	for value, want := range map[string]bool{"true": true, "false": false} {
		got, err := c.pairFinishCmd(t.Context(), "", append(args, "--checks-passed="+value))
		if err != nil || got["checks_passed"] != want || got["auto_merge"] != true {
			t.Fatalf("finish %s: got %v, %v", value, got, err)
		}
	}
	if c.http.Timeout != time.Nanosecond {
		t.Fatal("auto-merge changed the shared HTTP client")
	}
}

func TestPairFinishFromMainRepoRootUsesBoundWorktreeHead(t *testing.T) {
	mainDir, wtDir, mainSHA, wtSHA := initPairTestRepoWithWorktree(t)
	if mainSHA == wtSHA {
		t.Fatal("expected distinct main and worktree commits")
	}
	t.Chdir(mainDir)

	var seenRunQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/hook/binding":
			seenRunQuery = r.URL.Query().Get("run")
			wtQuery := r.URL.Query().Get("worktree")
			if wtQuery != "" {
				_ = json.NewEncoder(w).Encode(map[string]any{"bindings": []any{}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"bindings": []map[string]any{
					{"run_id": 1011, "session_mode": "pair", "worktree_path": wtDir},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/pair/finish":
			_, _ = io.Copy(w, r.Body)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := client{origin: srv.URL, http: srv.Client()}

	// With explicit --run from main repo root, CLI must resolve worktree_path and send wtSHA (not mainSHA).
	got, err := c.pairFinishCmd(t.Context(), "", []string{"--run", "1011", "--checks-passed=true"})
	if err != nil {
		t.Fatalf("pairFinishCmd with --run from main repo failed: %v", err)
	}
	if seenRunQuery != "1011" {
		t.Fatalf("expected /api/hook/binding?run=1011, got %q", seenRunQuery)
	}
	if got["sha"] != wtSHA {
		t.Fatalf("sha = %v, want worktree HEAD %s (not main %s)", got["sha"], wtSHA, mainSHA)
	}

	// Without --run from main repo root, CLI must fall back to the sole active pair binding and send wtSHA.
	gotAuto, err := c.pairFinishCmd(t.Context(), "", []string{"--checks-passed=true"})
	if err != nil {
		t.Fatalf("pairFinishCmd without --run from main repo failed: %v", err)
	}
	if gotAuto["run_id"] != float64(1011) || gotAuto["sha"] != wtSHA {
		t.Fatalf("auto finish got %v, want run_id=1011 sha=%s", gotAuto, wtSHA)
	}
}

func TestPairFinishLeavesSHAEmptyWhenWorktreeNotResolvedLocally(t *testing.T) {
	mainDir, _, _, _ := initPairTestRepoWithWorktree(t)
	t.Chdir(mainDir)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/hook/binding":
			_ = json.NewEncoder(w).Encode(map[string]any{"bindings": []any{}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/pair/finish":
			_, _ = io.Copy(w, r.Body)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := client{origin: srv.URL, http: srv.Client()}

	got, err := c.pairFinishCmd(t.Context(), "", []string{"--run", "1011", "--checks-passed=true"})
	if err != nil {
		t.Fatalf("pairFinishCmd failed: %v", err)
	}
	if got["sha"] != "" {
		t.Fatalf("expected empty sha so server resolves WorktreeHead, got %v", got["sha"])
	}
}

func TestPairFinishReportsMultipleActiveRunsWhenOmittedFromMainRepo(t *testing.T) {
	t.Chdir(t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("worktree") != "" {
			_ = json.NewEncoder(w).Encode(map[string]any{"bindings": []any{}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"bindings": []map[string]any{
				{"run_id": 1011, "session_mode": "pair", "worktree_path": "/tmp/wt1"},
				{"run_id": 1012, "session_mode": "pair", "worktree_path": "/tmp/wt2"},
			},
		})
	}))
	defer srv.Close()
	c := client{origin: srv.URL, http: srv.Client()}

	_, err := c.pairFinishCmd(t.Context(), "", []string{"--checks-passed=true"})
	if err == nil || !strings.Contains(err.Error(), "1011") || !strings.Contains(err.Error(), "1012") {
		t.Fatalf("expected ambiguity error listing active run IDs, got %v", err)
	}
}

func TestPairFinishShowsCommitListAndAggregateDiffBeforeRequest(t *testing.T) {
	mainDir, wtDir, mainSHA, firstSHA := initPairTestRepoWithWorktree(t)
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", wtDir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.WriteFile(filepath.Join(wtDir, "b.txt"), []byte("step two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "b.txt")
	runGit("commit", "-m", "second step")
	secondSHA := runGit("rev-parse", "HEAD")

	t.Chdir(mainDir)
	var preview bytes.Buffer
	prevOut := deskcmd.PairPreviewOut
	deskcmd.PairPreviewOut = &preview
	t.Cleanup(func() { deskcmd.PairPreviewOut = prevOut })

	var previewBeforePost string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/hook/binding":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"bindings": []map[string]any{
					{
						"run_id":        1083,
						"session_mode":  "pair",
						"worktree_path": wtDir,
						"branch":        "pair/demo",
						"base_sha":      mainSHA,
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/pair/finish":
			previewBeforePost = preview.String()
			_, _ = io.Copy(w, r.Body)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := client{origin: srv.URL, http: srv.Client()}

	got, err := c.pairFinishCmd(t.Context(), "", []string{"--run", "1083", "--checks-passed=true"})
	if err != nil {
		t.Fatalf("pairFinishCmd failed: %v", err)
	}
	if got["sha"] != secondSHA {
		t.Fatalf("sha = %v, want %s", got["sha"], secondSHA)
	}
	for _, want := range []string{firstSHA[:7], secondSHA[:7], "pair change", "second step", "a.txt", "b.txt", "коммитов: 2"} {
		if !strings.Contains(previewBeforePost, want) {
			t.Fatalf("expected pre-acceptance preview to contain %q, got:\n%s", want, previewBeforePost)
		}
	}
}
