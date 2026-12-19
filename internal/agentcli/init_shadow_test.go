package agentcli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"vernier/internal/agentcli/ops"
)

func unsetEnvForTest(t *testing.T, key string) {
	t.Helper()
	prev, had := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatalf("Unsetenv %s: %v", key, err)
	}
	t.Cleanup(func() {
		if had {
			_ = os.Setenv(key, prev)
		} else {
			_ = os.Unsetenv(key)
		}
	})
}

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", append([]string{
		"-C", dir,
		"-c", "user.name=Test",
		"-c", "user.email=test@example.invalid",
	}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
	}
	return string(out)
}

func TestInitShadowWritesExcludeLeavesGitignoreAndStatusClean(t *testing.T) {
	repo := initTestGitRepoBranch(t, "main")
	gitignorePath := filepath.Join(repo, ".gitignore")
	teamGitignore := "*.log\nbuild/\n"
	if err := os.WriteFile(gitignorePath, []byte(teamGitignore), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repo, "add", ".gitignore")
	runGitCmd(t, repo, "commit", "-m", "add team gitignore")

	res, err := RunInit(t.Context(), repo, InitOptions{
		Shadow:  true,
		Port:    8795,
		PortSet: true,
	})
	if err != nil {
		t.Fatalf("RunInit --shadow --port failed: %v", err)
	}
	if res["ok"] != true || res["shadow"] != true || res["port"] != 8795 {
		t.Fatalf("unexpected RunInit result: %+v", res)
	}

	// Team .gitignore must remain 100% untouched.
	gotGitignore, err := os.ReadFile(gitignorePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotGitignore) != teamGitignore {
		t.Fatalf(".gitignore was modified:\ngot:  %q\nwant: %q", string(gotGitignore), teamGitignore)
	}

	// .git/info/exclude must contain the shadow block with all required paths.
	excludePath := filepath.Join(repo, ".git", "info", "exclude")
	excludeRaw, err := os.ReadFile(excludePath)
	if err != nil {
		t.Fatalf("read .git/info/exclude: %v", err)
	}
	excludeText := string(excludeRaw)
	for _, want := range []string{
		ops.ShadowBeginMarker,
		"openspec/",
		".vernier/",
		".vrn/",
		".agents/hooks.json",
		".codex/hooks.json",
		".worktrees/",
		".ctxignore",
		ops.ShadowEndMarker,
	} {
		if !strings.Contains(excludeText, want) {
			t.Fatalf(".git/info/exclude missing %q:\n%s", want, excludeText)
		}
	}

	// .vernier/port must contain 8795\n.
	portRaw, err := os.ReadFile(filepath.Join(repo, ".vernier", "port"))
	if err != nil {
		t.Fatalf("read .vernier/port: %v", err)
	}
	if string(portRaw) != "8795\n" {
		t.Fatalf("unexpected .vernier/port content: %q", string(portRaw))
	}

	// Also create .ctxignore and a .worktrees file to ensure they stay ignored.
	if err := os.WriteFile(filepath.Join(repo, ".ctxignore"), []byte("vendor/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".worktrees", "sample"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".worktrees", "sample", "note.txt"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// git status --short must be 100% clean.
	if status := strings.TrimSpace(runGitCmd(t, repo, "status", "--short")); status != "" {
		t.Fatalf("expected clean git status after vrn init --shadow, got:\n%s", status)
	}

	// Second run must be completely idempotent with zero duplicate lines.
	res2, err := RunInit(t.Context(), repo, InitOptions{
		Shadow:  true,
		Port:    8795,
		PortSet: true,
	})
	if err != nil {
		t.Fatalf("second RunInit --shadow failed: %v", err)
	}
	for _, act := range res2["actions"].([]ops.InitAction) {
		if act.Action != "unchanged" {
			t.Fatalf("expected unchanged on second shadow init, got %+v", act)
		}
	}
	excludeRaw2, err := os.ReadFile(excludePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(excludeRaw2) != excludeText {
		t.Fatalf(".git/info/exclude changed on idempotent rerun:\n%s", string(excludeRaw2))
	}
	if got := strings.Count(string(excludeRaw2), "openspec/"); got != 1 {
		t.Fatalf("expected openspec/ once in exclude, got %d", got)
	}
}

func TestInitShadowPreservesUserExcludeDryRunAndErrors(t *testing.T) {
	repo := initTestGitRepoBranch(t, "main")
	excludePath := filepath.Join(repo, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		t.Fatal(err)
	}
	userExclude := "# custom user rules\nlocal-scratch.txt\n"
	if err := os.WriteFile(excludePath, []byte(userExclude), 0o644); err != nil {
		t.Fatal(err)
	}

	// Dry-run must not touch .git/info/exclude, .gitignore, or .vernier/port.
	if _, err := RunInit(t.Context(), repo, InitOptions{
		DryRun:  true,
		Shadow:  true,
		Port:    8799,
		PortSet: true,
	}); err != nil {
		t.Fatalf("dry-run shadow init failed: %v", err)
	}
	if got, _ := os.ReadFile(excludePath); string(got) != userExclude {
		t.Fatalf("dry-run modified .git/info/exclude: %q", string(got))
	}
	if _, err := os.Stat(filepath.Join(repo, ".vernier", "port")); !os.IsNotExist(err) {
		t.Fatalf("dry-run unexpectedly created .vernier/port")
	}
	if _, err := os.Stat(filepath.Join(repo, ".gitignore")); !os.IsNotExist(err) {
		t.Fatalf("dry-run unexpectedly created .gitignore")
	}

	// Real shadow run preserves user lines and does not create .gitignore.
	if _, err := RunInit(t.Context(), repo, InitOptions{Shadow: true}); err != nil {
		t.Fatalf("shadow init failed: %v", err)
	}
	gotExclude, err := os.ReadFile(excludePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gotExclude), "local-scratch.txt") || !strings.Contains(string(gotExclude), ops.ShadowBeginMarker) {
		t.Fatalf("expected user exclude lines preserved alongside shadow block:\n%s", string(gotExclude))
	}
	if _, err := os.Stat(filepath.Join(repo, ".gitignore")); !os.IsNotExist(err) {
		t.Fatalf("shadow mode must not create .gitignore")
	}

	// Invalid port fails cleanly before writing.
	for _, badPort := range []int{0, -1, 65536} {
		if _, err := RunInit(t.Context(), repo, InitOptions{Port: badPort, PortSet: true}); err == nil {
			t.Fatalf("expected error for invalid port %d", badPort)
		}
	}

	// Non-git directory rejects --shadow.
	nonGit := t.TempDir()
	if _, err := RunInit(t.Context(), nonGit, InitOptions{Shadow: true}); err == nil {
		t.Fatal("expected error for --shadow outside git repository")
	}
}

func TestInitShadowInWorktreeAndOperatorCLI(t *testing.T) {
	mainRepo := initTestGitRepoBranch(t, "main")
	wtDir := filepath.Join(t.TempDir(), "wt-shadow")
	runGitCmd(t, mainRepo, "worktree", "add", "-b", "feat/shadow-test", wtDir)

	t.Chdir(wtDir)
	var out bytes.Buffer
	if err := RunOperatorInit(t.Context(), []string{"--shadow", "--port", "8796"}, &out); err != nil {
		t.Fatalf("RunOperatorInit --shadow --port in worktree failed: %v", err)
	}
	if !strings.Contains(out.String(), `"shadow":true`) || !strings.Contains(out.String(), `"port":8796`) {
		t.Fatalf("unexpected RunOperatorInit output: %s", out.String())
	}

	// Common .git/info/exclude in mainRepo must contain the shadow block.
	commonExclude, err := os.ReadFile(filepath.Join(mainRepo, ".git", "info", "exclude"))
	if err != nil {
		t.Fatalf("read common exclude: %v", err)
	}
	if !strings.Contains(string(commonExclude), ops.ShadowBeginMarker) {
		t.Fatalf("expected shadow block in common exclude:\n%s", string(commonExclude))
	}

	// Worktree git status must be 100% clean.
	if status := strings.TrimSpace(runGitCmd(t, wtDir, "status", "--short")); status != "" {
		t.Fatalf("expected clean git status in worktree, got:\n%s", status)
	}

	// Port without --shadow also writes .vernier/port and updates existing value.
	out.Reset()
	if err := RunOperatorInit(t.Context(), []string{"--port", "8798"}, &out); err != nil {
		t.Fatalf("RunOperatorInit --port without shadow failed: %v", err)
	}
	gotPort, err := os.ReadFile(filepath.Join(wtDir, ".vernier", "port"))
	if err != nil {
		t.Fatal(err)
	}
	if string(gotPort) != "8798\n" {
		t.Fatalf("expected updated .vernier/port=8798, got %q", string(gotPort))
	}
}

func TestResolveProjectPortPriorityWalkUpAndWorktree(t *testing.T) {
	unsetEnvForTest(t, "VRN_PORT")

	repo := initTestGitRepoBranch(t, "main")
	nested := filepath.Join(repo, "pkg", "sub", "deep")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}

	// 4. Fallback to 8791 when nothing is set.
	if got := ResolveProjectPort(nested, 8791, false); got != 8791 {
		t.Fatalf("fallback port = %d, want 8791", got)
	}

	// 3. .vernier/port walking up from nested subdir.
	if err := os.MkdirAll(filepath.Join(repo, ".vernier"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".vernier", "port"), []byte("  8795 \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ResolveProjectPort(nested, 8791, false); got != 8795 {
		t.Fatalf("port from .vernier/port = %d, want 8795", got)
	}

	// External worktree inherits main repo's .vernier/port when worktree has none.
	extWT := filepath.Join(t.TempDir(), "ext-wt")
	runGitCmd(t, repo, "worktree", "add", "-b", "feat/ext-port", extWT)
	extSub := filepath.Join(extWT, "a", "b")
	if err := os.MkdirAll(extSub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := ResolveProjectPort(extSub, 8791, false); got != 8795 {
		t.Fatalf("port from external worktree = %d, want 8795", got)
	}

	// 2. VRN_PORT overrides .vernier/port.
	t.Setenv("VRN_PORT", "9100")
	if got := ResolveProjectPort(nested, 8791, false); got != 9100 {
		t.Fatalf("VRN_PORT port = %d, want 9100", got)
	}

	// 1. Explicit CLI flag overrides VRN_PORT and .vernier/port (even when equal to 8791).
	if got := ResolveProjectPort(nested, 8791, true); got != 8791 {
		t.Fatalf("explicit -port 8791 = %d, want 8791", got)
	}
	if got := ResolveProjectPort(nested, 9200, true); got != 9200 {
		t.Fatalf("explicit -port 9200 = %d, want 9200", got)
	}

	// Invalid VRN_PORT falls through to .vernier/port; invalid .vernier/port falls back to 8791.
	t.Setenv("VRN_PORT", "not-a-port")
	if got := ResolveProjectPort(nested, 8791, false); got != 8795 {
		t.Fatalf("invalid VRN_PORT should fall through to .vernier/port, got %d", got)
	}
	if err := os.WriteFile(filepath.Join(repo, ".vernier", "port"), []byte("99999\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ResolveProjectPort(nested, 8791, false); got != 8791 {
		t.Fatalf("invalid .vernier/port should fall back to 8791, got %d", got)
	}

	// Stop at .git directory boundary: nested git repo must not inherit parent dir's .vernier/port.
	parentDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(parentDir, ".vernier"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parentDir, ".vernier", "port"), []byte("9333\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	childRepo := filepath.Join(parentDir, "child")
	if err := os.MkdirAll(childRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, childRepo, "init", "--template=", "-b", "main")
	if got := ResolveProjectPort(childRepo, 8791, false); got != 8791 {
		t.Fatalf("nested git repo should stop at its own .git root, got %d", got)
	}
}

func TestResolveProjectPortWiredIntoRunAgent(t *testing.T) {
	unsetEnvForTest(t, "VRN_PORT")

	newStateServer := func(rev int) (*httptest.Server, int) {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/state" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"project":"port-test","data":{"rev":` + strconv.Itoa(rev) + `,"tasks":[],"letters":[]},"merges":[],"repos":{}}`))
		}))
		t.Cleanup(srv.Close)
		p, err := strconv.Atoi(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))
		if err != nil {
			t.Fatal(err)
		}
		return srv, p
	}

	_, filePort := newStateServer(88)
	_, envPort := newStateServer(99)

	repo := initTestGitRepoBranch(t, "main")
	if _, err := RunInit(t.Context(), repo, InitOptions{
		Shadow:  true,
		Port:    filePort,
		PortSet: true,
	}); err != nil {
		t.Fatalf("RunInit failed: %v", err)
	}
	sub := filepath.Join(repo, "cmd", "app")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)

	// 1. vrn agent brief picks up .vernier/port when VRN_PORT is unset.
	var out bytes.Buffer
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "brief"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("RunAgent brief via .vernier/port failed: %v", err)
	}
	if !strings.Contains(out.String(), `"rev":88`) {
		t.Fatalf("expected rev 88 from .vernier/port, got: %s", out.String())
	}

	// 2. vrn-agent alias also picks up .vernier/port.
	out.Reset()
	if err := RunAgent(t.Context(), "vrn-agent", []string{"brief"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("RunAgent vrn-agent brief via .vernier/port failed: %v", err)
	}
	if !strings.Contains(out.String(), `"rev":88`) {
		t.Fatalf("expected rev 88 from vrn-agent, got: %s", out.String())
	}

	// 3. VRN_PORT overrides .vernier/port.
	t.Setenv("VRN_PORT", strconv.Itoa(envPort))
	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "brief"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("RunAgent brief via VRN_PORT failed: %v", err)
	}
	if !strings.Contains(out.String(), `"rev":99`) {
		t.Fatalf("expected rev 99 from VRN_PORT, got: %s", out.String())
	}

	// 4. Explicit -port overrides VRN_PORT and .vernier/port.
	out.Reset()
	if err := RunAgent(t.Context(), "vrn", []string{"agent", "-port", strconv.Itoa(filePort), "brief"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("RunAgent brief with explicit -port failed: %v", err)
	}
	if !strings.Contains(out.String(), `"rev":88`) {
		t.Fatalf("expected rev 88 from explicit -port, got: %s", out.String())
	}
}
