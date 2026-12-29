package hooks

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/gitcheck"
	"vernier/internal/hook"
)

type subdirPreToolMock struct {
	mu                       sync.Mutex
	repoHash, phase, verdict string
	noBinding                bool
	allowedPaths, lastPaths  []string
	bindingCalls, checkCalls int
}

func (s *subdirPreToolMock) setAllowed(p ...string) { s.mu.Lock(); s.allowedPaths = p; s.mu.Unlock() }
func (s *subdirPreToolMock) setStop(noBind bool, phase, verdict string) {
	s.mu.Lock()
	s.noBinding, s.phase, s.verdict = noBind, phase, verdict
	s.mu.Unlock()
}

func newSubdirPreToolServer(t *testing.T, root string, state *subdirPreToolMock) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.mu.Lock()
		defer state.mu.Unlock()
		if state.repoHash != "" {
			w.Header().Set(deskclient.HeaderRepoHash, state.repoHash)
		}
		switch r.URL.Path {
		case "/api/hook/binding":
			state.bindingCalls++
			if state.noBinding {
				_ = json.NewEncoder(w).Encode(map[string]any{"rev": 3, "project": "demo", "repo_root": root, "bindings": []any{}})
				return
			}
			item := map[string]any{
				"run_id": 55, "task_id": "task-55", "task_key": "VRN-55", "task_number": 55,
				"part": "R1", "plan": 1, "phase": cmp.Or(state.phase, "implement"), "verdict": cmp.Or(state.verdict, "approve"), "part_state": "missing",
				"allowed_paths": state.allowedPaths, "worktree_path": root,
				"branch": "feat/vrn-55", "base_sha": strings.Repeat("a", 40), "holder": "worker-55",
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"rev": 3, "project": "demo", "repo_root": root, "binding": item, "bindings": []any{item}})
		case "/api/check-write":
			state.checkCalls++
			var req struct {
				Rev, Run   int64
				Part, Root string
				Paths      []string
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			state.lastPaths = append([]string(nil), req.Paths...)
			if err := gitcheck.CheckWritePaths(req.Root, state.allowedPaths, req.Paths); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"detail": err.Error()})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"allowed": true, "rev": req.Rev, "run": req.Run, "part": req.Part})
		case "/api/check-outcome":
			var req struct {
				Checks []any `json:"checks"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(map[string]any{"recorded": len(req.Checks), "passed": true, "rev": 3, "run": 55, "part": "R1"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}
func resolvedTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		return r
	}
	return dir
}
func mustWriteHookFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
func hookDeskPort(t *testing.T, srv *httptest.Server) int {
	t.Helper()
	port, err := strconv.Atoi(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))
	if err != nil {
		t.Fatal(err)
	}
	return port
}
func TestHookCmdRoutesBindingAndWriteByEventWorkDir(t *testing.T) {
	workspace, _ := initHookGitWorktree(t)
	repo, _ := initHookGitWorktree(t)
	t.Chdir(workspace)
	ports := setupIsolatedHookPorts(t)
	var workspaceRequests atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		workspaceRequests.Add(1)
		http.Error(w, "wrong desk", http.StatusForbidden)
	}))
	defer other.Close()
	cwdPort := hookDeskPort(t, other)
	if err := os.Mkdir(filepath.Join(workspace, ".vernier"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, ".vernier", "port"), []byte(strconv.Itoa(cwdPort)), 0o600); err != nil {
		t.Fatal(err)
	}
	state := &subdirPreToolMock{repoHash: deskclient.RepoRootHash(repo), allowedPaths: []string{"app.go"}}
	target := newSubdirPreToolServer(t, repo, state)
	repoHash := registerHookRuntimePort(t, ports, repo, target)
	if repoHash == "" {
		t.Fatal("empty repoHash")
	}
	for _, tc := range []struct {
		name, dir string
		port      int
		mismatch  bool
	}{
		{"auto", "", deskclient.DefaultPort, false},
		{"preselected cwd port", "", cwdPort, false},
		{"dir overrides event", repo, deskclient.DefaultPort, false},
		{"wrong repository", "", deskclient.DefaultPort, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspaceRequests.Store(0)
			state.mu.Lock()
			state.lastPaths = nil
			state.repoHash = repoHash
			if tc.mismatch {
				state.repoHash = deskclient.RepoRootHash(workspace)
			}
			state.mu.Unlock()
			c := deskclient.Local(tc.port)
			defer c.Close()
			if c.Origin != other.URL {
				t.Fatalf("initial desk = %s, want %s", c.Origin, other.URL)
			}
			args := []string{"-harness", "agy", "-event", "pre_tool", "-task", "VRN-55"}
			eventDir := repo
			if tc.dir != "" {
				args = append(args, "-dir", tc.dir)
				eventDir = workspace
			}
			input := `{"cwd":` + strconv.Quote(eventDir) + `,"toolName":"edit_file","toolInput":{"Path":"app.go"}}`
			var out bytes.Buffer
			if err := Cmd(t.Context(), c, args, strings.NewReader(input), &out); err != nil {
				t.Fatal(err)
			}
			state.mu.Lock()
			defer state.mu.Unlock()
			if n := workspaceRequests.Load(); n != 0 {
				t.Fatalf("sent %d requests to the workspace Desk", n)
			}
			if tc.mismatch {
				if len(state.lastPaths) != 0 || !strings.Contains(out.String(), `"decision":"deny"`) || !strings.Contains(out.String(), deskclient.ErrProjectIsolationMismatch.Error()) {
					t.Fatalf("wrong hash: paths=%v, result=%s", state.lastPaths, out.String())
				}
			} else if len(state.lastPaths) != 1 || !strings.Contains(out.String(), `"decision":"allow"`) {
				t.Fatalf("target paths=%v, result=%s", state.lastPaths, out.String())
			}
		})
	}
}

func TestHookKeepsRemoteAndPinnedTargets(t *testing.T) {
	t.Chdir(t.TempDir())
	eventDir := t.TempDir()
	t.Setenv("VRN_PORT", "")
	origin := deskclient.LocalBaseURL(18998)
	c := deskclient.Client{Origin: origin, BaseURL: origin}
	if needsHookResolution(c, eventDir) {
		t.Fatal("explicit client was treated as automatic")
	}
	c.AutoPort = true
	c.Remote = true
	if needsHookResolution(c, eventDir) {
		t.Fatal("remote client on a loopback tunnel was treated as local")
	}
	c.Remote = false
	t.Setenv("VRN_PORT", "18998")
	if needsHookResolution(c, eventDir) {
		t.Fatal("VRN_PORT must take priority over the event directory")
	}
}

func TestPreToolCheckSubdirWorkDirPreservesCwdForShellAndWriteTools(t *testing.T) {
	root := resolvedTempDir(t)
	webDir := filepath.Join(root, "web")
	mustWriteHookFile(t, filepath.Join(webDir, "src", "App.tsx"), "export {}\n")
	state := &subdirPreToolMock{allowedPaths: []string{"web/src/App.tsx"}}
	srv := newSubdirPreToolServer(t, root, state)
	c := deskclient.Client{Origin: srv.URL, Actor: "agent", HTTP: srv.Client()}
	// 1. Shell write inside subdir resolves relative path from webDir against bound root.
	res, err := PreToolCheck(t.Context(), c, webDir, "", "", "", 0, hook.HookEvent{Event: hook.EventPreTool, ToolName: "run_command", Command: "echo '// ok' >> src/App.tsx"})
	if err != nil || !res.Allowed {
		t.Fatalf("expected subdir shell write to web/src/App.tsx allowed, got res=%+v err=%v", res, err)
	}
	// 2. Shell write inside subdir to root-named file is denied when only root file is allowed.
	state.setAllowed("allowed.go")
	res, err = PreToolCheck(t.Context(), c, webDir, "", "", "", 0, hook.HookEvent{Event: hook.EventPreTool, ToolName: "run_command", Command: "echo '// x' > allowed.go"})
	if err != nil || res.Allowed {
		t.Fatalf("expected subdir shell write to web/allowed.go denied, got res=%+v err=%v", res, err)
	}
	// 3. Write/Edit tool with relative FilePath in subdir rebases against bound.Root unconditionally.
	state.setAllowed("web/src/App.tsx")
	for _, fp := range []string{"src/App.tsx", "./src/App.tsx"} {
		res, err = PreToolCheck(t.Context(), c, webDir, "", "", "", 0, hook.HookEvent{Event: hook.EventPreTool, ToolName: "edit_file", FilePaths: []string{fp}})
		if err != nil || !res.Allowed {
			t.Fatalf("expected edit_file %q in subdir allowed, got res=%+v err=%v", fp, res, err)
		}
		state.mu.Lock()
		gotPaths := append([]string(nil), state.lastPaths...)
		state.mu.Unlock()
		wantPath := filepath.Join(root, "web", "src", "App.tsx")
		if len(gotPaths) != 1 || gotPaths[0] != wantPath {
			t.Fatalf("edit_file %q sent paths=%v, want [%q]", fp, gotPaths, wantPath)
		}
	}
	// 4. Write/Edit tool with relative FilePath in subdir is denied when only root-level path is allowed.
	state.setAllowed("src/App.tsx")
	res, err = PreToolCheck(t.Context(), c, webDir, "", "", "", 0, hook.HookEvent{Event: hook.EventPreTool, ToolName: "edit_file", FilePaths: []string{"src/App.tsx"}})
	if err != nil || res.Allowed {
		t.Fatalf("expected edit_file src/App.tsx from web/ denied against root-only scope, got res=%+v err=%v", res, err)
	}
}
func setupIsolatedHookPorts(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	for _, key := range []string{"VRN_PORT", "VRN_SERVER_URL", "VRN_PROJECT", "VRN_REPO", "VRN_PROFILE"} {
		t.Setenv(key, "")
	}
	ports := filepath.Join(t.TempDir(), "ports")
	if err := os.Mkdir(ports, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRN_RUNTIME_PORTS_DIR", ports)
	return ports
}
func registerHookRuntimePort(t *testing.T, portsDir, repo string, srv *httptest.Server) string {
	t.Helper()
	hash := deskclient.RepoRootHash(repo)
	data, err := json.Marshal(deskclient.RuntimePortRecord{Repo: repo, RepoHash: hash, Port: hookDeskPort(t, srv), PID: os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(portsDir, hash[:16]+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return hash
}
func addHookLinkedWorktree(t *testing.T, repo, name, branch string) string {
	t.Helper()
	wtDir := filepath.Join(repo, ".worktrees", name)
	cmd := exec.Command("git", "-C", repo, "-c", "core.hooksPath=/dev/null", "worktree", "add", "-b", branch, wtDir, "HEAD")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	if resolved, err := filepath.EvalSymlinks(wtDir); err == nil {
		wtDir = resolved
	}
	return wtDir
}

func TestPreToolResolvesClientByFilePathsFromOutsideRepo(t *testing.T) {
	outside := resolvedTempDir(t)
	t.Chdir(outside)
	ports := setupIsolatedHookPorts(t)
	repo, _ := initHookGitWorktree(t)
	wt := addHookLinkedWorktree(t, repo, "wt-files", "feat/wt-files")
	mustWriteHookFile(t, filepath.Join(wt, "app.go"), "package app\n")
	state := &subdirPreToolMock{repoHash: deskclient.RepoRootHash(repo), allowedPaths: []string{"app.go", "newsub/"}}
	srv := newSubdirPreToolServer(t, wt, state)
	registerHookRuntimePort(t, ports, repo, srv)
	for _, tc := range []struct {
		name   string
		client func() deskclient.Client
	}{
		{"local auto client", func() deskclient.Client { return deskclient.Local(deskclient.DefaultPort) }},
		{"error client from discovery miss", func() deskclient.Client {
			return deskclient.ErrorClient(errors.New("живой vrn-desk не найден в runtime/ports"), "agent")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := tc.client()
			defer c.Close()
			// 1. Existing allowed file in linked worktree.
			allowedPath := filepath.Join(wt, "app.go")
			res, err := PreToolCheck(t.Context(), c, outside, "", "", "", 0, hook.HookEvent{Event: hook.EventPreTool, ToolName: "edit_file", FilePaths: []string{allowedPath}})
			if err != nil || !res.Allowed {
				t.Fatalf("expected allowedPath permitted, got res=%+v err=%v", res, err)
			}
			state.mu.Lock()
			gotPaths := append([]string(nil), state.lastPaths...)
			state.lastPaths = nil
			state.mu.Unlock()
			if len(gotPaths) != 1 || gotPaths[0] != allowedPath {
				t.Fatalf("check-write paths = %v, want [%q]", gotPaths, allowedPath)
			}
			// 2. New file in non-existent subdir inside allowed_paths.
			newPath := filepath.Join(wt, "newsub", "new.go")
			res, err = PreToolCheck(t.Context(), c, outside, "", "", "", 0, hook.HookEvent{Event: hook.EventPreTool, ToolName: "write_file", FilePaths: []string{newPath}})
			if err != nil || !res.Allowed {
				t.Fatalf("expected newPath in missing subdir permitted, got res=%+v err=%v", res, err)
			}
			// 3. Out-of-scope file in linked worktree is denied by target Desk.
			deniedPath := filepath.Join(wt, "forbidden.go")
			res, err = PreToolCheck(t.Context(), c, outside, "", "", "", 0, hook.HookEvent{Event: hook.EventPreTool, ToolName: "edit_file", FilePaths: []string{deniedPath}})
			if err != nil || res.Allowed {
				t.Fatalf("expected deniedPath rejected, got res=%+v err=%v", res, err)
			}
		})
	}

	// 4. Full Cmd invocation without cwd in stdin JSON:
	parentDir := filepath.Dir(repo)
	t.Chdir(parentDir)
	c := deskclient.Local(deskclient.DefaultPort)
	defer c.Close()
	if got := runHookCmdStr(t, c, "pre_tool", "", `{"toolName":"edit_file","toolInput":{"Path":`+strconv.Quote(filepath.Join(wt, "app.go"))+`}}`); !strings.Contains(got, `"decision":"allow"`) {
		t.Fatalf("expected allow from Cmd edit_file without cwd, got %s", got)
	}
	t.Chdir(outside)
	cOut := deskclient.Local(deskclient.DefaultPort)
	defer cOut.Close()
	if got := runHookCmdStr(t, cOut, "pre_tool", "", `{"toolName":"run_command","toolInput":{"CommandLine":`+strconv.Quote("cd "+wt+" && echo ok >> app.go")+`}}`); !strings.Contains(got, `"decision":"allow"`) {
		t.Fatalf("expected allow from Cmd cd without cwd, got %s", got)
	}
}

func TestPreToolResolvesClientByCdFromOutsideAndOtherRepo(t *testing.T) {
	outside := resolvedTempDir(t)
	ports := setupIsolatedHookPorts(t)
	repoA, _ := initHookGitWorktree(t)
	repoB, _ := initHookGitWorktree(t)
	wtB := addHookLinkedWorktree(t, repoB, "wt-b", "feat/wt-b")
	var repoACheckWrites atomic.Int32
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(deskclient.HeaderRepoHash, deskclient.RepoRootHash(repoA))
		switch r.URL.Path {
		case "/api/hook/binding":
			_ = json.NewEncoder(w).Encode(map[string]any{"rev": 2, "project": "repo-a", "repo_root": repoA, "bindings": []any{}})
		case "/api/check-write":
			repoACheckWrites.Add(1)
			http.Error(w, "wrong desk", http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srvA.Close()
	registerHookRuntimePort(t, ports, repoA, srvA)
	stateB := &subdirPreToolMock{repoHash: deskclient.RepoRootHash(repoB), allowedPaths: []string{"app.go"}}
	srvB := newSubdirPreToolServer(t, wtB, stateB)
	registerHookRuntimePort(t, ports, repoB, srvB)
	for _, tc := range []struct{ name, cwd string }{{"outside repo", outside}, {"other repo with live desk", repoA}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(tc.cwd)
			repoACheckWrites.Store(0)
			c := deskclient.Local(deskclient.DefaultPort)
			defer c.Close()
			// Allowed shell write via cd <wtB>.
			res, err := PreToolCheck(t.Context(), c, tc.cwd, "", "", "", 0, hook.HookEvent{Event: hook.EventPreTool, ToolName: "run_command", Command: "cd " + wtB + " && echo ok >> app.go"})
			if err != nil || !res.Allowed {
				t.Fatalf("expected cd shell write to app.go allowed, got res=%+v err=%v", res, err)
			}
			// Out-of-scope shell write via cd <wtB> is denied.
			res, err = PreToolCheck(t.Context(), c, tc.cwd, "", "", "", 0, hook.HookEvent{Event: hook.EventPreTool, ToolName: "run_command", Command: "cd " + wtB + " && echo bad >> forbidden.go"})
			if err != nil || res.Allowed {
				t.Fatalf("expected cd shell write to forbidden.go denied, got res=%+v err=%v", res, err)
			}
			// FilePaths write into wtB sends /api/check-write to repoB's Desk, never repoA.
			stateB.mu.Lock()
			stateB.lastPaths = nil
			stateB.mu.Unlock()
			targetFile := filepath.Join(wtB, "app.go")
			res, err = PreToolCheck(t.Context(), c, tc.cwd, "", "", "", 0, hook.HookEvent{Event: hook.EventPreTool, ToolName: "edit_file", FilePaths: []string{targetFile}})
			if err != nil || !res.Allowed {
				t.Fatalf("expected edit_file into wtB allowed, got res=%+v err=%v", res, err)
			}
			if n := repoACheckWrites.Load(); n != 0 {
				t.Fatalf("sent %d check-write requests to repoA Desk", n)
			}
			stateB.mu.Lock()
			got := append([]string(nil), stateB.lastPaths...)
			stateB.mu.Unlock()
			if len(got) != 1 || got[0] != targetFile {
				t.Fatalf("repoB check-write paths = %v, want [%q]", got, targetFile)
			}
		})
	}
}

func TestPreToolNoLiveDeskDoesNotFallbackToDefaultPort(t *testing.T) {
	outside := resolvedTempDir(t)
	t.Chdir(outside)
	ports := setupIsolatedHookPorts(t)
	// 1. Bound Vernier repo without live Desk fails closed with honest diagnostic (no 8791 fallback).
	boundRepo, _ := initHookGitWorktree(t)
	mustWriteHookFile(t, filepath.Join(boundRepo, ".vrn", "marker"), "1")
	c := deskclient.Local(deskclient.DefaultPort)
	defer c.Close()
	res, err := PreToolCheck(t.Context(), c, outside, "", "", "", 0, hook.HookEvent{Event: hook.EventPreTool, ToolName: "edit_file", FilePaths: []string{filepath.Join(boundRepo, "app.go")}})
	if err != nil || res.Allowed {
		t.Fatalf("expected fail-closed for bound repo without live Desk, got res=%+v err=%v", res, err)
	}
	if strings.Contains(res.Reason, "8791") || strings.Contains(res.Reason, "connection refused") {
		t.Fatalf("unexpected fallback to 8791 in reason: %q", res.Reason)
	}
	// 2. Unbound non-Vernier repo without live Desk stays fail-open without hitting 8791.
	plainRepo, _ := initHookGitWorktree(t)
	res, err = PreToolCheck(t.Context(), c, outside, "", "", "", 0, hook.HookEvent{Event: hook.EventPreTool, ToolName: "edit_file", FilePaths: []string{filepath.Join(plainRepo, "app.go")}})
	if err != nil || !res.Allowed {
		t.Fatalf("expected fail-open for non-Vernier repo without Desk, got res=%+v err=%v", res, err)
	}
	// 3. Candidate Desk returning wrong X-VRN-Repo-Hash fails closed on isolation mismatch.
	mismatchState := &subdirPreToolMock{repoHash: deskclient.RepoRootHash(outside), allowedPaths: []string{"app.go"}}
	mismatchSrv := newSubdirPreToolServer(t, plainRepo, mismatchState)
	registerHookRuntimePort(t, ports, plainRepo, mismatchSrv)
	res, err = PreToolCheck(t.Context(), c, outside, "", "", "", 0, hook.HookEvent{Event: hook.EventPreTool, ToolName: "edit_file", FilePaths: []string{filepath.Join(plainRepo, "app.go")}})
	if err != nil || res.Allowed || !strings.Contains(res.Reason, deskclient.ErrProjectIsolationMismatch.Error()) {
		t.Fatalf("expected fail-closed isolation mismatch, got res=%+v err=%v", res, err)
	}
}

func TestPreToolRespectsPinnedAndRemoteClientsOnHintDirs(t *testing.T) {
	outside := resolvedTempDir(t)
	t.Chdir(outside)
	ports := setupIsolatedHookPorts(t)
	repo, _ := initHookGitWorktree(t)
	var targetHits atomic.Int32
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer targetSrv.Close()
	registerHookRuntimePort(t, ports, repo, targetSrv)
	pinnedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/hook/binding" {
			_ = json.NewEncoder(w).Encode(map[string]any{"rev": 1, "project": "pinned", "bindings": []any{}})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer pinnedSrv.Close()
	// 1. Explicit VRN_PORT pin prevents re-resolution to repo's runtime port.
	t.Setenv("VRN_PORT", strconv.Itoa(hookDeskPort(t, pinnedSrv)))
	pinnedClient := deskclient.Local(deskclient.DefaultPort)
	defer pinnedClient.Close()
	res, err := PreToolCheck(t.Context(), pinnedClient, outside, "", "", "", 0, hook.HookEvent{Event: hook.EventPreTool, ToolName: "edit_file", FilePaths: []string{filepath.Join(repo, "app.go")}})
	if err != nil || !res.Allowed {
		t.Fatalf("pinned VRN_PORT check failed: res=%+v err=%v", res, err)
	}
	if n := targetHits.Load(); n != 0 {
		t.Fatalf("pinned VRN_PORT client unexpectedly hit target repo Desk %d times", n)
	}
	// 2. Remote client never re-resolves to a local runtime port.
	t.Setenv("VRN_PORT", "")
	remoteClient := newRemoteDeskClient(t, pinnedSrv, "")
	res, err = PreToolCheck(t.Context(), remoteClient, outside, "", "", "", 0, hook.HookEvent{Event: hook.EventPreTool, ToolName: "edit_file", FilePaths: []string{filepath.Join(repo, "app.go")}})
	if err != nil || !res.Allowed {
		t.Fatalf("remote client check failed: res=%+v err=%v", res, err)
	}
	if n := targetHits.Load(); n != 0 {
		t.Fatalf("remote client unexpectedly hit local repo Desk %d times", n)
	}
}
func runHookCmdStr(t *testing.T, c deskclient.Client, event, repo, body string) string {
	t.Helper()
	args := []string{"-harness", "agy", "-event", event}
	if repo != "" {
		args = append(args, "-dir", repo)
	}
	var out bytes.Buffer
	if err := Cmd(t.Context(), c, args, strings.NewReader(body), &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}
func TestHookCmdSingleBindingCallAndLocalPolicyLeaseCache(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("VRN_HOOK_LEASE_SECRET", "")
	repo, _ := initHookGitWorktree(t)
	mustWriteHookFile(t, filepath.Join(repo, "app.go"), "package app\n")
	state := &subdirPreToolMock{allowedPaths: []string{"app.go"}}
	srv := newSubdirPreToolServer(t, repo, state)
	// 1. Without bearer/secret: Cmd pre_tool issues exactly 1 GET /api/hook/binding (no double fetch).
	c := deskclient.Client{Origin: srv.URL, Actor: "agent", HTTP: srv.Client()}
	in := `{"cwd":` + strconv.Quote(repo) + `,"toolName":"edit_file","toolInput":{"Path":"app.go"}}`
	if got := runHookCmdStr(t, c, "pre_tool", repo, in); state.bindingCalls != 1 || !strings.Contains(got, `"decision":"allow"`) {
		t.Fatalf("expected 1 binding call and allow, calls=%d out=%s", state.bindingCalls, got)
	}
	// 2. With bearer token in local mode: caches local PolicyLease -> 0 binding/check-write calls on 2nd PreTool.
	cTok := deskclient.Client{Origin: srv.URL, Actor: "agent", Bearer: "local-agent-tok", HTTP: srv.Client()}
	state.bindingCalls, state.checkCalls = 0, 0
	if got := runHookCmdStr(t, cTok, "pre_tool", repo, in); state.bindingCalls != 1 || state.checkCalls != 0 || !strings.Contains(got, `"decision":"allow"`) {
		t.Fatalf("1st cached local pre_tool: binding=%d check=%d out=%s", state.bindingCalls, state.checkCalls, got)
	}
	if got := runHookCmdStr(t, cTok, "pre_tool", repo, in); state.bindingCalls != 1 || state.checkCalls != 0 || !strings.Contains(got, `"decision":"allow"`) {
		t.Fatalf("2nd cached local pre_tool must hit cache: binding=%d check=%d out=%s", state.bindingCalls, state.checkCalls, got)
	}
	deniedIn := `{"cwd":` + strconv.Quote(repo) + `,"toolName":"edit_file","toolInput":{"Path":"forbidden.go"}}`
	if got := runHookCmdStr(t, cTok, "pre_tool", repo, deniedIn); state.bindingCalls != 1 || !strings.Contains(got, `"decision":"deny"`) {
		t.Fatalf("cached local lease must still deny out-of-scope: binding=%d out=%s", state.bindingCalls, got)
	}
}
func TestPreToolReadOnlyFallbackWhenDeskUnavailable(t *testing.T) {
	repo, _ := initHookGitWorktree(t)
	mustWriteHookFile(t, filepath.Join(repo, ".vrn", "marker"), "1")
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer down.Close()
	c := deskclient.Client{Origin: down.URL, Actor: "agent", HTTP: down.Client()}
	for _, ev := range []hook.HookEvent{
		{Event: hook.EventPreTool, ToolName: "run_command", Command: "rg foo ."},
		{Event: hook.EventPreTool, ToolName: "run_command", Command: "ls -la"},
		{Event: hook.EventPreTool, ToolName: "run_command", Command: "git status"},
		{Event: hook.EventPreTool, ToolName: "read_file", FilePaths: []string{"app.go"}},
	} {
		if res, err := PreToolCheck(t.Context(), c, repo, "VRN-55", "R1", "", 55, ev); err != nil || !res.Allowed {
			t.Fatalf("expected RO fallback allow for %+v, got res=%+v err=%v", ev, res, err)
		}
	}
	for _, ev := range []hook.HookEvent{
		{Event: hook.EventPreTool, ToolName: "edit_file", FilePaths: []string{"app.go"}},
		{Event: hook.EventPreTool, ToolName: "run_command", Command: "echo x > app.go"},
		{Event: hook.EventPreTool, ToolName: "read_file", FilePaths: []string{".env"}},
	} {
		if res, err := PreToolCheck(t.Context(), c, repo, "VRN-55", "R1", "", 55, ev); err != nil || res.Allowed {
			t.Fatalf("expected fail-closed deny for %+v, got res=%+v err=%v", ev, res, err)
		}
	}
}

func TestHookCmdStopSkipsCleanSessionAndStopHookActive(t *testing.T) {
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	repo, _ := initHookGitWorktree(t)
	mustWriteHookFile(t, filepath.Join(repo, ".vrn", "checks.json"), `{"checks":[{"id":"fail","argv":["sh","-c","exit 1"],"required":true}]}`)
	for _, args := range [][]string{{"add", ".vrn/checks.json"}, {"commit", "-m", "checks"}} {
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@e", "-c", "core.hooksPath=/dev/null"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	st := &subdirPreToolMock{allowedPaths: []string{"app.go"}}
	srv := newSubdirPreToolServer(t, repo, st)
	c := deskclient.Client{Origin: srv.URL, Actor: "agent", HTTP: srv.Client()}
	if strings.TrimSpace(runHookCmdStr(t, c, "stop", repo, `{}`)) != `{}` {
		t.Fatal("expected clean stop allowed")
	}
	mustWriteHookFile(t, filepath.Join(repo, "app.go"), "package app\n")
	if strings.TrimSpace(runHookCmdStr(t, c, "stop", repo, `{"stopHookActive":true}`)) != `{}` {
		t.Fatal("expected stopHookActive skip")
	}
	for _, tc := range []struct {
		noBind bool
		phase  string
	}{{false, "spec"}, {true, ""}} {
		st.setStop(tc.noBind, tc.phase, "plan_review")
		if got := strings.TrimSpace(runHookCmdStr(t, c, "stop", repo, `{}`)); got != `{}` {
			t.Fatalf("expected read-only stop allowed (%+v), got %s", tc, got)
		}
	}
	mustWriteHookFile(t, filepath.Join(repo, ".vrn", "checks.json"), `{"checks":[{"id":"ok","argv":["true"],"required":true}]}`)
	st.setStop(false, "implement", "approve")
	if got := strings.TrimSpace(runHookCmdStr(t, c, "stop", repo, `{}`)); got != `{}` {
		t.Fatalf("expected implement stop without openspec allowed, got %s", got)
	}
	mustWriteHookFile(t, filepath.Join(repo, "openspec", ".keep"), "")
	if got := runHookCmdStr(t, c, "stop", repo, `{}`); !strings.Contains(got, `"decision":"continue"`) || !strings.Contains(got, "arch_check") {
		t.Fatalf("expected implement stop with broken openspec/ to fail closed, got %s", got)
	}
}
