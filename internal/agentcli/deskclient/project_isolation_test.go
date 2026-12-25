package deskclient_test

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"vernier/internal/agentcli/deskclient"
)

func CanonicalGitRepoRoot(dir string) (string, bool) { return deskclient.CanonicalGitRepoRoot(dir) }
func RepoRootHash(root string) string                { return deskclient.RepoRootHash(root) }
func LookupLiveRepoPort(dir string) (int, bool)      { return deskclient.LookupLiveRepoPort(dir) }
func ResolveAutoClientPort(cwd string, explicitPort int, portExplicit bool) int {
	return deskclient.PortLookup(deskclient.LookupLiveRepoPort).ResolveAutoClientPort(cwd, explicitPort, portExplicit)
}

func initIsolationGitRepo(t *testing.T) string {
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
	run("commit", "--allow-empty", "-m", "test: baseline")
	return repo
}

func writeTestRuntimePortFile(t *testing.T, portsDir, canonicalRoot string, port, pid int) {
	t.Helper()
	if err := os.MkdirAll(portsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	hash := RepoRootHash(canonicalRoot)
	raw, err := json.Marshal(deskclient.RuntimePortRecord{
		Repo:     canonicalRoot,
		RepoHash: hash,
		Port:     port,
		PID:      pid,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(portsDir, hash[:16]+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func deadProcessPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start true: %v", err)
	}
	pid := cmd.Process.Pid
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait true: %v", err)
	}
	return pid
}

func TestProjectIsolationCanonicalRootAndLookup(t *testing.T) {
	repo := initIsolationGitRepo(t)
	subDir := filepath.Join(repo, "internal", "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wtDir := filepath.Join(repo, ".worktrees", "wt-1")
	cmd := exec.Command("git", "-C", repo, "worktree", "add", "-b", "feat/wt-1", wtDir, "HEAD")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	nonGit := t.TempDir()

	rootMain, okMain := CanonicalGitRepoRoot(repo)
	rootSub, okSub := CanonicalGitRepoRoot(subDir)
	rootWT, okWT := CanonicalGitRepoRoot(wtDir)
	if !okMain || !okSub || !okWT {
		t.Fatalf("expected git roots: main=%v sub=%v wt=%v", okMain, okSub, okWT)
	}
	if rootSub != rootMain || rootWT != rootMain {
		t.Fatalf("canonical roots mismatch: main=%q sub=%q wt=%q", rootMain, rootSub, rootWT)
	}
	if _, ok := CanonicalGitRepoRoot(nonGit); ok {
		t.Fatal("expected non-git dir to return ok=false")
	}

	portsDir := filepath.Join(t.TempDir(), "ports")
	t.Setenv("VRN_RUNTIME_PORTS_DIR", portsDir)

	// Live PID resolves from main repo, subdirectory, and worktree.
	writeTestRuntimePortFile(t, portsDir, rootMain, 8795, os.Getpid())
	for label, dir := range map[string]string{"main": repo, "sub": subDir, "wt": wtDir} {
		gotPort, ok := LookupLiveRepoPort(dir)
		if !ok || gotPort != 8795 {
			t.Fatalf("LookupLiveRepoPort(%s) = (%d, %v), want (8795, true)", label, gotPort, ok)
		}
	}

	// Stale (dead) PID is ignored.
	writeTestRuntimePortFile(t, portsDir, rootMain, 8795, deadProcessPID(t))
	if gotPort, ok := LookupLiveRepoPort(repo); ok || gotPort != 0 {
		t.Fatalf("stale PID must be ignored, got (%d, %v)", gotPort, ok)
	}

	// Hash mismatch inside file is ignored.
	hash := RepoRootHash(rootMain)
	badRaw, _ := json.Marshal(deskclient.RuntimePortRecord{
		Repo:     rootMain,
		RepoHash: strings.Repeat("0", 64),
		Port:     8795,
		PID:      os.Getpid(),
	})
	if err := os.WriteFile(filepath.Join(portsDir, hash[:16]+".json"), badRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	if gotPort, ok := LookupLiveRepoPort(repo); ok || gotPort != 0 {
		t.Fatalf("hash mismatch must be ignored, got (%d, %v)", gotPort, ok)
	}
}

func TestProjectIsolationResolveAutoClientPortPriority(t *testing.T) {
	repo := initIsolationGitRepo(t)
	wtDir := filepath.Join(repo, ".worktrees", "wt-prio")
	cmd := exec.Command("git", "-C", repo, "worktree", "add", "-b", "feat/wt-prio", wtDir, "HEAD")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	rootMain, ok := CanonicalGitRepoRoot(repo)
	if !ok {
		t.Fatal("expected canonical root")
	}

	portsDir := filepath.Join(t.TempDir(), "ports")
	t.Setenv("VRN_RUNTIME_PORTS_DIR", portsDir)
	t.Setenv("VRN_PORT", "")

	// 5. No silent fallback to 8791 when nothing is configured.
	if got := ResolveAutoClientPort(wtDir, 8791, false); got != 0 {
		t.Fatalf("unresolved port = %d, want 0", got)
	}

	// A live registration overrides the default, even from a linked worktree.
	writeTestRuntimePortFile(t, portsDir, rootMain, 8794, os.Getpid())
	if got := ResolveAutoClientPort(wtDir, 8791, false); got != 8794 {
		t.Fatalf("runtime registry port = %d, want 8794", got)
	}

	// A stale marker in the main repository must not shadow a live Desk.
	if err := os.MkdirAll(filepath.Join(repo, ".vernier"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".vernier", "port"), []byte("8793\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ResolveAutoClientPort(wtDir, 8791, false); got != 8794 {
		t.Fatalf("registry with stale marker = %d, want 8794", got)
	}
	writeTestRuntimePortFile(t, portsDir, rootMain, 8794, deadProcessPID(t))
	if got := ResolveAutoClientPort(wtDir, 8791, false); got != 8793 {
		t.Fatalf(".vernier/port = %d, want 8793", got)
	}

	// 2. VRN_PORT overrides .vernier/port and runtime registry.
	writeTestRuntimePortFile(t, portsDir, rootMain, 8794, os.Getpid())
	t.Setenv("VRN_PORT", "8792")
	if got := ResolveAutoClientPort(wtDir, 8791, false); got != 8792 {
		t.Fatalf("VRN_PORT = %d, want 8792", got)
	}

	// 1. Explicit -port overrides VRN_PORT, .vernier/port, and runtime registry.
	if got := ResolveAutoClientPort(wtDir, 8799, true); got != 8799 {
		t.Fatalf("explicit -port = %d, want 8799", got)
	}
}

func isolatedRegistry(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VRN_CONFIG_DIR", filepath.Join(home, "config"))
	for _, key := range []string{"VRN_RUNTIME_PORTS_DIR", "VRN_SERVER_URL", "VRN_PROJECT", "VRN_REPO", "VRN_PROFILE", "VRN_PORT", "VRN_TOKEN", "VRN_OPERATOR_TOKEN", "VRN_DATA_DIR"} {
		t.Setenv(key, "")
	}
	dir := filepath.Join(home, ".vernier", "runtime", "ports")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func runtimeRecord(t *testing.T, project string, port int) deskclient.RuntimePortRecord {
	t.Helper()
	root, ok := CanonicalGitRepoRoot(initIsolationGitRepo(t))
	if !ok {
		t.Fatal("git root")
	}
	return deskclient.RuntimePortRecord{
		Repo: root, RepoHash: RepoRootHash(root), Port: port, PID: os.Getpid(),
		ProjectID: "id-" + project, ProjectName: "Project " + project, ProjectSlug: project,
		RepoFullName: "group/team/service", RepoName: "service",
	}
}

func publishRecord(t *testing.T, dir string, record deskclient.RuntimePortRecord) string {
	t.Helper()
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, record.RepoHash[:16]+".json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLiveDeskSelectorsAndCheckoutIdentity(t *testing.T) {
	dir := isolatedRegistry(t)
	a, b := runtimeRecord(t, "alpha", 9211), runtimeRecord(t, "beta", 9212)
	b.Repos = []deskclient.RuntimeRepo{{RepoFullName: "org/secondary", RepoName: "secondary"}}
	publishRecord(t, dir, a)
	publishRecord(t, dir, b)
	outside := t.TempDir()
	wt := filepath.Join(t.TempDir(), "linked")
	if out, err := exec.Command("git", "-C", b.Repo, "worktree", "add", "--detach", wt).CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v %s", err, out)
	}
	for _, tc := range []struct {
		opts deskclient.TargetOptions
		want deskclient.RuntimePortRecord
	}{
		{deskclient.TargetOptions{CWD: a.Repo}, a},
		{deskclient.TargetOptions{CWD: wt}, b},
		{deskclient.TargetOptions{CWD: outside, Project: b.ProjectName}, b},
		{deskclient.TargetOptions{CWD: outside, Project: a.ProjectID}, a},
		{deskclient.TargetOptions{CWD: a.Repo, Project: b.ProjectSlug, Repo: b.RepoFullName}, b},
		{deskclient.TargetOptions{CWD: outside, Repo: b.RepoHash}, b},
		{deskclient.TargetOptions{CWD: outside, Repo: "org/secondary"}, b},
	} {
		got, err := deskclient.ResolveTarget(tc.opts)
		if err != nil || got.PortPinned || got.Port != tc.want.Port || got.RepoHash != tc.want.RepoHash || got.ProjectID != tc.want.ProjectID {
			t.Fatalf("selector %+v: port=%d, hash=%q, project=%q, pinned=%v, err=%v", tc.opts, got.Port, got.RepoHash, got.ProjectID, got.PortPinned, err)
		}
	}
	clone := initIsolationGitRepo(t)
	if out, err := exec.Command("git", "-C", clone, "remote", "add", "origin", "git@alias:group/team/service.git").CombinedOutput(); err != nil {
		t.Fatalf("add origin: %v %s", err, out)
	}
	for _, opts := range []deskclient.TargetOptions{
		{CWD: outside, Repo: a.RepoFullName}, {CWD: outside, Repo: "service"}, {CWD: clone},
	} {
		_, err := deskclient.ResolveTarget(opts)
		if err == nil {
			t.Fatal("ambiguous selector fell through to a port")
		}
		for _, detail := range []string{"ambiguous", a.ProjectName, b.ProjectSlug, a.RepoFullName, a.Repo, b.Repo, "9211", "9212"} {
			if !strings.Contains(err.Error(), detail) {
				t.Fatalf("missing candidate detail %q in %v", detail, err)
			}
		}
	}
	if _, err := deskclient.ResolveTarget(deskclient.TargetOptions{Project: "alpha", Repo: "org/secondary"}); err == nil {
		t.Fatal("selectors must match the same Desk")
	}
	a.RepoFullName = "other/team/service"
	publishRecord(t, dir, a)
	got, err := deskclient.ResolveTarget(deskclient.TargetOptions{CWD: clone})
	if err != nil || got.Port != b.Port {
		t.Fatalf("origin name did not beat short name: port=%d, err=%v", got.Port, err)
	}
	t.Setenv("VRN_PROJECT", a.ProjectSlug)
	t.Setenv("VRN_REPO", a.RepoFullName)
	got, err = deskclient.ResolveTarget(deskclient.TargetOptions{CWD: wt})
	if err != nil || got.Port != a.Port {
		t.Fatalf("env selectors: port=%d, err=%v", got.Port, err)
	}
	t.Setenv("VRN_PORT", "9377")
	got, err = deskclient.ResolveTarget(deskclient.TargetOptions{Project: "missing"})
	if err != nil || !got.PortPinned || got.Port != 9377 {
		t.Fatalf("pinned env port: port=%d, err=%v", got.Port, err)
	}
}

func TestLiveDeskRejectsUnsafeRegistry(t *testing.T) {
	dir := isolatedRegistry(t)
	rec := runtimeRecord(t, "alpha", 9213)
	path := publishRecord(t, dir, rec)
	rejected := func() {
		t.Helper()
		if _, err := deskclient.ResolveTarget(deskclient.TargetOptions{Project: "alpha"}); err == nil {
			t.Fatal("unsafe registration accepted")
		}
	}
	for _, tc := range []struct {
		path         string
		unsafe, safe os.FileMode
	}{{dir, 0755, 0700}, {path, 0644, 0600}} {
		if err := os.Chmod(tc.path, tc.unsafe); err != nil {
			t.Fatal(err)
		}
		rejected()
		if err := os.Chmod(tc.path, tc.safe); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(path, path+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".real", path); err != nil {
		t.Fatal(err)
	}
	rejected()
	nested := filepath.Join(rec.Repo, "ports")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	publishRecord(t, nested, rec)
	t.Setenv("VRN_RUNTIME_PORTS_DIR", nested)
	rejected()
}

func TestDeskRejectsAmbiguousSecondaryCheckout(t *testing.T) {
	dir := isolatedRegistry(t)
	a, b := runtimeRecord(t, "alpha", 9211), runtimeRecord(t, "beta", 9212)
	b.Repos = []deskclient.RuntimeRepo{{Repo: a.Repo, RepoHash: a.RepoHash}}
	publishRecord(t, dir, b)
	opts := deskclient.TargetOptions{CWD: a.Repo}
	if got, err := deskclient.ResolveTarget(opts); err != nil || got.Port != b.Port {
		t.Fatalf("secondary checkout resolved to %d: %v", got.Port, err)
	}
	publishRecord(t, dir, a)
	if _, err := deskclient.ResolveTarget(opts); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("conflicting primary and secondary checkout: %v", err)
	}
	if _, ok := LookupLiveRepoPort(a.Repo); ok {
		t.Fatal("legacy lookup picked one of two matching Desks")
	}
}

func TestOperatorTokenUsesOnlyValidatedDataDir(t *testing.T) {
	dir := isolatedRegistry(t)
	rec := runtimeRecord(t, "alpha", 9200)
	base := filepath.Join(os.Getenv("HOME"), ".vernier")
	valid := filepath.Join(base, "projects", "alpha")
	token := strings.Repeat("x", 40)
	write := func(dir, value string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "operator.token"), []byte(value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(base, strings.Repeat("g", 40))
	write(valid, token)
	check := func(actor, dataDir, want string) {
		t.Helper()
		rec.DataDir = dataDir
		publishRecord(t, dir, rec)
		client, err := deskclient.ResolveClient(deskclient.TargetOptions{Project: rec.ProjectID, Actor: actor})
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		if client.Bearer != want {
			t.Fatalf("incorrect credential for actor %s and directory %q", actor, dataDir)
		}
	}
	check("operator", valid, token)
	check("agent", valid, "")
	t.Chdir(rec.Repo)
	if deskclient.LocalOperatorToken() != token {
		t.Fatal("legacy operator loader missed the selected project")
	}
	t.Setenv("VRN_PORT", "9200")
	if deskclient.LocalOperatorToken() != token {
		t.Fatal("pinned port lost its project credential")
	}
	t.Setenv("VRN_PORT", "")
	outside := t.TempDir()
	write(outside, token)
	check("operator", outside, "")
	check("operator", valid+"/../alpha", "")
	check("operator", filepath.Join(base, "missing"), "")
	link := filepath.Join(base, "link")
	if err := os.Symlink(valid, link); err != nil {
		t.Fatal(err)
	}
	check("operator", link, "")
	if err := os.Chmod(filepath.Join(valid, "operator.token"), 0644); err != nil {
		t.Fatal(err)
	}
	check("operator", valid, "")
	if err := os.Rename(filepath.Join(valid, "operator.token"), filepath.Join(valid, "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "operator.token"), filepath.Join(valid, "operator.token")); err != nil {
		t.Fatal(err)
	}
	check("operator", valid, "")
}

func TestAutoPortMismatchRebindsOnce(t *testing.T) {
	dir := isolatedRegistry(t)
	rec := runtimeRecord(t, "beta", 0)
	var firstHits, secondHits atomic.Int32
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		firstHits.Add(1)
		w.Header().Set(deskclient.HeaderRepoHash, strings.Repeat("f", 64))
	}))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		secondHits.Add(1)
		w.Header().Set(deskclient.HeaderRepoHash, rec.RepoHash)
		w.Header().Set(deskclient.HeaderProjectID, rec.ProjectID)
	}))
	defer second.Close()
	rec.Port = first.Listener.Addr().(*net.TCPAddr).Port
	publishRecord(t, dir, rec)
	c, err := deskclient.ResolveClient(deskclient.TargetOptions{Project: rec.ProjectSlug, CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if !c.AutoPort || c.Origin != first.URL {
		t.Fatal("selector must be automatic")
	}
	pinned := deskclient.NewLocalClient(rec.Port, "agent", true)
	defer pinned.Close()
	rec.Port = second.Listener.Addr().(*net.TCPAddr).Port
	publishRecord(t, dir, rec)
	res, err := c.DoDesk(t.Context(), http.MethodGet, "/api/state", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if c.Origin != second.URL || firstHits.Load() != 1 || secondHits.Load() != 1 {
		t.Fatal("expected exactly one rebind to the selected Desk")
	}
	t.Chdir(rec.Repo)
	if _, err := pinned.DoDesk(t.Context(), http.MethodGet, "/api/state", nil, ""); !errors.Is(err, deskclient.ErrProjectIsolationMismatch) || pinned.Origin != first.URL || secondHits.Load() != 1 {
		t.Fatalf("pinned Desk moved or hid the mismatch: %v", err)
	}
}

func TestOperatorRebindKeepsSelectedProject(t *testing.T) {
	dir := isolatedRegistry(t)
	a, b := runtimeRecord(t, "alpha", 9201), runtimeRecord(t, "beta", 9202)
	writeToken := func(name string) string {
		t.Helper()
		path := filepath.Join(os.Getenv("HOME"), ".vernier", "projects", name)
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "operator.token"), []byte(strings.Repeat(name, 40)), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	a.DataDir, b.DataDir = writeToken("a"), writeToken("b")
	publishRecord(t, dir, a)
	publishRecord(t, dir, b)
	t.Chdir(a.Repo)
	c, err := deskclient.ResolveClient(deskclient.TargetOptions{Project: b.ProjectSlug, Actor: "operator"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.Bearer != strings.Repeat("b", 40) {
		t.Fatal("selected project did not supply the credential")
	}
	b.Port, b.DataDir = 9203, writeToken("c")
	publishRecord(t, dir, b)
	if !c.TryReResolvePort() || c.Bearer != strings.Repeat("c", 40) {
		t.Fatal("rebind did not refresh the credential for the selected project")
	}
	b.Port, b.ProjectID = 9204, "foreign-project"
	publishRecord(t, dir, b)
	if c.TryReResolvePort() || c.Origin != deskclient.LocalBaseURL(9203) {
		t.Fatal("project identity changed during rebind")
	}
	b.Port = a.Port
	publishRecord(t, dir, b)
	if _, err := deskclient.ResolveClient(deskclient.TargetOptions{Port: a.Port, PortExplicit: true, Actor: "operator"}); err == nil {
		t.Fatal("ambiguous data_dir for pinned port")
	}
}

func TestResolveTargetAndClientNoSilent8791Fallback(t *testing.T) {
	dir := isolatedRegistry(t)
	repo := initIsolationGitRepo(t)
	root, ok := CanonicalGitRepoRoot(repo)
	if !ok {
		t.Fatal("expected canonical git root")
	}
	t.Chdir(repo)

	// 1. Missing runtime port record returns ErrNoLiveDesk with repo & ports dir diagnostics.
	if _, err := deskclient.ResolveTarget(deskclient.TargetOptions{CWD: repo}); !errors.Is(err, deskclient.ErrNoLiveDesk) ||
		!strings.Contains(err.Error(), root) || !strings.Contains(err.Error(), dir) || strings.Contains(err.Error(), ":8791") {
		t.Fatalf("ResolveTarget(missing) = %v, want ErrNoLiveDesk with repo and ports dir", err)
	}
	if _, err := deskclient.ResolveClient(deskclient.TargetOptions{CWD: repo}); !errors.Is(err, deskclient.ErrNoLiveDesk) {
		t.Fatalf("ResolveClient(missing) = %v, want ErrNoLiveDesk", err)
	}
	c := deskclient.LocalWithActor(deskclient.DefaultPort, "agent")
	defer c.Close()
	if !errors.Is(c.ConfigErr, deskclient.ErrNoLiveDesk) || c.IsRemote() || c.EffectiveBaseURL() != "" {
		t.Fatalf("LocalWithActor(missing) = {ConfigErr:%v Remote:%v BaseURL:%q}", c.ConfigErr, c.IsRemote(), c.EffectiveBaseURL())
	}
	if _, err := c.DoDesk(t.Context(), http.MethodGet, "/api/state", nil, ""); !errors.Is(err, deskclient.ErrNoLiveDesk) {
		t.Fatalf("DoDesk(missing) = %v, want ErrNoLiveDesk", err)
	}

	// 2. Non-git directory and stale PID also fail honestly without 8791 fallback.
	nonGit := t.TempDir()
	if _, err := deskclient.ResolveTarget(deskclient.TargetOptions{CWD: nonGit}); !errors.Is(err, deskclient.ErrNoLiveDesk) || !strings.Contains(err.Error(), dir) {
		t.Fatalf("ResolveTarget(non-git) = %v, want ErrNoLiveDesk", err)
	}
	writeTestRuntimePortFile(t, dir, root, 8793, deadProcessPID(t))
	if _, err := deskclient.ResolveTarget(deskclient.TargetOptions{CWD: repo}); !errors.Is(err, deskclient.ErrNoLiveDesk) {
		t.Fatalf("ResolveTarget(stale PID) = %v, want ErrNoLiveDesk", err)
	}

	// 3. Live dynamic port (8793) resolves cleanly; explicit --port 8791 and VRN_PORT still work.
	writeTestRuntimePortFile(t, dir, root, 8793, os.Getpid())
	got, err := deskclient.ResolveTarget(deskclient.TargetOptions{CWD: repo})
	if err != nil || got.Port != 8793 || got.PortPinned {
		t.Fatalf("ResolveTarget(live 8793) = %+v, err=%v", got, err)
	}
	got, err = deskclient.ResolveTarget(deskclient.TargetOptions{CWD: nonGit, Port: 8791, PortExplicit: true})
	if err != nil || got.Port != 8791 || !got.PortPinned {
		t.Fatalf("ResolveTarget(explicit 8791) = %+v, err=%v", got, err)
	}
	t.Setenv("VRN_PORT", "8791")
	got, err = deskclient.ResolveTarget(deskclient.TargetOptions{CWD: nonGit})
	if err != nil || got.Port != 8791 || !got.PortPinned {
		t.Fatalf("ResolveTarget(VRN_PORT=8791) = %+v, err=%v", got, err)
	}
}
