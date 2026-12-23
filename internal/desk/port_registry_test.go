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
	"vernier/internal/projectid"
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
	if got := projectid.CanonicalRepoFullName(wtDir); got != filepath.Base(rootMain) {
		t.Fatalf("worktree name = %q, want main root name", got)
	}
	if err := exec.Command("git", "-C", repo, "remote", "add", "origin", "git@work:team/sub/project.git").Run(); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{repo, subDir, wtDir, symlinkDir} {
		if got := projectid.CanonicalRepoFullName(dir); got != "team/sub/project" {
			t.Fatalf("full name for %s = %q", dir, got)
		}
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
	if rec.ProjectID != "proj-b" || rec.ProjectName != filepath.Base(canonical) || rec.RepoFullName != rec.ProjectName ||
		rec.RepoName != rec.ProjectName || rec.RepoHost != "" || len(rec.Repos) != 1 || rec.Repos[0].RepoHash != wantHash {
		t.Fatalf("wrong identity without origin: %+v", rec)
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
	if got := rec.Header().Get("X-VRN-Repo-Full-Name"); got != filepath.Base(repo) {
		t.Fatalf("project mode without origin returned %q", got)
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
	if got := recDemo.Header().Get("X-VRN-Repo-Full-Name"); got != "" {
		t.Fatalf("demo mode leaked repository name %q", got)
	}
}

func TestRegisterRuntimePortInDirProjectMetadata(t *testing.T) {
	const id = "b6837244-b5df-4f4e-9f22-8af7bef5f48b"
	const name = "Orders International"
	const slug = "orders-international-8eac7c9f"
	home, ports := t.TempDir(), t.TempDir()
	data := filepath.Join(home, ".vernier", "projects", slug)
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("VRN_DATA_DIR", data)
	t.Setenv("VRN_PROJECTS_FILE", "")
	entries, err := json.Marshal([]branches.ProjectEntry{{ID: id, Name: name, Port: 8795}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".vernier", "projects.json"), entries, 0o600); err != nil {
		t.Fatal(err)
	}

	main, other, clone := initPortRegistryTestRepo(t), initPortRegistryTestRepo(t), initPortRegistryTestRepo(t)
	for root, origin := range map[string]string{
		main:  "https://test-user:test-password@bb.example/scm/PLAT/orders.git?key=test-query#test-fragment",
		other: "git@corp:team/sub/tools.git",
		clone: "ssh://git@bb.example:7999/PLAT/orders.git",
	} {
		if err := exec.Command("git", "-C", root, "remote", "add", "origin", origin).Run(); err != nil {
			t.Fatal(err)
		}
	}
	app := &App{
		project:  "primary",
		identity: branches.ProjectIdentity{ProjectID: id},
		repos: map[string]gitcheck.Repository{
			"primary": {Path: main}, "additional": {Path: other}, "alias": {Path: main}, "missing": {}, "clone": {Path: clone},
		},
	}
	cleanup := app.RegisterRuntimePortInDir(ports, 8795)
	defer cleanup()
	root := CanonicalRepoRoot(main)
	hash := RepoRootHash(root)
	raw, err := os.ReadFile(filepath.Join(ports, hash[:16]+".json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"test-user", "test-password", "test-query", "test-fragment"} {
		if strings.Contains(string(raw), marker) {
			t.Fatalf("registry leaked URL component %q", marker)
		}
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"project_id": id, "project_name": name, "project_slug": slug, "data_dir": projectid.CleanPath(data),
		"repo": root, "repo_hash": hash, "repo_full_name": "PLAT/orders", "repo_name": "orders", "repo_host": "bb.example",
	} {
		if got := fields[key]; got != want {
			t.Errorf("%s = %v, want %q", key, got, want)
		}
	}
	repos, ok := fields["repos"].([]any)
	if !ok || len(repos) != 3 {
		t.Fatalf("expected three distinct roots, got %v", fields["repos"])
	}
	primary, _ := repos[0].(map[string]any)
	for _, key := range []string{"repo", "repo_hash", "repo_full_name", "repo_name", "repo_host"} {
		if primary[key] != fields[key] {
			t.Errorf("primary repository disagrees on %s: %v", key, primary)
		}
	}
	second, _ := repos[1].(map[string]any)
	if second["repo_hash"] != RepoRootHash(CanonicalRepoRoot(other)) || second["repo_full_name"] != "team/sub/tools" ||
		second["repo_name"] != "tools" || second["repo_host"] != "corp" {
		t.Fatalf("wrong secondary repository: %v", second)
	}
	third, _ := repos[2].(map[string]any)
	if third["repo_hash"] != RepoRootHash(CanonicalRepoRoot(clone)) || third["repo_full_name"] != primary["repo_full_name"] {
		t.Fatalf("expected a separate checkout with the same full name, got %v", third)
	}

	handler := branchesFor(app).WithProjectIdentityHeader(http.NotFoundHandler())
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	for key, want := range map[string]string{
		"X-VRN-Project-ID": id, "X-VRN-Repo-Hash": hash, "X-VRN-Repo-Full-Name": "PLAT/orders",
	} {
		if got := response.Header().Get(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestPortRegistryProjectSlugFallback(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("VRN_DATA_DIR", "")
	t.Setenv("VRN_PROJECTS_FILE", "")
	for name, slug := range map[string]string{"Very Long Project Name": "very-long-project-name", "+++": "proj-b"} {
		root := filepath.Join(t.TempDir(), name)
		if err := os.Mkdir(root, 0o700); err != nil {
			t.Fatal(err)
		}
		app := &App{project: "proj-b", repos: map[string]gitcheck.Repository{"proj-b": {Path: root}}}
		ports := t.TempDir()
		cleanup := app.RegisterRuntimePortInDir(ports, 8795)
		defer cleanup()
		hash := RepoRootHash(CanonicalRepoRoot(root))
		raw, err := os.ReadFile(filepath.Join(ports, hash[:16]+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var rec RuntimePortRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			t.Fatal(err)
		}
		if rec.ProjectName != name || rec.ProjectSlug != slug || rec.RepoFullName != name {
			t.Fatalf("incorrect project metadata for %q: %+v", name, rec)
		}
	}
}

func TestPortRegistryUsesOpenProjectDataDir(t *testing.T) {
	data, ports := newTempDeskDir(t, "vrn-port-"), t.TempDir()
	repo := initPortRegistryTestRepo(t)
	app := identityProject(t, data, repo)
	defer app.Close()
	t.Setenv("VRN_DATA_DIR", t.TempDir())
	cleanup := app.RegisterRuntimePortInDir(ports, 8796)
	defer cleanup()
	hash := RepoRootHash(CanonicalRepoRoot(repo))
	raw, err := os.ReadFile(filepath.Join(ports, hash[:16]+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var record RuntimePortRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	if record.DataDir != projectid.CleanPath(data) || record.ProjectID == "" || record.ProjectID != app.identity.ProjectID {
		t.Fatalf("wrong local Desk data directory or project ID: %+v", record)
	}
}
