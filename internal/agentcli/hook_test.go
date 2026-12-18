package agentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/hook"
)

func TestHookTrajectoryPersistenceEditThrashingAndDeniedLoop(t *testing.T) {
	workDir := t.TempDir()
	stateDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)

	targetFile := filepath.Join(workDir, "app.go")
	if err := os.WriteFile(targetFile, []byte("package app\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Dummy local Desk server that returns minimal state so hookCmd never hits a real local port.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/state":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": "demo",
				"data":    map[string]any{"rev": 1, "tasks": []any{}, "letters": []any{}},
				"repos":   map[string]any{},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := client{origin: srv.URL, actor: "agent", http: srv.Client()}

	runHook := func(args []string, stdin string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		err := cli.hookCmd(context.Background(), args, strings.NewReader(stdin), &out)
		return out.String(), err
	}

	// 1. Consecutive post_tool edits via separate hookCmd invocations (agy) persist trajectory state
	// while emitting strict protojson `{}` (no decision or injectSteps on PostToolUse).
	coeditAgy := filepath.Join(stateDir, "coedit-agy.json")
	for i := 1; i <= 4; i++ {
		if err := os.WriteFile(targetFile, []byte("package app\n// edit\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := runHook([]string{
			"-harness", "agy", "-event", "post_tool", "-dir", workDir, "-coedit-state", coeditAgy,
		}, `{"conversationId":"sess-thrash","toolCall":{"name":"write_file","args":{"Path":"app.go"}}}`)
		if err != nil {
			t.Fatalf("agy post_tool #%d unexpected err: %v", i, err)
		}
		if strings.TrimSpace(out) != `{}` {
			t.Fatalf("agy post_tool #%d expected strict protojson {}, got %q", i, out)
		}
	}
	// Verify trajectory state file was persisted under VRN_AGENT_STATE_DIR with edit records.
	trajPath := filepath.Join(stateDir, "trajectory-agy-coedit-agy.json")
	trajRaw, err := os.ReadFile(trajPath)
	if err != nil || !strings.Contains(string(trajRaw), "app.go") {
		t.Fatalf("expected persisted agy trajectory state for app.go at %s, got %q err=%v", trajPath, string(trajRaw), err)
	}

	// 2. Consecutive denied pre_tool calls across separate hookCmd invocations (codex) trigger denied-loop on the 3rd deny.
	trajCodex := filepath.Join(stateDir, "codex-denied-trajectory.json")
	for i := 1; i <= 3; i++ {
		out, err := runHook([]string{
			"-harness", "codex", "-event", "pre_tool", "-dir", workDir, "-trajectory-state", trajCodex,
		}, `{"session_id":"sess-deny","tool_name":"run_command","tool_input":{"command":"vrn init"}}`)
		code, _, ok := IsHookExit(err)
		if !ok || code != 2 {
			t.Fatalf("codex pre_tool deny #%d expected exit 2, got out=%q err=%v", i, out, err)
		}
		var resp struct {
			Decision           string `json:"decision"`
			Reason             string `json:"reason"`
			HookSpecificOutput *struct {
				HookEventName     string `json:"hookEventName"`
				AdditionalContext string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("decode codex pre_tool #%d (%q): %v", i, out, err)
		}
		if resp.Decision != "block" {
			t.Fatalf("codex pre_tool #%d decision=%q, want block", i, resp.Decision)
		}
		additional := ""
		if resp.HookSpecificOutput != nil {
			additional = resp.HookSpecificOutput.AdditionalContext
		}
		if i < 3 {
			if strings.Contains(additional, hook.DiagnosticDeniedLoop) {
				t.Fatalf("codex pre_tool #%d unexpectedly triggered denied-loop: %q", i, additional)
			}
		} else {
			if !strings.Contains(additional, hook.DiagnosticDeniedLoop) {
				t.Fatalf("codex pre_tool #3 expected %q diagnostic in additionalContext, got: %q", hook.DiagnosticDeniedLoop, out)
			}
		}
	}

	// 3. Automatic trajectory state path (without -coedit-state or -trajectory-state) persists under VRN_AGENT_STATE_DIR
	// and never writes any state files into the repository workDir.
	assertAutomaticHookTrajectoryState(t, runHook, workDir)
}

func TestHookPreToolShellTaintPolicyAndFailClosedInWorktree(t *testing.T) {
	workDir := t.TempDir()
	stateDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)

	if err := os.MkdirAll(filepath.Join(workDir, ".vrn"), 0o755); err != nil {
		t.Fatal(err)
	}

	tainted := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/state" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		runObj := map[string]any{
			"id":      7,
			"plan":    1,
			"part":    "R1",
			"root":    workDir,
			"branch":  "feat/taint",
			"base":    strings.Repeat("a", 40),
			"holder":  "agent",
			"tainted": tainted,
		}
		if tainted {
			runObj["taint_source"] = "mail:external-99.eml"
			runObj["tainted_at"] = "2026-12-15T00:00:00Z"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"project": "demo",
			"repos":   map[string]any{"demo": map[string]any{"path": workDir, "branch": "main"}},
			"data": map[string]any{
				"rev": 3,
				"tasks": []any{
					map[string]any{
						"id":      "task-1",
						"number":  1,
						"verdict": "approve",
						"plan":    1,
						"runs":    []any{runObj},
						"parts": []any{
							map[string]any{
								"key":   "R1",
								"state": "missing",
								"paths": []string{"internal/hook/"},
							},
						},
					},
				},
				"letters": []any{},
			},
		})
	}))
	defer srv.Close()

	cli := client{origin: srv.URL, actor: "agent", http: srv.Client()}

	runPreTool := func(dir, cmd string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		payload, _ := json.Marshal(map[string]any{
			"sessionId": "sess-policy",
			"toolName":  "run_command",
			"toolInput": map[string]any{"command": cmd},
		})
		err := cli.hookCmd(context.Background(), []string{
			"-harness", "agy", "-event", "pre_tool", "-dir", dir,
		}, bytes.NewReader(payload), &out)
		return out.String(), err
	}

	// 1. Clean run enforces AllowedPaths on shell commands even when FilePaths is empty.
	out, err := runPreTool(workDir, "echo x > cmd/main.go")
	if err != nil || !strings.Contains(out, `"decision":"deny"`) {
		t.Fatalf("expected shell write outside AllowedPaths denied, got out=%q err=%v", out, err)
	}
	out, err = runPreTool(workDir, "echo x > internal/hook/ok.go")
	if err != nil || !strings.Contains(out, `"decision":"allow"`) {
		t.Fatalf("expected shell write inside AllowedPaths allowed, got out=%q err=%v", out, err)
	}

	// 2. Tainted run blocks mutating shell commands (FilePaths empty) while keeping read-only commands allowed.
	tainted = true
	out, err = runPreTool(workDir, "echo x > internal/hook/ok.go")
	if err != nil || !strings.Contains(out, `"decision":"deny"`) || !strings.Contains(out, "Endorsed") {
		t.Fatalf("expected tainted shell write denied mentioning Endorsed, got out=%q err=%v", out, err)
	}
	out, err = runPreTool(workDir, "git status")
	if err != nil || !strings.Contains(out, `"decision":"allow"`) {
		t.Fatalf("expected read-only shell command allowed while tainted, got out=%q err=%v", out, err)
	}

	// 3. Desk unreachable inside bound project worktree -> fail-closed deny.
	srv.Close()
	out, err = runPreTool(workDir, "git status")
	if err != nil || !strings.Contains(out, `"decision":"deny"`) {
		t.Fatalf("expected fail-closed deny inside bound worktree when desk unreachable, got out=%q err=%v", out, err)
	}

	// 4. Desk unreachable outside project worktree -> graceful allow for benign shell commands.
	outsideDir := t.TempDir()
	out, err = runPreTool(outsideDir, "git status")
	if err != nil || !strings.Contains(out, `"decision":"allow"`) {
		t.Fatalf("expected graceful allow outside project worktree when desk unreachable, got out=%q err=%v", out, err)
	}
}

func TestHookBindingPreferredOverState(t *testing.T) {
	workDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())

	stats := &hookBindingStats{}
	srv := serveHookBinding(t, workDir, stats)

	cli := client{origin: srv.URL, actor: "agent", http: srv.Client()}

	runPreTool := func(cmd string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		payload, _ := json.Marshal(map[string]any{
			"sessionId": "sess-binding",
			"toolName":  "run_command",
			"toolInput": map[string]any{"command": cmd},
		})
		err := cli.hookCmd(context.Background(), []string{
			"-harness", "agy", "-event", "pre_tool", "-dir", workDir,
		}, bytes.NewReader(payload), &out)
		return out.String(), err
	}

	out, err := runPreTool("echo x > cmd/other.go")
	if err != nil || !strings.Contains(out, `"decision":"deny"`) {
		t.Fatalf("expected shell write outside allowed_paths denied, got out=%q err=%v", out, err)
	}
	out, err = runPreTool("echo x > internal/desk/ok.go")
	if err != nil || !strings.Contains(out, `"decision":"allow"`) {
		t.Fatalf("expected shell write inside allowed_paths allowed, got out=%q err=%v", out, err)
	}

	stats.tainted.Store(true)
	out, err = runPreTool("echo x > internal/desk/ok.go")
	if err != nil || !strings.Contains(out, `"decision":"deny"`) || !strings.Contains(out, "Endorsed") {
		t.Fatalf("expected tainted shell write denied via /api/hook/binding, got out=%q err=%v", out, err)
	}

	if stats.bindingHits.Load() == 0 {
		t.Fatal("expected /api/hook/binding to be called")
	}
	if stateHits := stats.stateHits.Load(); stateHits != 0 {
		t.Fatalf("expected /api/state NOT to be called when /api/hook/binding succeeds, got %d hits", stateHits)
	}
}

func TestHookPreToolFailClosedOnUnboundMain(t *testing.T) {
	repo := initTestGitRepoBranch(t, "main")
	stateDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)
	t.Setenv("VRN_HOOK_UNBOUND_MAIN", "")

	// Mark repo as a bound CTX project.
	if err := os.MkdirAll(filepath.Join(repo, ".vrn"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Desk is reachable, but there is NO active work_run for repo.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/hook/binding":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rev":      1,
				"project":  "demo",
				"bindings": []any{},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := client{origin: srv.URL, actor: "agent", http: srv.Client()}

	runPreTool := func(dir, stdin string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		err := cli.hookCmd(context.Background(), []string{
			"-harness", "agy", "-event", "pre_tool", "-dir", dir,
		}, strings.NewReader(stdin), &out)
		return out.String(), err
	}

	// 1. Read-only tools and read-only shell commands are allowed on unbound main.
	out, err := runPreTool(repo, `{"conversationId":"c1","toolCall":{"name":"read_file","args":{"Path":"README.md"}}}`)
	if err != nil || strings.TrimSpace(out) != `{"decision":"allow"}` {
		t.Fatalf("expected read_file allowed on unbound main, got out=%q err=%v", out, err)
	}
	out, err = runPreTool(repo, `{"conversationId":"c1","toolCall":{"name":"run_command","args":{"CommandLine":"git status"}}}`)
	if err != nil || strings.TrimSpace(out) != `{"decision":"allow"}` {
		t.Fatalf("expected git status allowed on unbound main, got out=%q err=%v", out, err)
	}

	// 1b. Safe worktree bootstrap under .worktrees/ is allowed on unbound main; escape or commit stays denied.
	out, err = runPreTool(repo, `{"conversationId":"c1","toolCall":{"name":"run_command","args":{"CommandLine":"git worktree add -b feat/vrn-1 .worktrees/vrn-1 HEAD"}}}`)
	if err != nil || strings.TrimSpace(out) != `{"decision":"allow"}` {
		t.Fatalf("expected git worktree add into .worktrees/ allowed on unbound main, got out=%q err=%v", out, err)
	}
	out, err = runPreTool(repo, `{"conversationId":"c1","toolCall":{"name":"run_command","args":{"CommandLine":"cd .worktrees/vrn-1 && vrn agent start VRN-1 --rev 1 --part R1"}}}`)
	if err != nil || strings.TrimSpace(out) != `{"decision":"allow"}` {
		t.Fatalf("expected cd .worktrees/ && vrn agent start allowed on unbound main, got out=%q err=%v", out, err)
	}
	out, err = runPreTool(repo, `{"conversationId":"c1","toolCall":{"name":"run_command","args":{"CommandLine":"git worktree add -b feat/escape ../escape HEAD"}}}`)
	if err != nil || !strings.Contains(out, `"decision":"deny"`) {
		t.Fatalf("expected git worktree add outside .worktrees/ denied, got out=%q err=%v", out, err)
	}

	// 2. Mutating tools (edit_file, write_file, mutating shell) are denied by default on unbound main.
	out, err = runPreTool(repo, `{"conversationId":"c1","toolCall":{"name":"edit_file","args":{"Path":"README.md","Replacement":"x"}}}`)
	if err != nil || !strings.Contains(out, `"decision":"deny"`) || !strings.Contains(out, "vrn pair start") {
		t.Fatalf("expected edit_file denied on unbound main, got out=%q err=%v", out, err)
	}
	out, err = runPreTool(repo, `{"conversationId":"c1","toolCall":{"name":"run_command","args":{"CommandLine":"echo x > README.md"}}}`)
	if err != nil || !strings.Contains(out, `"decision":"deny"`) {
		t.Fatalf("expected mutating shell denied on unbound main, got out=%q err=%v", out, err)
	}

	// 3. VRN_HOOK_UNBOUND_MAIN=ask switches unbound main mutations to {"decision":"ask", ...}.
	t.Setenv("VRN_HOOK_UNBOUND_MAIN", "ask")
	out, err = runPreTool(repo, `{"conversationId":"c1","toolCall":{"name":"edit_file","args":{"Path":"README.md"}}}`)
	if err != nil || !strings.Contains(out, `"decision":"ask"`) {
		t.Fatalf("expected edit_file ask with VRN_HOOK_UNBOUND_MAIN=ask, got out=%q err=%v", out, err)
	}

	// 4. Bypass env vars in agent commands are ALWAYS hard-denied even when VRN_HOOK_UNBOUND_MAIN=ask.
	out, err = runPreTool(repo, `{"conversationId":"c1","toolCall":{"name":"run_command","args":{"CommandLine":"VRN_ALLOW_DIRECT_MAIN=1 git commit -m x"}}}`)
	if err != nil || !strings.Contains(out, `"decision":"deny"`) {
		t.Fatalf("expected VRN_ALLOW_DIRECT_MAIN command hard-denied, got out=%q err=%v", out, err)
	}

	// 5. Feature branch without active run stays allowed.
	featRepo := initTestGitRepoBranch(t, "feat/sandbox")
	if err := os.MkdirAll(filepath.Join(featRepo, ".vrn"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRN_HOOK_UNBOUND_MAIN", "")
	out, err = runPreTool(featRepo, `{"conversationId":"c2","toolCall":{"name":"edit_file","args":{"Path":"README.md"}}}`)
	if err != nil || strings.TrimSpace(out) != `{"decision":"allow"}` {
		t.Fatalf("expected edit_file allowed on feature branch, got out=%q err=%v", out, err)
	}
}

func TestHookGitPreCommitAndPrePush(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)
	t.Setenv("VRN_ALLOW_DIRECT_MAIN", "")

	cli := client{origin: "http://127.0.0.1:1", actor: "agent", http: &http.Client{}}
	runGitHook := func(dir, event string) error {
		t.Helper()
		var out bytes.Buffer
		return cli.hookCmd(context.Background(), []string{
			"-harness", "git", "-event", event, "-dir", dir,
		}, strings.NewReader(""), &out)
	}

	// 1. Direct commit/push on main is blocked unless VRN_ALLOW_DIRECT_MAIN=1.
	mainRepo := initTestGitRepoBranch(t, "main")
	err := runGitHook(mainRepo, "pre_commit")
	if code, stderr, ok := IsHookExit(err); !ok || code != 1 || !strings.Contains(stderr, "VRN_ALLOW_DIRECT_MAIN=1") {
		t.Fatalf("expected pre_commit on main blocked with exit 1, got err=%v", err)
	}
	err = runGitHook(mainRepo, "pre_push")
	if code, _, ok := IsHookExit(err); !ok || code != 1 {
		t.Fatalf("expected pre_push on main blocked with exit 1, got err=%v", err)
	}

	t.Setenv("VRN_ALLOW_DIRECT_MAIN", "1")
	if err := runGitHook(mainRepo, "pre_commit"); err != nil {
		t.Fatalf("expected pre_commit on main allowed with VRN_ALLOW_DIRECT_MAIN=1, got %v", err)
	}
	t.Setenv("VRN_ALLOW_DIRECT_MAIN", "")

	// 2. Feature branch: pre_commit blocks staged secrets, allows clean staged files.
	featRepo := initTestGitRepoBranch(t, "feat/secret-check")
	secretVal := "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
	if err := os.WriteFile(filepath.Join(featRepo, "leak.txt"), []byte("token="+secretVal+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "add", "leak.txt")
	cmd.Dir = featRepo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add failed: %v (%s)", err, out)
	}
	err = runGitHook(featRepo, "pre_commit")
	if code, stderr, ok := IsHookExit(err); !ok || code != 1 || !strings.Contains(stderr, "секрет") {
		t.Fatalf("expected pre_commit to block staged secret, got err=%v", err)
	}

	// Clean staged file passes pre_commit.
	if err := os.WriteFile(filepath.Join(featRepo, "leak.txt"), []byte("clean=ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command("git", "add", "leak.txt")
	cmd.Dir = featRepo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add clean failed: %v (%s)", err, out)
	}
	if err := runGitHook(featRepo, "pre_commit"); err != nil {
		t.Fatalf("expected clean staged diff allowed on feature branch, got %v", err)
	}

	// 3. pre_push checks openspec.CheckReflexion when openspec/architecture.yaml exists.
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(featRepo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/demo\n\ngo 1.24\n")
	write("pkg/a/a.go", "package a\n\nimport _ \"example.com/demo/pkg/b\"\n\nfunc A() {}\n")
	write("pkg/a/a_test.go", "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n")
	write("pkg/b/b.go", "package b\n\nfunc B() {}\n")
	write("openspec/specs/demo/spec.md", "## Requirements\n\n### Requirement: Demo\n\nSystem SHALL work.\n\n#### Scenario: Works\n\n- **WHEN** called\n- **THEN** ok\n- Test: `pkg/a/a_test.go#TestA`\n")
	write("docs/adr/ADR-0001-demo.md", "---\nstatus: accepted\naffects_c4: [comp-a]\ncapabilities: [demo]\n---\n# ADR-0001: Demo\n")
	archYAML := `system: {id: demo, name: Demo}
people:
  - {id: dev, name: Dev}
external:
  - {id: ext, name: Ext}
containers:
  - {id: app, name: App}
components:
  - id: comp-a
    name: Comp A
    container: app
    code: [pkg/a]
    capabilities: [demo]
  - id: comp-b
    name: Comp B
    container: app
    code: [pkg/b]
    capabilities: [demo]
relations:
  - {from: dev, to: comp-a, label: Uses}
traces:
  - {component: comp-a, file: pkg/a/a.go, symbol: A, test: pkg/a/a_test.go#TestA}
`
	write("openspec/architecture.yaml", archYAML)
	err = runGitHook(featRepo, "pre_push")
	if code, stderr, ok := IsHookExit(err); !ok || code != 1 || !strings.Contains(stderr, "Reflexion") {
		t.Fatalf("expected pre_push to block on Reflexion divergence, got err=%v", err)
	}

	write("openspec/architecture.yaml", strings.Replace(
		archYAML,
		"  - {from: dev, to: comp-a, label: Uses}\n",
		"  - {from: dev, to: comp-a, label: Uses}\n  - {from: comp-a, to: comp-b, label: Imports}\n",
		1,
	))
	if err := runGitHook(featRepo, "pre_push"); err != nil {
		t.Fatalf("expected pre_push to pass after declaring relation, got %v", err)
	}
}

func TestHookPreToolResolvesWorktreeRunFromRepoRoot(t *testing.T) {
	repo := initTestGitRepoBranch(t, "main")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	t.Setenv("VRN_HOOK_UNBOUND_MAIN", "")

	if err := os.MkdirAll(filepath.Join(repo, ".vrn"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Create a real git worktree under <repo>/.worktrees/pair-fix on branch pair/fix.
	wtRel, wtDir, wtHead := createHookPairWorktree(t, repo)

	obs := &worktreeHookObservations{}
	srv := serveHookWorktree(t, repo, wtDir, wtHead, obs)

	cli := client{origin: srv.URL, actor: "agent", http: srv.Client()}

	runPreToolFromRoot := func(toolName string, toolArgs map[string]any) (string, error) {
		t.Helper()
		var out bytes.Buffer
		payload, _ := json.Marshal(map[string]any{
			"conversationId": "conv-root-wt",
			"toolCall": map[string]any{
				"name": toolName,
				"args": toolArgs,
			},
		})
		err := cli.hookCmd(context.Background(), []string{
			"-harness", "agy", "-event", "pre_tool", "-dir", repo,
		}, bytes.NewReader(payload), &out)
		return out.String(), err
	}

	// 1. Absolute FilePath into active worktree inside AllowedPaths -> allowed.
	absTarget := filepath.Join(wtDir, "internal", "desk", "work.go")
	out, err := runPreToolFromRoot("edit_file", map[string]any{"Path": absTarget, "Replacement": "x"})
	if err != nil || strings.TrimSpace(out) != `{"decision":"allow"}` {
		t.Fatalf("expected abs worktree edit allowed, got out=%q err=%v", out, err)
	}
	obs.assertWrite(t, wtDir, absTarget)

	// 2. Relative FilePath into active worktree inside AllowedPaths -> rebased & allowed.
	relTarget := filepath.Join(wtRel, "internal", "desk", "work.go")
	out, err = runPreToolFromRoot("edit_file", map[string]any{"Path": relTarget, "Replacement": "x"})
	if err != nil || strings.TrimSpace(out) != `{"decision":"allow"}` {
		t.Fatalf("expected rel worktree edit allowed, got out=%q err=%v", out, err)
	}
	obs.assertWrite(t, wtDir, absTarget)

	// 3. New file in non-existent subdir inside active worktree -> allowed.
	newTarget := filepath.Join(wtDir, "internal", "desk", "newsub", "new.go")
	out, err = runPreToolFromRoot("write_file", map[string]any{"Path": newTarget, "Content": "package newsub\n"})
	if err != nil || strings.TrimSpace(out) != `{"decision":"allow"}` {
		t.Fatalf("expected new file in worktree allowed, got out=%q err=%v", out, err)
	}

	// 4. File inside worktree but outside AllowedPaths -> denied by check-write.
	outOfScope := filepath.Join(wtDir, "cmd", "other.go")
	out, err = runPreToolFromRoot("edit_file", map[string]any{"Path": outOfScope, "Replacement": "x"})
	if err != nil || !strings.Contains(out, `"decision":"deny"`) {
		t.Fatalf("expected out-of-scope worktree edit denied, got out=%q err=%v", out, err)
	}

	// 5. File in repo root (main) -> still denied fail-closed on unbound main.
	out, err = runPreToolFromRoot("edit_file", map[string]any{"Path": filepath.Join(repo, "README.md"), "Replacement": "x"})
	if err != nil || !strings.Contains(out, `"decision":"deny"`) || !strings.Contains(out, "vrn pair start") {
		t.Fatalf("expected main edit denied fail-closed, got out=%q err=%v", out, err)
	}

	// 6. Shell command with leading `cd <worktree>` (relative and absolute) -> resolves worktree run.
	for _, cmdStr := range []string{
		"cd " + wtRel + " && echo x > internal/desk/work.go",
		"cd " + wtDir + " && echo x > internal/desk/work.go",
	} {
		out, err = runPreToolFromRoot("run_command", map[string]any{"CommandLine": cmdStr})
		if err != nil || strings.TrimSpace(out) != `{"decision":"allow"}` {
			t.Fatalf("expected %q allowed, got out=%q err=%v", cmdStr, out, err)
		}
	}

	// 7. Shell command with `cd <worktree>` writing outside AllowedPaths -> denied.
	out, err = runPreToolFromRoot("run_command", map[string]any{"CommandLine": "cd " + wtRel + " && echo x > cmd/other.go"})
	if err != nil || !strings.Contains(out, `"decision":"deny"`) {
		t.Fatalf("expected out-of-scope cd command denied, got out=%q err=%v", out, err)
	}

	// 8. Shell bypass attempts (cd back to main, write before cd, subshell cd, || fallback) -> denied!
	for _, badCmd := range []string{
		"cd " + wtRel + " && cd ../.. && echo x > internal/desk/work.go",
		"echo x > internal/desk/work.go && cd " + wtRel,
		"(cd " + wtRel + " && git status) && echo x > internal/desk/work.go",
		"cd " + wtRel + " || echo x > internal/desk/work.go",
	} {
		out, err = runPreToolFromRoot("run_command", map[string]any{"CommandLine": badCmd})
		if err != nil || !strings.Contains(out, `"decision":"deny"`) {
			t.Fatalf("expected bypass command %q denied, got out=%q err=%v", badCmd, out, err)
		}
	}

	// 9. Tainted worktree run still blocks mutating shell command even when resolved via cd <worktree>.
	obs.mu.Lock()
	obs.tainted = true
	obs.mu.Unlock()
	out, err = runPreToolFromRoot("run_command", map[string]any{"CommandLine": "cd " + wtRel + " && echo x > internal/desk/work.go"})
	if err != nil || !strings.Contains(out, `"decision":"deny"`) || !strings.Contains(out, "Endorsed") {
		t.Fatalf("expected tainted cd command denied mentioning Endorsed, got out=%q err=%v", out, err)
	}
}
