package search_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"vernier/internal/desk/knowledge"
)

func TestHTTPGitDiffEndpoint(t *testing.T) {
	requireDeskPostgres(t)
	repoDir := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "app.go"), []byte("package main\n\nconst v = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "app.go")
	runGit("commit", "-m", "initial")
	base := runGit("rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(repoDir, "app.go"), []byte("package main\n\nconst v = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "app.go")
	runGit("commit", "-m", "bump")
	head := runGit("rev-parse", "HEAD")

	dataRoot, err := os.MkdirTemp("/tmp", "vrn-diff-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataRoot) })
	app, err := OpenProject(t.Context(), filepath.Join(dataRoot, "d"), repoDir, "main")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	defer app.Close()

	const testHost = "127.0.0.1:8791"
	const origin = "http://" + testHost
	h := app.Handler(testHost)

	req := httptest.NewRequest(http.MethodGet, origin+"/api/git/diff?base="+base+"&head="+head, nil)
	req.Host = testHost
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("X-VRN-Actor", "agent")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/git/diff = HTTP %d body=%s", rec.Code, rec.Body.String())
	}

	var got knowledge.GitDiffResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Base != base || got.Head != head || len(got.Files) != 1 || got.Files[0].Path != "app.go" {
		t.Fatalf("unexpected diff response: %+v", got)
	}
	if !strings.Contains(got.Files[0].Patch, "+const v = 2") {
		t.Fatalf("missing diff hunk in patch:\n%s", got.Files[0].Patch)
	}

	// Ensure /api/git/{sha} still works without route collision.
	reqStatus := httptest.NewRequest(http.MethodGet, origin+"/api/git/"+head, nil)
	reqStatus.Host = testHost
	reqStatus.Header.Set("X-VRN-Desk", "1")
	reqStatus.Header.Set("X-VRN-Actor", "agent")
	recStatus := httptest.NewRecorder()
	h.ServeHTTP(recStatus, reqStatus)
	if recStatus.Code != http.StatusOK {
		t.Fatalf("GET /api/git/{sha} = HTTP %d body=%s", recStatus.Code, recStatus.Body.String())
	}
}
