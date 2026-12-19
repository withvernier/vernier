package desk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/orchestration/branches"
	"vernier/internal/gitcheck"
)

func initPortRegistryTestRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "--template=", "-b", "main")
	run("commit", "--allow-empty", "-m", "test: init")
	return repo
}

func TestPortRegistryListenPortAndSupervisor(t *testing.T) {
	var nilApp *App
	if got := nilApp.ListenPort(); got != "8791" {
		t.Fatalf("nil App.ListenPort() = %q, want 8791", got)
	}

	app := &App{}
	if got := app.ListenPort(); got != "8791" {
		t.Fatalf("default ListenPort() = %q, want 8791", got)
	}

	app.SetListenPort("8795")
	if got := app.ListenPort(); got != "8795" {
		t.Fatalf("ListenPort() = %q, want 8795", got)
	}

	coord := app.coordination().CoordinatorEngine()
	coord.EnsureDefaultSupervisor()
	sup, ok := coord.ResolveSupervisor().(*DeskCoordinatorSupervisor)
	if !ok || sup == nil {
		t.Fatalf("expected DeskCoordinatorSupervisor, got %T", coord.ResolveSupervisor())
	}
	if sup.Port() != "8795" {
		t.Fatalf("supervisor port = %q, want 8795", sup.Port())
	}

	app.SetListenPort("")
	if got := app.ListenPort(); got != "8791" {
		t.Fatalf("reset ListenPort() = %q, want 8791", got)
	}
}

func TestPortRegistryCanonicalRootAndWorktree(t *testing.T) {
	repo := initPortRegistryTestRepo(t)
	subDir := filepath.Join(repo, "pkg", "nested")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wtDir := filepath.Join(repo, ".worktrees", "wt-iso")
	cmd := exec.Command("git", "-C", repo, "worktree", "add", "-b", "feat/wt-iso", wtDir, "HEAD")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	symlinkDir := filepath.Join(t.TempDir(), "repo-link")
	if err := os.Symlink(repo, symlinkDir); err != nil {
		t.Fatal(err)
	}

	rootMain := CanonicalRepoRoot(repo)
	rootSub := CanonicalRepoRoot(subDir)
	rootWT := CanonicalRepoRoot(wtDir)
	rootLink := CanonicalRepoRoot(symlinkDir)

	if rootMain == "" {
		t.Fatal("expected non-empty canonical root")
	}
	if rootSub != rootMain || rootWT != rootMain || rootLink != rootMain {
		t.Fatalf("canonical roots mismatch: main=%q sub=%q wt=%q link=%q", rootMain, rootSub, rootWT, rootLink)
	}
	hash := RepoRootHash(rootMain)
	if len(hash) != 64 || hash != strings.ToLower(hash) {
		t.Fatalf("expected 64-char lowercase hex hash, got %q", hash)
	}
}

func TestPortRegistryAtomicPublishAndOwnershipCleanup(t *testing.T) {
	repo := initPortRegistryTestRepo(t)
	portsDir := filepath.Join(t.TempDir(), "runtime", "ports")

	// Demo mode sets ListenPort but does not publish a runtime port file.
	demoApp := &App{}
	demoCleanup := demoApp.RegisterRuntimePortInDir(portsDir, 8792)
	if got := demoApp.ListenPort(); got != "8792" {
		t.Fatalf("demo ListenPort() = %q, want 8792", got)
	}
	if _, err := os.Stat(portsDir); !os.IsNotExist(err) {
		t.Fatalf("demo mode must not create runtime ports dir, stat err=%v", err)
	}
	demoCleanup()
	if got := demoApp.ListenPort(); got != "8791" {
		t.Fatalf("demo ListenPort() after cleanup = %q, want 8791", got)
	}

	// Project mode publishes <sha16>.json with 0600 permissions.
	app := &App{
		project: "proj-b",
		repos:   map[string]gitcheck.Repository{"proj-b": {Key: "proj-b", Path: repo}},
	}
	cleanup := app.RegisterRuntimePortInDir(portsDir, 8795)
	if got := app.ListenPort(); got != "8795" {
		t.Fatalf("project ListenPort() = %q, want 8795", got)
	}

	canonical := CanonicalRepoRoot(repo)
	wantHash := RepoRootHash(canonical)
	recordPath := filepath.Join(portsDir, wantHash[:16]+".json")
	info, err := os.Stat(recordPath)
	if err != nil {
		t.Fatalf("expected runtime port file %s: %v", recordPath, err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("runtime port file perm = %04o, want 0600", perm)
	}
	raw, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	var rec RuntimePortRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Repo != canonical || rec.RepoHash != wantHash || rec.Port != 8795 || rec.PID != os.Getpid() {
		t.Fatalf("unexpected runtime port record: %+v", rec)
	}

	// Overwrite with another PID: old cleanup must NOT delete the newer owner's file.
	other := RuntimePortRecord{Repo: canonical, RepoHash: wantHash, Port: 8796, PID: os.Getpid() + 99999}
	if err := branches.WriteRuntimePortRecord(portsDir, recordPath, other); err != nil {
		t.Fatal(err)
	}
	cleanup()
	if _, err := os.Stat(recordPath); err != nil {
		t.Fatalf("cleanup clobbered newer owner's runtime port file: %v", err)
	}

	// Register again and verify owned cleanup removes the file.
	cleanupOwned := app.RegisterRuntimePortInDir(portsDir, 8797)
	cleanupOwned()
	if _, err := os.Stat(recordPath); !os.IsNotExist(err) {
		t.Fatalf("expected owned cleanup to remove %s, stat err=%v", recordPath, err)
	}
}

func TestPortRegistryIdentityHeaderMiddleware(t *testing.T) {
	repo := initPortRegistryTestRepo(t)
	wantHash := RepoRootHash(CanonicalRepoRoot(repo))

	projectApp := &App{
		project: "proj-b",
		repos:   map[string]gitcheck.Repository{"proj-b": {Key: "proj-b", Path: repo}},
	}
	hProject := branchesFor(projectApp).WithProjectIdentityHeader(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	hProject.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8795/api/state", nil))
	if got := rec.Header().Get(HeaderRepoHash); got != wantHash {
		t.Fatalf("project mode %s = %q, want %q", HeaderRepoHash, got, wantHash)
	}

	demoApp := &App{}
	hDemo := branchesFor(demoApp).WithProjectIdentityHeader(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	recDemo := httptest.NewRecorder()
	hDemo.ServeHTTP(recDemo, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8791/api/state", nil))
	if got := recDemo.Header().Get(HeaderRepoHash); got != "" {
		t.Fatalf("demo mode must omit %s, got %q", HeaderRepoHash, got)
	}
}
