package hooks

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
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
	mu           sync.Mutex
	repoHash     string
	allowedPaths []string
	lastPaths    []string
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
			item := map[string]any{
				"run_id": 55, "task_id": "task-55", "task_key": "VRN-55", "task_number": 55,
				"part": "R1", "plan": 1, "phase": "implement", "verdict": "approve", "part_state": "missing",
				"allowed_paths": state.allowedPaths, "worktree_path": root,
				"branch": "feat/vrn-55", "base_sha": strings.Repeat("a", 40), "holder": "worker-55",
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rev": 3, "project": "demo", "repo_root": root, "binding": item, "bindings": []any{item},
			})
		case "/api/check-write":
			var req struct {
				Rev   int64    `json:"rev"`
				Run   int64    `json:"run"`
				Part  string   `json:"part"`
				Root  string   `json:"root"`
				Paths []string `json:"paths"`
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
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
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
	t.Setenv("HOME", t.TempDir())
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	for _, key := range []string{"VRN_PORT", "VRN_SERVER_URL", "VRN_PROJECT", "VRN_REPO", "VRN_PROFILE"} {
		t.Setenv(key, "")
	}
	ports := filepath.Join(t.TempDir(), "ports")
	t.Setenv("VRN_RUNTIME_PORTS_DIR", ports)
	if err := os.Mkdir(ports, 0o700); err != nil {
		t.Fatal(err)
	}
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
	rec := deskclient.RuntimePortRecord{
		Repo: repo, RepoHash: state.repoHash, Port: hookDeskPort(t, target), PID: os.Getpid(),
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ports, rec.RepoHash[:16]+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		port     int
		dir      string
		mismatch bool
	}{
		{"auto", deskclient.DefaultPort, "", false},
		{"preselected cwd port", cwdPort, "", false},
		{"dir overrides event", deskclient.DefaultPort, repo, false},
		{"wrong repository", deskclient.DefaultPort, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspaceRequests.Store(0)
			state.mu.Lock()
			state.lastPaths = nil
			state.repoHash = rec.RepoHash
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
	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	webDir := filepath.Join(root, "web")
	if err := os.MkdirAll(filepath.Join(webDir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(webDir, "src", "App.tsx"), []byte("export {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	state := &subdirPreToolMock{allowedPaths: []string{"web/src/App.tsx"}}
	srv := newSubdirPreToolServer(t, root, state)
	c := deskclient.Client{Origin: srv.URL, Actor: "agent", HTTP: srv.Client()}

	// 1. Shell write inside subdir resolves relative path from webDir against bound root.
	res, err := PreToolCheck(t.Context(), c, webDir, "", "", "", 0, hook.HookEvent{
		Event: hook.EventPreTool, ToolName: "run_command", Command: "echo '// ok' >> src/App.tsx",
	})
	if err != nil || !res.Allowed {
		t.Fatalf("expected subdir shell write to web/src/App.tsx allowed, got res=%+v err=%v", res, err)
	}

	// 2. Shell write inside subdir to root-named file is denied when only root file is allowed.
	state.mu.Lock()
	state.allowedPaths = []string{"allowed.go"}
	state.mu.Unlock()
	res, err = PreToolCheck(t.Context(), c, webDir, "", "", "", 0, hook.HookEvent{
		Event: hook.EventPreTool, ToolName: "run_command", Command: "echo '// x' > allowed.go",
	})
	if err != nil || res.Allowed {
		t.Fatalf("expected subdir shell write to web/allowed.go denied, got res=%+v err=%v", res, err)
	}

	// 3. Write/Edit tool with relative FilePath in subdir rebases against bound.Root unconditionally.
	state.mu.Lock()
	state.allowedPaths = []string{"web/src/App.tsx"}
	state.mu.Unlock()
	for _, fp := range []string{"src/App.tsx", "./src/App.tsx"} {
		res, err = PreToolCheck(t.Context(), c, webDir, "", "", "", 0, hook.HookEvent{
			Event: hook.EventPreTool, ToolName: "edit_file", FilePaths: []string{fp},
		})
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
	state.mu.Lock()
	state.allowedPaths = []string{"src/App.tsx"}
	state.mu.Unlock()
	res, err = PreToolCheck(t.Context(), c, webDir, "", "", "", 0, hook.HookEvent{
		Event: hook.EventPreTool, ToolName: "edit_file", FilePaths: []string{"src/App.tsx"},
	})
	if err != nil || res.Allowed {
		t.Fatalf("expected edit_file src/App.tsx from web/ denied against root-only scope, got res=%+v err=%v", res, err)
	}
}
