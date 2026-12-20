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
	"sync"
	"sync/atomic"
	"testing"

	"vernier/internal/agentcli/hooks"
	"vernier/internal/agentcli/workflow"
)

func createHookPairWorktree(t *testing.T, repo string) (string, string, string) {
	t.Helper()
	wtRel := filepath.Join(".worktrees", "pair-fix")
	wtDir := filepath.Join(repo, wtRel)
	cmd := exec.Command("git", "worktree", "add", "-b", "pair/fix", wtDir, "HEAD")
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add failed: %v (%s)", err, out)
	}
	if err := os.MkdirAll(filepath.Join(wtDir, "internal", "desk"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "internal", "desk", "work.go"), []byte("package desk\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	headOut, err := exec.Command("git", "-C", wtDir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD failed: %v", err)
	}
	wtHead := strings.TrimSpace(string(headOut))
	return wtRel, wtDir, wtHead
}

func TestHookGitPrePushPlainTextStdinAndRemoteMainGuard(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)
	t.Setenv("VRN_ALLOW_DIRECT_MAIN", "")

	featRepo := initTestGitRepoBranch(t, "feat/push-check")
	cli := client{origin: "http://127.0.0.1:1", actor: "agent", http: &http.Client{}}

	runPrePush := func(stdin string) error {
		t.Helper()
		var out bytes.Buffer
		return cli.hookCmd(context.Background(), []string{
			"-harness", "git", "-event", "pre_push", "-dir", featRepo,
		}, strings.NewReader(stdin), &out)
	}

	// 1. Plain-text pre-push stdin pushing a feature branch must parse cleanly (no JSON error) and succeed.
	featPush := "refs/heads/feat/push-check " + strings.Repeat("1", 40) + " refs/heads/feat/push-check " + strings.Repeat("0", 40) + "\n"
	if err := runPrePush(featPush); err != nil {
		t.Fatalf("expected feature pre_push allowed, got %v", err)
	}

	// 2. Pushing from a feature branch into remote refs/heads/main or refs/heads/master must be blocked.
	for _, remoteRef := range []string{"refs/heads/main", "refs/heads/master"} {
		mainPush := "refs/heads/feat/push-check " + strings.Repeat("1", 40) + " " + remoteRef + " " + strings.Repeat("2", 40) + "\n"
		err := runPrePush(mainPush)
		if code, stderr, ok := IsHookExit(err); !ok || code != 1 || !strings.Contains(stderr, "VRN_ALLOW_DIRECT_MAIN=1") {
			t.Fatalf("expected pre_push to %s blocked with exit 1, got err=%v", remoteRef, err)
		}
	}

	// 3. Operator emergency bypass VRN_ALLOW_DIRECT_MAIN=1 allows remote main push.
	t.Setenv("VRN_ALLOW_DIRECT_MAIN", "1")
	mainPush := "refs/heads/feat/push-check " + strings.Repeat("1", 40) + " refs/heads/main " + strings.Repeat("2", 40) + "\n"
	if err := runPrePush(mainPush); err != nil {
		t.Fatalf("expected pre_push to main allowed with VRN_ALLOW_DIRECT_MAIN=1, got %v", err)
	}
}

type worktreeHookObservations struct {
	mu           sync.Mutex
	tainted      bool
	allowedPaths []string
	paths        []string
	root         string
}

func serveHookWorktree(t *testing.T, repo, wtDir, wtHead string, obs *worktreeHookObservations) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		obs.mu.Lock()
		defer obs.mu.Unlock()
		switch r.URL.Path {
		case "/api/hook/binding":
			wtQuery := r.URL.Query().Get("worktree")
			var bindings []any
			var first any
			if wtQuery == "" || workflow.SameOrChildPath(wtDir, wtQuery) {
				allowed := obs.allowedPaths
				if len(allowed) == 0 {
					allowed = []string{"internal/desk/"}
				}
				item := map[string]any{
					"run_id":        42,
					"task_id":       "task-42",
					"task_key":      "VRN-42",
					"task_number":   42,
					"part":          "R1",
					"plan":          1,
					"phase":         "implement",
					"verdict":       "approve",
					"part_state":    "missing",
					"allowed_paths": allowed,
					"tainted":       obs.tainted,
					"worktree_path": wtDir,
					"branch":        "pair/fix",
					"base_sha":      wtHead,
					"holder":        "agent",
				}
				if obs.tainted {
					item["taint_source"] = "mail:ext-1.eml"
					item["tainted_at"] = "2026-12-15T00:00:00Z"
				}
				bindings = []any{item}
				first = item
			} else {
				bindings = []any{}
			}
			resp := map[string]any{
				"rev":       7,
				"project":   "demo",
				"repo_root": repo,
				"bindings":  bindings,
			}
			if first != nil {
				resp["binding"] = first
			}
			_ = json.NewEncoder(w).Encode(resp)

		case "/api/check-write":
			var req struct {
				Root  string   `json:"root"`
				Part  string   `json:"part"`
				Run   int64    `json:"run"`
				Rev   int64    `json:"rev"`
				Paths []string `json:"paths"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			obs.root = req.Root
			obs.paths = req.Paths
			if req.Root != wtDir {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{"detail": "wrong root"})
				return
			}
			for _, p := range req.Paths {
				rel, ok := strings.CutPrefix(filepath.ToSlash(p), filepath.ToSlash(wtDir)+"/")
				if !ok || !strings.HasPrefix(rel, "internal/desk/") {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{"detail": "path outside allowed scope: " + p})
					return
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"allowed": true,
				"rev":     req.Rev,
				"run":     req.Run,
				"part":    req.Part,
			})

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (o *worktreeHookObservations) assertWrite(t *testing.T, root, path string) {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.root != root || len(o.paths) != 1 || o.paths[0] != path {
		t.Fatalf("unexpected check-write payload: root=%q paths=%v; want root=%q path=%q", o.root, o.paths, root, path)
	}
}

func initTestGitRepoBranch(t *testing.T, branch string) string {
	t.Helper()
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err == nil {
		dir = resolved
	}
	gitExec := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "LC_ALL=C",
			"GIT_AUTHOR_NAME=Dev", "GIT_AUTHOR_EMAIL=dev@example.com",
			"GIT_COMMITTER_NAME=Dev", "GIT_COMMITTER_EMAIL=dev@example.com",
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, out)
		}
	}
	gitExec("init", "--template=", "-b", branch)
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitExec("add", ".")
	gitExec("commit", "-q", "-m", "init")
	return dir
}

type hookBindingStats struct {
	bindingHits atomic.Int32
	stateHits   atomic.Int32
	tainted     atomic.Bool
}

func serveHookBinding(t *testing.T, workDir string, stats *hookBindingStats) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/hook/binding":
			stats.bindingHits.Add(1)
			item := map[string]any{
				"run_id":        9,
				"task_id":       "task-9",
				"task_key":      "VRN-9",
				"task_number":   9,
				"part":          "R1",
				"plan":          2,
				"phase":         "implement",
				"verdict":       "approve",
				"part_state":    "missing",
				"allowed_paths": []string{"internal/desk/"},
				"tainted":       stats.tainted.Load(),
				"worktree_path": workDir,
				"branch":        "feat/hook",
				"base_sha":      strings.Repeat("b", 40),
				"holder":        "agent",
			}
			if stats.tainted.Load() {
				item["taint_source"] = "mail:external-7.eml"
				item["tainted_at"] = "2026-12-15T00:00:00Z"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rev":       5,
				"project":   "demo",
				"repo_root": workDir,
				"binding":   item,
				"bindings":  []any{item},
			})
		case "/api/state":
			stats.stateHits.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestHookPreToolProtectedContractShellMutationsInActiveRun(t *testing.T) {
	repo := initTestGitRepoBranch(t, "main")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	t.Setenv("VRN_HOOK_UNBOUND_MAIN", "")
	if err := os.MkdirAll(filepath.Join(repo, ".vrn"), 0o755); err != nil {
		t.Fatal(err)
	}

	wtRel, wtDir, wtHead := createHookPairWorktree(t, repo)
	obs := &worktreeHookObservations{allowedPaths: []string{"openspec/changes/"}}
	srv := serveHookWorktree(t, repo, wtDir, wtHead, obs)
	cli := client{origin: srv.URL, actor: "agent", http: srv.Client()}

	runShell := func(dir, cmd string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		payload, _ := json.Marshal(map[string]any{
			"conversationId": "conv-contract-mv",
			"toolCall": map[string]any{
				"name": "run_command",
				"args": map[string]any{"CommandLine": cmd},
			},
		})
		err := cli.hookCmd(context.Background(), []string{
			"-harness", "agy", "-event", "pre_tool", "-dir", dir,
		}, bytes.NewReader(payload), &out)
		return out.String(), err
	}

	// 1. Approved openspec/changes/ path allows git mv directly in worktree and via cd <worktree>.
	allowedCmds := []struct {
		dir string
		cmd string
	}{
		{wtDir, "git mv openspec/changes/foo openspec/changes/archive/foo"},
		{repo, "cd " + wtRel + " && git mv openspec/changes/foo openspec/changes/archive/foo"},
		{repo, "cd " + wtDir + " && git mv openspec/changes/foo openspec/changes/archive/foo"},
	}
	for _, tc := range allowedCmds {
		out, err := runShell(tc.dir, tc.cmd)
		if err != nil || strings.TrimSpace(out) != `{"decision":"allow"}` {
			t.Fatalf("dir=%q cmd=%q expected allow, got out=%q err=%v", tc.dir, tc.cmd, out, err)
		}
	}

	// 2. Protected paths outside approved allowed_paths stay denied.
	for _, cmd := range []string{
		"git mv openspec/specs/foo openspec/specs/bar",
		"echo x > openspec/architecture.yaml",
		"git mv docs/adr/ADR-0001.md docs/adr/ADR-0002.md",
	} {
		out, err := runShell(wtDir, cmd)
		if err != nil || !strings.Contains(out, `"decision":"deny"`) {
			t.Fatalf("cmd=%q expected deny outside allowed_paths, got out=%q err=%v", cmd, out, err)
		}
	}

	// 3. Secrets and harness perimeter remain unconditionally denied even with an active run.
	ghp := "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
	for _, cmd := range []string{
		"cat .env",
		"cat /var/ctx/operator.token",
		"echo " + ghp,
		"vrn setup --force",
		"VRN_ALLOW_DIRECT_MAIN=1 git status",
		"echo x > .agents/hooks.json",
		"echo x > .git/hooks/pre-commit",
	} {
		out, err := runShell(wtDir, cmd)
		if err != nil || !strings.Contains(out, `"decision":"deny"`) {
			t.Fatalf("cmd=%q expected unconditional deny, got out=%q err=%v", cmd, out, err)
		}
	}

	// 4. Tainted run blocks git mv even for an approved openspec/changes/ path.
	obs.mu.Lock()
	obs.tainted = true
	obs.mu.Unlock()
	out, err := runShell(wtDir, "git mv openspec/changes/foo openspec/changes/archive/foo")
	if err != nil || !strings.Contains(out, `"decision":"deny"`) || !strings.Contains(out, "Endorsed") {
		t.Fatalf("expected tainted git mv denied mentioning Endorsed, got out=%q err=%v", out, err)
	}

	// 5. Active run without openspec/changes/ in allowed_paths denies git mv both directly and via cd.
	obs.mu.Lock()
	obs.tainted = false
	obs.allowedPaths = []string{"internal/desk/"}
	obs.mu.Unlock()
	for _, tc := range []struct {
		dir string
		cmd string
	}{
		{wtDir, "git mv openspec/changes/foo openspec/changes/archive/foo"},
		{repo, "cd " + wtRel + " && git mv openspec/changes/foo openspec/changes/archive/foo"},
	} {
		out, err := runShell(tc.dir, tc.cmd)
		if err != nil || !strings.Contains(out, `"decision":"deny"`) {
			t.Fatalf("dir=%q cmd=%q expected deny without openspec/changes/ scope, got out=%q err=%v", tc.dir, tc.cmd, out, err)
		}
	}
}

func TestHookPreToolProtectedContractShellMutationsWithoutActiveRun(t *testing.T) {
	mainRepo := initTestGitRepoBranch(t, "main")
	featRepo := initTestGitRepoBranch(t, "feat/unbound-contract")
	for _, dir := range []string{mainRepo, featRepo} {
		if err := os.MkdirAll(filepath.Join(dir, ".vrn"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	t.Setenv("VRN_HOOK_UNBOUND_MAIN", "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/hook/binding" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"rev":      1,
			"project":  "demo",
			"bindings": []any{},
		})
	}))
	defer srv.Close()

	cli := client{origin: srv.URL, actor: "agent", http: srv.Client()}
	runShell := func(dir, cmd string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		payload, _ := json.Marshal(map[string]any{
			"conversationId": "conv-no-run",
			"toolCall": map[string]any{
				"name": "run_command",
				"args": map[string]any{"CommandLine": cmd},
			},
		})
		err := cli.hookCmd(context.Background(), []string{
			"-harness", "agy", "-event", "pre_tool", "-dir", dir,
		}, bytes.NewReader(payload), &out)
		return out.String(), err
	}

	const mvCmd = "git mv openspec/changes/foo openspec/changes/archive/foo"

	// 1. No active run on main or unbound feature branch -> hard deny.
	for _, dir := range []string{mainRepo, featRepo} {
		out, err := runShell(dir, mvCmd)
		if err != nil || !strings.Contains(out, `"decision":"deny"`) {
			t.Fatalf("dir=%q expected deny without active run, got out=%q err=%v", dir, out, err)
		}
	}

	// 2. Even with VRN_HOOK_UNBOUND_MAIN=ask, protected contract shell mutations stay hard-denied.
	t.Setenv("VRN_HOOK_UNBOUND_MAIN", "ask")
	out, err := runShell(mainRepo, mvCmd)
	if err != nil || !strings.Contains(out, `"decision":"deny"`) {
		t.Fatalf("expected hard deny (not ask) on unbound main protected contract mv, got out=%q err=%v", out, err)
	}

	// 3. Desk unreachable outside project worktree: protected contract mv denied, read-only allowed.
	srv.Close()
	outsideDir := t.TempDir()
	out, err = runShell(outsideDir, mvCmd)
	if err != nil || !strings.Contains(out, `"decision":"deny"`) {
		t.Fatalf("expected protected contract mv denied outside worktree when desk unreachable, got out=%q err=%v", out, err)
	}
	out, err = runShell(outsideDir, "git status")
	if err != nil || strings.TrimSpace(out) != `{"decision":"allow"}` {
		t.Fatalf("expected read-only git status allowed outside worktree when desk unreachable, got out=%q err=%v", out, err)
	}
}

func TestHookGitPrePushTagsAndOperatorFFMainPolicy(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("VRN_AGENT_STATE_DIR", t.TempDir())
	t.Setenv("VRN_ALLOW_DIRECT_MAIN", "")
	for _, k := range []string{
		"VRN_AGENT_MODE", "VRN_TASK", "VRN_RUN", "VRN_PART",
		"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CODEX_CI", "CODEX_THREAD_ID",
		"CODEX_SANDBOX", "ANTIGRAVITY_AGENT", "ANTIGRAVITY_CONVERSATION_ID", "CURSOR_AGENT", "CI",
	} {
		t.Setenv(k, "")
	}

	origTTY := hooks.IsInteractiveOperatorTTY
	t.Cleanup(func() { hooks.IsInteractiveOperatorTTY = origTTY })

	mainRepo := initTestGitRepoBranch(t, "main")
	gitRun := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = mainRepo
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + mainRepo, "LC_ALL=C",
			"GIT_AUTHOR_NAME=Dev", "GIT_AUTHOR_EMAIL=dev@example.com",
			"GIT_COMMITTER_NAME=Dev", "GIT_COMMITTER_EMAIL=dev@example.com",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	sha1 := gitRun("rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(mainRepo, "README.md"), []byte("hello v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun("add", "README.md")
	gitRun("commit", "-q", "-m", "second")
	sha2 := gitRun("rev-parse", "HEAD")
	zeroSHA := strings.Repeat("0", 40)

	cli := client{origin: "http://127.0.0.1:1", actor: "agent", http: &http.Client{}}
	runGitHook := func(event, stdin string) error {
		t.Helper()
		var out bytes.Buffer
		return cli.hookCmd(context.Background(), []string{
			"-harness", "git", "-event", event, "-dir", mainRepo,
		}, strings.NewReader(stdin), &out)
	}

	// 1. Tag push (e.g. git push origin v0.5.1) while HEAD==main is allowed without VRN_ALLOW_DIRECT_MAIN=1.
	hooks.IsInteractiveOperatorTTY = func() bool { return false }
	tagPush := "refs/tags/v0.5.1 " + sha2 + " refs/tags/v0.5.1 " + zeroSHA + "\n"
	if err := runGitHook("pre_push", tagPush); err != nil {
		t.Fatalf("expected tag push on main allowed without VRN_ALLOW_DIRECT_MAIN=1, got %v", err)
	}

	// 2. Interactive operator fast-forward push (and initial push) to refs/heads/main is allowed.
	hooks.IsInteractiveOperatorTTY = func() bool { return true }
	ffPush := "refs/heads/main " + sha2 + " refs/heads/main " + sha1 + "\n"
	if err := runGitHook("pre_push", ffPush); err != nil {
		t.Fatalf("expected interactive operator FF push to main allowed, got %v", err)
	}
	firstPush := "refs/heads/main " + sha2 + " refs/heads/main " + zeroSHA + "\n"
	if err := runGitHook("pre_push", firstPush); err != nil {
		t.Fatalf("expected interactive operator initial push to main allowed, got %v", err)
	}

	// 3. Agent environments and non-interactive runs pushing to refs/heads/main are always blocked.
	for _, envKey := range []string{"VRN_TASK", "CLAUDECODE"} {
		t.Run("agent_"+envKey, func(t *testing.T) {
			t.Setenv(envKey, "1")
			err := runGitHook("pre_push", ffPush)
			if code, stderr, ok := IsHookExit(err); !ok || code != 1 || !strings.Contains(stderr, envKey) {
				t.Fatalf("expected %s FF push to main blocked, got err=%v", envKey, err)
			}
		})
	}
	hooks.IsInteractiveOperatorTTY = func() bool { return false }
	if code, _, ok := IsHookExit(runGitHook("pre_push", ffPush)); !ok || code != 1 {
		t.Fatal("expected non-interactive FF push to main blocked")
	}

	// 4. Non-fast-forward (force-push) and branch deletion on refs/heads/main are blocked even for interactive operator.
	hooks.IsInteractiveOperatorTTY = func() bool { return true }
	nonFFPush := "refs/heads/main " + sha1 + " refs/heads/main " + sha2 + "\n"
	if code, stderr, ok := IsHookExit(runGitHook("pre_push", nonFFPush)); !ok || code != 1 || !strings.Contains(stderr, "fast-forward") {
		t.Fatalf("expected non-FF push to main blocked, got code=%d stderr=%q ok=%v", code, stderr, ok)
	}
	deletePush := "(delete) " + zeroSHA + " refs/heads/main " + sha2 + "\n"
	if code, _, ok := IsHookExit(runGitHook("pre_push", deletePush)); !ok || code != 1 {
		t.Fatal("expected delete push to main blocked")
	}

	// 5. pre_commit on main remains blocked without VRN_ALLOW_DIRECT_MAIN=1 even for interactive operator.
	if code, stderr, ok := IsHookExit(runGitHook("pre_commit", "")); !ok || code != 1 || !strings.Contains(stderr, "VRN_ALLOW_DIRECT_MAIN=1") {
		t.Fatalf("expected pre_commit on main blocked without VRN_ALLOW_DIRECT_MAIN=1, got code=%d stderr=%q ok=%v", code, stderr, ok)
	}
}
