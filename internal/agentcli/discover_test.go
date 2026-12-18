package agentcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/hook"
	"vernier/internal/openspec"
)

const testDiscoverArchYAML = `system: {id: demo, name: Demo}
components:
  - id: agent
    name: CLI агента
    container: cli
    code: [internal/agentcli, cmd/vrn-agent]
  - id: desk
    name: Сервер Desk
    container: server
    code: [internal/desk, cmd/vrn-desk]
traces:
  - {component: agent, file: internal/agentcli/check_write.go, symbol: checkWrite, test: cmd/vrn-agent/check_write_test.go#TestCheckWrite}
  - {component: desk, file: internal/desk/writecheck.go, symbol: checkWrite, test: internal/desk/writecheck_test.go#TestWriteCheckTwoWorktrees}
`

func writeDiscoverTestManifest(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "openspec"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "openspec", "architecture.yaml"), []byte(testDiscoverArchYAML), 0o644); err != nil {
		t.Fatal(err)
	}
}

func initDiscoverTestGitRepo(t *testing.T, dir, branch string) string {
	t.Helper()
	runGit := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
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
	runGit("init", "--template=", "-b", branch)
	runGit("commit", "--allow-empty", "-m", "init")
	return runGit("rev-parse", "HEAD")
}

func TestDiscoverCreatesProposalWithProvenanceWithoutExpandingWriteScope(t *testing.T) {
	wtA := t.TempDir()
	wtB := t.TempDir()
	writeDiscoverTestManifest(t, wtA)
	t.Chdir(wtA)

	var actions []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/state":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": "demo",
				"data": map[string]any{
					"rev": 25,
					"tasks": []any{
						map[string]any{
							"id": "t-309", "number": 309, "title": "Parallelism",
							"runs": []any{
								map[string]any{"id": 77, "plan": 3, "part": "R2", "root": wtA, "branch": "feat/vrn-309-r2", "holder": "agy-discover"},
							},
						},
						map[string]any{
							"id": "t-310", "number": 310, "title": "Other",
							"runs": []any{
								map[string]any{"id": 88, "plan": 1, "part": "R1", "root": wtB, "branch": "feat/vrn-310-r1", "holder": "agy-other"},
							},
						},
					},
					"letters": []any{},
				},
				"merges": []any{},
				"repos":  map[string]any{},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/action":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			actions = append(actions, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"letter": 412})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	var out bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "-port", port, "discover",
		"-rev", "25",
		"-title", "Утечка в кэше",
		"-body", "Обнаружен баг вне текущего write-scope.",
		"-path", "internal/desk/writecheck.go",
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("vrn agent discover failed: %v", err)
	}
	if len(actions) != 1 {
		t.Fatalf("expected exactly 1 /api/action call, got %d: %+v", len(actions), actions)
	}
	sent := actions[0]
	if sent["action"] != "receive" {
		t.Fatalf("expected action=receive (no plan/scope mutation), got %+v", sent)
	}
	if _, hasTask := sent["task"]; hasTask {
		t.Fatalf("discover proposal must not link directly to task: %+v", sent)
	}
	if sent["run"] != float64(77) {
		t.Fatalf("expected source run 77 for taint lineage, got %+v", sent["run"])
	}
	bodyText, _ := sent["body"].(string)
	if !strings.Contains(bodyText, "discovered-from: VRN-309:R2 (run 77, plan 3, branch feat/vrn-309-r2, holder agy-discover)") {
		t.Fatalf("missing discovered-from provenance in body:\n%s", bodyText)
	}
	if !strings.Contains(bodyText, "discovered-paths: internal/desk/writecheck.go") || !strings.Contains(bodyText, "path_hints: desk") {
		t.Fatalf("missing discovered-paths or path_hints in body:\n%s", bodyText)
	}

	var resp struct {
		Action             string              `json:"action"`
		Rev                int64               `json:"rev"`
		Letter             int64               `json:"letter"`
		WriteScopeExpanded bool                `json:"write_scope_expanded"`
		DiscoveredFrom     map[string]any      `json:"discovered_from"`
		Paths              []string            `json:"paths"`
		PathHints          []openspec.PathHint `json:"path_hints"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("decode discover output: %v\n%s", err, out.String())
	}
	if resp.Action != "discover" || resp.Rev != 26 || resp.Letter != 412 || resp.WriteScopeExpanded {
		t.Fatalf("unexpected discover response: %+v", resp)
	}
	if resp.DiscoveredFrom["ref"] != "VRN-309:R2#run-77" {
		t.Fatalf("unexpected discovered_from: %+v", resp.DiscoveredFrom)
	}
	if len(resp.PathHints) != 1 || resp.PathHints[0].Component != "desk" {
		t.Fatalf("expected desk path_hints in discover output, got %+v", resp.PathHints)
	}

	// Stale revision is rejected without calling /api/action.
	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{
		"agent", "-port", port, "discover", "-rev", "24", "-title", "Stale", "-body", "Desc",
	}, strings.NewReader(""), &out); err == nil {
		t.Fatal("expected stale error for outdated -rev")
	}

	// Unsafe traversal path is rejected before calling server.
	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{
		"agent", "-port", port, "discover", "-title", "Bad path", "-body", "Desc", "-path", "../outside.go",
	}, strings.NewReader(""), &out); err == nil {
		t.Fatal("expected validation error for traversal -path")
	}
}

func TestCheckWriteAndPreToolUseReturnC4PathHints(t *testing.T) {
	dir := t.TempDir()
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeDiscoverTestManifest(t, root)
	head := initDiscoverTestGitRepo(t, root, "feat/vrn-309-r2")
	t.Chdir(root)

	statePayload := map[string]any{
		"project": "demo",
		"repos":   map[string]any{"demo": map[string]any{"Path": root, "Branch": "main"}},
		"data": map[string]any{
			"rev": 30,
			"tasks": []any{
				map[string]any{
					"id": "t-309", "number": 309, "repo": "demo", "branch": "main",
					"plan": 3, "verdict": "approve", "state": "results_due",
					"runs": []any{
						map[string]any{"id": 91, "part": "R2", "plan": 3, "root": root, "branch": "feat/vrn-309-r2", "base": head, "holder": "agy-discover"},
					},
					"parts": []any{
						map[string]any{"key": "R2", "state": "missing", "paths": []string{"internal/agentcli/cmd_write.go"}},
					},
				},
			},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/state":
			_ = json.NewEncoder(w).Encode(statePayload)
		case "/api/hook/binding":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rev": 30, "project": "demo", "repo_root": root,
				"binding": map[string]any{
					"run_id": 91, "task_id": "t-309", "task_key": "VRN-309", "task_number": 309,
					"part": "R2", "plan": 3, "phase": "implement", "verdict": "approve", "part_state": "missing",
					"allowed_paths": []string{"internal/agentcli/cmd_write.go"},
					"worktree_path": root, "branch": "feat/vrn-309-r2", "base_sha": head, "holder": "agy-discover",
				},
			})
		case "/api/check-write":
			var req struct {
				Paths []string `json:"paths"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if len(req.Paths) == 1 && req.Paths[0] == "internal/agentcli/cmd_write.go" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"allowed": true, "rev": 30, "run": 91, "part": "R2",
					"path_hints": openspec.ResolvePathHintsFromDir(root, req.Paths),
				})
				return
			}
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": 400, "title": "Bad Request",
				"detail": "R2: путь вне границ части. Проверьте пути.",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1:")

	// 1. Allowed check-write returns structured path_hints for C4 component "agent".
	var out bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{
		"agent", "-port", port, "check-write", "VRN-309", "-run", "91", "-part", "R2", "-path", "internal/agentcli/cmd_write.go",
	}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("allowed check-write failed: %v", err)
	}
	var allowedResp struct {
		Allowed   bool                `json:"allowed"`
		PathHints []openspec.PathHint `json:"path_hints"`
	}
	if err := json.Unmarshal(out.Bytes(), &allowedResp); err != nil {
		t.Fatalf("decode check-write output: %v\n%s", err, out.String())
	}
	if !allowedResp.Allowed || len(allowedResp.PathHints) != 1 || allowedResp.PathHints[0].Component != "agent" {
		t.Fatalf("expected agent path_hints on allowed check-write, got %+v", allowedResp)
	}

	// 2. Denied check-write returns empty stdout and error containing C4 path_hints for "desk".
	out.Reset()
	err = RunAgent(t.Context(), "vrn", []string{
		"agent", "-port", port, "check-write", "VRN-309", "-run", "91", "-part", "R2", "-path", "internal/desk/writecheck.go",
	}, strings.NewReader(""), &out)
	if err == nil || out.Len() != 0 {
		t.Fatalf("expected denial error with empty stdout, got err=%v out=%q", err, out.String())
	}
	if !strings.Contains(err.Error(), "path_hints: desk [cmd/vrn-desk, internal/desk]") {
		t.Fatalf("expected desk path_hints in denial error, got %q", err.Error())
	}

	// 3. PreToolUse denial enriches reason with path_hints and vrn agent discover suggestion.
	c := local(0)
	c.origin = srv.URL
	res, hookErr := c.hookPreToolCheck(t.Context(), root, "", "", "", 0, hook.HookEvent{
		Event:     hook.EventPreTool,
		ToolName:  "edit_file",
		WorkDir:   root,
		FilePaths: []string{"internal/desk/writecheck.go"},
	})
	if hookErr != nil {
		t.Fatalf("hookPreToolCheck returned unexpected error: %v", hookErr)
	}
	if res.Allowed {
		t.Fatalf("expected PreToolUse denial for out-of-scope file, got %+v", res)
	}
	if !strings.Contains(res.Reason, "path_hints: desk [cmd/vrn-desk, internal/desk]") || !strings.Contains(res.Reason, "vrn agent discover") {
		t.Fatalf("expected path_hints and discover hint in PreToolUse reason, got %q", res.Reason)
	}
}
