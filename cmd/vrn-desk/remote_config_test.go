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
	"slices"
	"strings"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk"
	"vernier/internal/runtimeconfig"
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
	t.Cleanup(func() {
		runtimeconfig.ResetCurrentSnapshot()
		coordinator.SetDefaultContainerMode(false)
	})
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

	// Reset cached snapshot containing fake pg.internal DSN before opening local managed DB.
	runtimeconfig.ResetCurrentSnapshot()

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

func writePrivateRuntimeYAML(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "runtime.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func mapLookup(vals map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := vals[k]
		return v, ok
	}
}

func TestResolveServeConfigSnapshotServerAndAuthFields(t *testing.T) {
	t.Cleanup(func() {
		runtimeconfig.ResetCurrentSnapshot()
		coordinator.SetDefaultContainerMode(false)
	})

	cfgPath := writePrivateRuntimeYAML(t, `server:
  mode: remote
  listen: "0.0.0.0"
  port: 9443
  public_url: "https://desk.yaml.example:9443"
  ui_dir: "/srv/ui"
  trusted_proxies:
    - "10.0.0.0/8"
    - "127.0.0.1"
  rag_allowed_roots:
    - "/srv/rag-a"
  runner_allowed_binaries:
    - "codex"
    - "claude"
  mcp_allowed_origins:
    - "https://mcp.yaml.example"
  db_max_conns: 24
  worktree_gc_interval: 20m
  worktree_gc_age: 48h
  container_mode: true
auth:
  session_ttl: 12h
  allow_local_cookie: false
  allowed_oauth_issuers:
    - "https://github.com"
    - "https://gitlab.corp.example"
  oauth_default_role: "Maintainer"
  admin_logins:
    - "alice"
    - "bob"
database:
  url: "postgres://u:secret@pg.yaml.example:5432/vernier"
  mode: "system"
`)

	resolved, err := resolveServeConfig(serveOptions{
		ConfigPath: cfgPath,
		LookupEnv:  mapLookup(nil),
	})
	if err != nil {
		t.Fatalf("resolveServeConfig from runtime.yaml: %v", err)
	}
	if resolved.Snapshot == nil || runtimeconfig.CurrentSnapshot() != resolved.Snapshot {
		t.Fatalf("expected ConfigSnapshot to be returned and cached in CurrentSnapshot")
	}
	if resolved.ServerConfig.Mode != desk.ModeRemote || resolved.BindAddr != "0.0.0.0:9443" || resolved.Network != "tcp" {
		t.Fatalf("unexpected mode/bind: mode=%q bind=%q net=%q", resolved.ServerConfig.Mode, resolved.BindAddr, resolved.Network)
	}
	if resolved.ExpectedHost != "desk.yaml.example:9443" || resolved.PublicOrigin != "https://desk.yaml.example:9443" {
		t.Fatalf("unexpected public target: host=%q origin=%q", resolved.ExpectedHost, resolved.PublicOrigin)
	}
	if resolved.UIDir != "/srv/ui" || resolved.DatabaseURL != "postgres://u:secret@pg.yaml.example:5432/vernier" || resolved.DatabaseMode != "system" {
		t.Fatalf("unexpected ui/db fields: ui=%q db=%q mode=%q", resolved.UIDir, resolved.DatabaseURL, resolved.DatabaseMode)
	}
	if resolved.DBMaxConns != 24 || !resolved.ContainerMode || !coordinator.IsContainerMode() {
		t.Fatalf("unexpected db/container fields: maxConns=%d container=%v coordContainer=%v", resolved.DBMaxConns, resolved.ContainerMode, coordinator.IsContainerMode())
	}
	if resolved.WorktreeGCInterval != 20*time.Minute || resolved.WorktreeGCAge != 48*time.Hour {
		t.Fatalf("unexpected GC durations: interval=%v age=%v", resolved.WorktreeGCInterval, resolved.WorktreeGCAge)
	}
	if len(resolved.ServerConfig.TrustedProxies) != 2 ||
		!slices.Equal(resolved.ServerConfig.RAGAllowedRoots, []string{"/srv/rag-a"}) ||
		!slices.Equal(resolved.ServerConfig.RunnerAllowedBinaries, []string{"codex", "claude"}) ||
		!slices.Equal(resolved.ServerConfig.MCPAllowedOrigins, []string{"https://mcp.yaml.example"}) {
		t.Fatalf("unexpected ServerConfig lists: %+v", resolved.ServerConfig)
	}
	if resolved.AuthConfig.SessionTTL != 12*time.Hour ||
		resolved.AuthConfig.AllowLocalCookie == nil || *resolved.AuthConfig.AllowLocalCookie ||
		resolved.AuthConfig.OAuthDefaultRole != "maintainer" ||
		!slices.Equal(resolved.AuthConfig.AllowedOAuthIssuers, []string{"https://github.com", "https://gitlab.corp.example"}) ||
		!slices.Equal(resolved.AuthConfig.AdminLogins, []string{"alice", "bob"}) {
		t.Fatalf("unexpected AuthConfig: %+v", resolved.AuthConfig)
	}
	if resolved.OAuthConfig.SessionTTL != 12*time.Hour || resolved.OAuthConfig.DefaultRole != "maintainer" ||
		!slices.Equal(resolved.OAuthConfig.IssuerAllowlist, []string{"https://github.com", "https://gitlab.corp.example"}) {
		t.Fatalf("unexpected OAuthConfig: %+v", resolved.OAuthConfig)
	}

	// Verify env overrides file and CLI flags override env/file (including explicit PublicHost vs YAML PublicURL).
	overridden, err := resolveServeConfig(serveOptions{
		ConfigPath: cfgPath,
		Port:       9555,
		PublicHost: "override.internal.example",
		LookupEnv: mapLookup(map[string]string{
			"VRN_RAG_ALLOWED_ROOTS": "/srv/rag-env",
		}),
	})
	if err != nil {
		t.Fatalf("resolveServeConfig with overrides: %v", err)
	}
	if overridden.BindAddr != "0.0.0.0:9555" || overridden.ExpectedHost != "override.internal.example" || overridden.PublicOrigin != "https://override.internal.example" {
		t.Fatalf("CLI flag overrides failed: bind=%q host=%q origin=%q", overridden.BindAddr, overridden.ExpectedHost, overridden.PublicOrigin)
	}
	if !slices.Equal(overridden.ServerConfig.RAGAllowedRoots, []string{"/srv/rag-env"}) {
		t.Fatalf("env override for VRN_RAG_ALLOWED_ROOTS failed: got %v", overridden.ServerConfig.RAGAllowedRoots)
	}
	if prov := overridden.Snapshot.ProvenanceFor("server.port"); prov.Kind != runtimeconfig.SourceFlag || prov.Source != "flag:--port" {
		t.Fatalf("unexpected provenance for server.port: %+v", prov)
	}
}

func TestResolveServeConfigFailClosedOnInvalidRuntimeConfig(t *testing.T) {
	t.Cleanup(func() {
		runtimeconfig.ResetCurrentSnapshot()
		coordinator.SetDefaultContainerMode(false)
	})

	cases := []struct {
		name string
		yaml string
		opts func(path string) serveOptions
	}{
		{
			name: "unknown_yaml_field",
			yaml: "server:\n  bogus_field: true\n",
			opts: func(p string) serveOptions { return serveOptions{ConfigPath: p, LookupEnv: mapLookup(nil)} },
		},
		{
			name: "missing_explicit_config_path",
			opts: func(string) serveOptions {
				return serveOptions{ConfigPath: filepath.Join(t.TempDir(), "does-not-exist.yaml"), LookupEnv: mapLookup(nil)}
			},
		},
		{
			name: "relative_config_path",
			opts: func(string) serveOptions { return serveOptions{ConfigPath: "relative/runtime.yaml", LookupEnv: mapLookup(nil)} },
		},
		{
			name: "invalid_mcp_origin_scheme",
			yaml: "server:\n  mcp_allowed_origins:\n    - \"http://insecure.example\"\n",
			opts: func(p string) serveOptions { return serveOptions{ConfigPath: p, LookupEnv: mapLookup(nil)} },
		},
		{
			name: "invalid_auth_session_ttl",
			yaml: "auth:\n  session_ttl: 1m\n",
			opts: func(p string) serveOptions { return serveOptions{ConfigPath: p, LookupEnv: mapLookup(nil)} },
		},
		{
			name: "invalid_auth_oauth_issuer",
			yaml: "auth:\n  allowed_oauth_issuers:\n    - \"http://insecure-idp.example\"\n",
			opts: func(p string) serveOptions { return serveOptions{ConfigPath: p, LookupEnv: mapLookup(nil)} },
		},
		{
			name: "invalid_auth_default_role",
			yaml: "auth:\n  oauth_default_role: superroot\n",
			opts: func(p string) serveOptions { return serveOptions{ConfigPath: p, LookupEnv: mapLookup(nil)} },
		},
		{
			name: "invalid_env_int",
			yaml: "server:\n  mode: local\n",
			opts: func(p string) serveOptions {
				return serveOptions{ConfigPath: p, LookupEnv: mapLookup(map[string]string{"VRN_DB_MAX_CONNS": "not-an-int"})}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := ""
			if tc.yaml != "" {
				path = writePrivateRuntimeYAML(t, tc.yaml)
			}
			if _, err := resolveServeConfig(tc.opts(path)); err == nil {
				t.Fatalf("expected fail-closed error for %s, got nil", tc.name)
			}
		})
	}

	// Container mode allows 0644 (non-world-writable) runtime.yaml, while local mode rejects it.
	cDir := t.TempDir()
	if err := os.Chmod(cDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cPath := filepath.Join(cDir, "runtime.yaml")
	if err := os.WriteFile(cPath, []byte("server:\n  db_max_conns: 16\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveServeConfig(serveOptions{ConfigPath: cPath, Mode: "local", LookupEnv: mapLookup(nil)}); err == nil {
		t.Fatal("expected local mode to reject 0644 runtime.yaml")
	}
	res, err := resolveServeConfig(serveOptions{ConfigPath: cPath, ContainerMode: true, LookupEnv: mapLookup(nil)})
	if err != nil {
		t.Fatalf("expected container_mode to accept 0644 runtime.yaml, got: %v", err)
	}
	if res.DBMaxConns != 16 || !res.ContainerMode {
		t.Fatalf("unexpected container_mode resolution: %+v", res)
	}
}
