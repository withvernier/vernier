package main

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
	"time"

	"vernier/internal/desk"
)

func TestResolveServeConfigRemoteMode(t *testing.T) {
	resolved, err := resolveServeConfig(serveOptions{
		Mode:                  "remote",
		Listen:                "::",
		Port:                  8791,
		PublicURL:             "https://desk.example.com:8443",
		TrustedProxies:        "127.0.0.1,10.0.0.0/8",
		RAGAllowedRoots:       "/srv/docs,/srv/specs",
		RunnerAllowedBinaries: "claude,codex",
		MCPAllowedOrigins:     "https://desk.example.com:8443",
		Notify:                true,
		NotifyExplicit:        false,
	})
	if err != nil {
		t.Fatalf("resolveServeConfig remote: %v", err)
	}
	if resolved.Network != "tcp" || resolved.BindAddr != "[::]:8791" {
		t.Fatalf("unexpected network/bind: %q %q", resolved.Network, resolved.BindAddr)
	}
	if resolved.ExpectedHost != "desk.example.com:8443" || resolved.PublicOrigin != "https://desk.example.com:8443" {
		t.Fatalf("unexpected public target: host=%q origin=%q", resolved.ExpectedHost, resolved.PublicOrigin)
	}
	if resolved.Notify {
		t.Fatal("expected OS desktop notifications to be disabled by default in remote mode")
	}
	if len(resolved.ServerConfig.TrustedProxies) != 2 || len(resolved.ServerConfig.RAGAllowedRoots) != 2 ||
		len(resolved.ServerConfig.RunnerAllowedBinaries) != 2 || len(resolved.ServerConfig.MCPAllowedOrigins) != 1 {
		t.Fatalf("unexpected parsed ServerConfig: %+v", resolved.ServerConfig)
	}

	// Non-loopback -public-host is allowed in remote mode.
	hostRes, err := resolveServeConfig(serveOptions{
		Mode:       "remote",
		Listen:     "0.0.0.0",
		Port:       8791,
		PublicHost: "desk.internal.corp",
	})
	if err != nil || hostRes.ExpectedHost != "desk.internal.corp" || hostRes.PublicOrigin != "https://desk.internal.corp" {
		t.Fatalf("remote public-host = (%+v, %v)", hostRes, err)
	}

	// Local mode still rejects non-loopback -public-url.
	if _, err := resolveServeConfig(serveOptions{
		Mode:      "local",
		Listen:    "127.0.0.1",
		Port:      8791,
		PublicURL: "https://desk.example.com",
	}); err == nil {
		t.Fatal("expected local mode to reject non-loopback -public-url")
	}

	// Readiness probe respects trusted proxies only.
	probe := withReadinessProbeConfig("desk.example.com", resolved.ServerConfig.TrustedProxies, http.NotFoundHandler())
	reqTrusted := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8791/readyz", nil)
	reqTrusted.RemoteAddr = "10.0.0.9:5555"
	reqTrusted.Header.Set("X-Forwarded-Host", "desk.example.com")
	recTrusted := httptest.NewRecorder()
	probe.ServeHTTP(recTrusted, reqTrusted)
	if recTrusted.Code != http.StatusNoContent {
		t.Fatalf("trusted /readyz = %d, want 204", recTrusted.Code)
	}
	reqUntrusted := reqTrusted.Clone(t.Context())
	reqUntrusted.RemoteAddr = "198.51.100.2:5555"
	recUntrusted := httptest.NewRecorder()
	probe.ServeHTTP(recUntrusted, reqUntrusted)
	if recUntrusted.Code != http.StatusForbidden {
		t.Fatalf("untrusted /readyz = %d, want 403", recUntrusted.Code)
	}
}

func setupRemoteTestGitRepo(t *testing.T) (string, func(...string) string) {
	t.Helper()
	repoDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", repoDir, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgSign=false",
			"-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "--template=", "-b", "main")
	if err := os.MkdirAll(filepath.Join(repoDir, "docs"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "docs", "readme.md"), []byte("# doc\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "init")
	runGit("branch", "feature-remote")
	return repoDir, runGit
}

func TestRemoteModeRAGAllowlistWorkspaceAndBranchSyncCheckout(t *testing.T) {
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_EMBED_URL", "")

	repoDir, runGit := setupRemoteTestGitRepo(t)

	extraAllowed, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outsideDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	dataDir := newTestDeskDataDir(t, "vrn-desk-remote-")
	app, err := desk.OpenProject(t.Context(), dataDir, repoDir, "main")
	if err != nil {
		t.Fatalf("desk.OpenProject: %v", err)
	}
	t.Cleanup(app.Close)

	proxies, err := desk.ParseTrustedProxies("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	const host = "desk.example.com"
	desk.ConfigureServer(app, desk.ServerConfig{
		Mode:            desk.ModeRemote,
		PublicOrigin:    "https://" + host,
		TrustedProxies:  proxies,
		RAGAllowedRoots: []string{extraAllowed},
	})
	handler := app.Handler(host)

	postJSON := func(path string, payload map[string]any) *httptest.ResponseRecorder {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8791"+path, bytes.NewReader(raw))
		req.RemoteAddr = "127.0.0.1:50000"
		req.Header.Set("X-Forwarded-Host", host)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("Origin", "https://"+host)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. RAG root_path outside repo and allowlist -> 403 Forbidden.
	recOutside := postJSON("/api/rag/sources", map[string]any{
		"source_key": "outside",
		"root_path":  outsideDir,
		"authority":  1,
		"trust":      "trusted",
	})
	if recOutside.Code != http.StatusForbidden {
		t.Fatalf("remote RAG outside path = %d, want 403 body=%s", recOutside.Code, recOutside.Body.String())
	}

	// 2. RAG root_path inside repo and inside -rag-allowed-roots -> 200 OK.
	for key, dir := range map[string]string{"in-repo": filepath.Join(repoDir, "docs"), "in-extra": extraAllowed} {
		recOK := postJSON("/api/rag/sources", map[string]any{
			"source_key": key,
			"root_path":  dir,
			"authority":  1,
			"trust":      "trusted",
		})
		if recOK.Code != http.StatusOK {
			t.Fatalf("remote RAG allowed path %s = %d, want 200 body=%s", key, recOK.Code, recOK.Body.String())
		}
	}

	// 3. Workspace editor and mac actions -> 403 Forbidden in remote mode.
	for _, action := range []string{"editor", "mac"} {
		recWS := postJSON("/api/workspace", map[string]any{"task": 1, "action": action})
		if recWS.Code != http.StatusForbidden {
			t.Fatalf("remote workspace %s = %d, want 403 body=%s", action, recWS.Code, recWS.Body.String())
		}
	}

	// 4. POST /api/project/branch with sync_checkout=true must NOT switch shared server checkout.
	recBranch := postJSON("/api/project/branch", map[string]any{
		"branch":        "feature-remote",
		"sync_checkout": true,
	})
	if recBranch.Code != http.StatusOK {
		t.Fatalf("remote branch switch = %d, want 200 body=%s", recBranch.Code, recBranch.Body.String())
	}
	var branchResp desk.ProjectBranchSwitchResponse
	if err := json.Unmarshal(recBranch.Body.Bytes(), &branchResp); err != nil {
		t.Fatalf("decode branch switch response: %v", err)
	}
	if branchResp.ActiveBranch != "feature-remote" || branchResp.CheckoutSynced || branchResp.CheckoutSkipReason != "remote_mode_disabled" {
		t.Fatalf("unexpected remote branch switch response: %+v", branchResp)
	}
	if headBranch := runGit("rev-parse", "--abbrev-ref", "HEAD"); headBranch != "main" {
		t.Fatalf("shared server checkout switched to %q, must stay on main", headBranch)
	}
}

func TestResolveServeConfigDBFlagsAndWorktreeGC(t *testing.T) {
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "runtime.yaml")
	if err := os.WriteFile(cfgPath, []byte("server:\n  db_max_conns: 32\n  worktree_gc_interval: 15m\n  worktree_gc_age: 12h\n  container_mode: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VRN_CONFIG_FILE", cfgPath)

	resolved, err := resolveServeConfig(serveOptions{
		Mode:        "remote",
		Listen:      "0.0.0.0",
		Port:        8791,
		PublicURL:   "https://desk.example.com",
		DatabaseURL: "postgres://u:p@pg.internal:5432/vernier?sslmode=require",
	})
	if err != nil {
		t.Fatalf("resolveServeConfig: %v", err)
	}
	if resolved.DatabaseURL != "postgres://u:p@pg.internal:5432/vernier?sslmode=require" ||
		resolved.DBMaxConns != 32 || !resolved.ContainerMode ||
		resolved.WorktreeGCInterval != 15*time.Minute || resolved.WorktreeGCAge != 12*time.Hour {
		t.Fatalf("unexpected resolved DB/GC config: %+v", resolved)
	}

	// Verify RunWorktreeGC and startWorktreeGCLoop lifecycle cleanly prune stale merged worktrees
	// and cancel immediately when parent context closes.
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")
	t.Setenv("VRN_EMBED_URL", "")
	repoDir, runGit := setupRemoteTestGitRepo(t)
	wtRoot := filepath.Join(repoDir, ".worktrees", "coord-stale-1")
	runGit("worktree", "add", "-b", "coord/stale-1", wtRoot, "main")
	time.Sleep(15 * time.Millisecond)

	dataDir := newTestDeskDataDir(t, "vrn-desk-wtgc-")
	app, err := desk.OpenProjectWithOptions(t.Context(), dataDir, repoDir, "main", desk.Options{ContainerMode: true})
	if err != nil {
		t.Fatalf("OpenProjectWithOptions: %v", err)
	}
	t.Cleanup(app.Close)

	report, err := desk.RunWorktreeGC(t.Context(), app, time.Millisecond)
	if err != nil {
		t.Fatalf("RunWorktreeGC: %v", err)
	}
	if len(report.PrunedWorktrees) != 1 || report.PrunedWorktrees[0].Branch != "coord/stale-1" {
		t.Fatalf("expected coord-stale-1 to be pruned, got %+v", report)
	}

	gcCtx, cancel := context.WithCancel(t.Context())
	stopGC := startWorktreeGCLoop(gcCtx, app, 50*time.Millisecond, time.Hour)
	cancel()
	stopGC()
}
