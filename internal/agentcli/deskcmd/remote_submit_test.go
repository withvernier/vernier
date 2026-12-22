package deskcmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/agentcli/deskclient"
)

type remoteDeskRoundTripper struct {
	target *url.URL
	base   http.RoundTripper
}

func (rt remoteDeskRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = rt.target.Scheme
	clone.URL.Host = rt.target.Host
	clone.Host = rt.target.Host
	return rt.base.RoundTrip(clone)
}

func runDeskCmdTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{
		"-C", dir,
		"-c", "user.name=test",
		"-c", "user.email=test@example.invalid",
		"-c", "core.hooksPath=/dev/null",
	}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newRemoteSubmitTestClient(t *testing.T, srv *httptest.Server) *deskclient.Client {
	t.Helper()
	target, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &deskclient.Client{
		Origin: "https://desk.remote.test",
		Actor:  "agent",
		Bearer: "vrn_agt_test",
		HTTP: &http.Client{
			Transport: remoteDeskRoundTripper{
				target: target,
				base:   srv.Client().Transport,
			},
		},
	}
}

func setupBareAndLocalWorktree(t *testing.T) (bareDir, workDir, baseSHA, headSHA string) {
	t.Helper()
	tmp := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = resolved
	}
	bareDir = filepath.Join(tmp, "mirror.git")
	workDir = filepath.Join(tmp, "local-clone")
	if err := os.MkdirAll(bareDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runDeskCmdTestGit(t, bareDir, "init", "--bare", "-b", "main")
	runDeskCmdTestGit(t, workDir, "init", "-b", "main")
	runDeskCmdTestGit(t, workDir, "remote", "add", "origin", bareDir)
	if err := os.WriteFile(filepath.Join(workDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runDeskCmdTestGit(t, workDir, "add", "README.md")
	runDeskCmdTestGit(t, workDir, "commit", "-m", "init")
	runDeskCmdTestGit(t, workDir, "push", "-u", "origin", "main")
	baseSHA = runDeskCmdTestGit(t, workDir, "rev-parse", "HEAD")

	runDeskCmdTestGit(t, workDir, "checkout", "-b", "feat/vrn-943")
	if err := os.MkdirAll(filepath.Join(workDir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "pkg", "code.go"), []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runDeskCmdTestGit(t, workDir, "add", "pkg/code.go")
	runDeskCmdTestGit(t, workDir, "commit", "-m", "feat: add pkg code")
	headSHA = runDeskCmdTestGit(t, workDir, "rev-parse", "HEAD")
	return bareDir, workDir, baseSHA, headSHA
}

func TestRemoteSubmitPushesRunRefToBareRemote(t *testing.T) {
	bareDir, workDir, baseSHA, headSHA := setupBareAndLocalWorktree(t)

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	t.Setenv("VRN_GIT_REMOTE", "origin")

	var gotAction map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/state"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project": "proj-remote",
				"repos": map[string]any{
					"proj-remote": map[string]any{
						"path":   "/srv/vernier/nonexistent-server-repo.git",
						"branch": "main",
					},
				},
				"data": map[string]any{
					"rev": 42,
					"tasks": []any{
						map[string]any{
							"id":      "task-uuid-943",
							"number":  943,
							"title":   "Remote submit test",
							"repo":    "proj-remote",
							"branch":  "main",
							"state":   "results_due",
							"verdict": "approve",
							"plan":    1,
							"parts": []any{
								map[string]any{
									"key":   "R1",
									"state": "missing",
									"paths": []string{"pkg/"},
								},
							},
							"runs": []any{
								map[string]any{
									"id":     1246,
									"plan":   1,
									"part":   "R1",
									"root":   workDir,
									"branch": "feat/vrn-943",
									"base":   baseSHA,
									"holder": "worker-943",
								},
							},
						},
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/action":
			_ = json.NewDecoder(r.Body).Decode(&gotAction)
			// Verify ref is already present in bare remote BEFORE submit reaches the server.
			pushedSHA := runDeskCmdTestGit(t, bareDir, "rev-parse", "--verify", "refs/vernier/runs/1246^{commit}")
			if pushedSHA != headSHA {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"detail": "missing pushed ref"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"rev": 43, "request": 501})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	var out bytes.Buffer
	ctx := &Context{
		Ctx:    t.Context(),
		In:     strings.NewReader(""),
		Out:    &out,
		Client: newRemoteSubmitTestClient(t, srv),
	}
	cmd := &SubmitCmd{
		Task:   "VRN-943",
		Rev:    42,
		Part:   "R1",
		RunID:  1246,
		SHA:    headSHA,
		Holder: "worker-943",
		Body:   "Remote C1 push-on-submit works",
	}
	if err := cmd.Run(ctx); err != nil {
		t.Fatalf("SubmitCmd.Run failed: %v", err)
	}
	if gotAction["remote_ref"] != "refs/vernier/runs/1246" || gotAction["target"] != "refs/vernier/runs/1246" || gotAction["source"] != "remote" {
		t.Fatalf("unexpected remote submit payload: %+v", gotAction)
	}
}

func TestRemoteCheckWriteSendsRelativePathsAndRemoteClient(t *testing.T) {
	_, workDir, baseSHA, headSHA := setupBareAndLocalWorktree(t)

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(filepath.Join(workDir, "pkg")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	var gotReq struct {
		Paths        []string `json:"paths"`
		RemoteClient bool     `json:"remote_client"`
		Root         string   `json:"root"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/check-write" {
			_ = json.NewDecoder(r.Body).Decode(&gotReq)
			_ = json.NewEncoder(w).Encode(map[string]any{"allowed": true, "rev": 10, "run": 1246, "part": "R1"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)

	c := *newRemoteSubmitTestClient(t, srv)
	s := deskclient.State{
		Project: "proj-remote",
		Repos: map[string]struct{ Path, Branch string }{
			"proj-remote": {Path: "/srv/nonexistent-server.git", Branch: "main"},
		},
	}
	s.Data.Rev = 10
	tk := deskclient.Task{
		ID:      "task-943",
		Number:  943,
		Repo:    "proj-remote",
		Branch:  "main",
		State:   "results_due",
		Verdict: "approve",
		Plan:    1,
		Parts:   []deskclient.Part{{Key: "R1", State: "missing", Paths: []string{"pkg/"}}},
		Runs: []deskclient.Binding{{
			ID: 1246, Plan: 1, Part: "R1", Root: workDir, Branch: "feat/vrn-943", Base: baseSHA, Holder: "worker-943",
		}},
	}
	res, err := CheckWriteWithOptions(c, t.Context(), s, tk, CheckWriteOptions{
		RunID: 1246,
		Part:  "R1",
		Paths: []string{"code.go"},
	})
	if err != nil || res["allowed"] != true {
		t.Fatalf("CheckWriteWithOptions failed: res=%+v err=%v", res, err)
	}
	if !gotReq.RemoteClient || len(gotReq.Paths) != 1 || gotReq.Paths[0] != "pkg/code.go" {
		t.Fatalf("unexpected remote check-write payload: %+v (head=%s)", gotReq, headSHA)
	}
}
