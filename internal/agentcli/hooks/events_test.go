package hooks

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/gitcheck"
	"vernier/internal/hook"
)

type subdirPreToolMock struct {
	mu           sync.Mutex
	allowedPaths []string
	lastPaths    []string
}

func newSubdirPreToolServer(t *testing.T, root string, state *subdirPreToolMock) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.mu.Lock()
		defer state.mu.Unlock()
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
