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
