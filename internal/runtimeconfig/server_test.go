package runtimeconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestContainerModeAndConfigFile(t *testing.T) {
	testHome(t)
	// Simulate Kubernetes ConfigMap mount: fsGroup 0770 dir + symlinked file with 0640 perms.
	cfgDir := filepath.Join(t.TempDir(), "k8s-cfg")
	if err := os.Mkdir(cfgDir, 0770); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cfgDir, 0770); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(cfgDir, "..2026_12_22")
	if err := os.Mkdir(dataDir, 0750); err != nil {
		t.Fatal(err)
	}
	realFile := filepath.Join(dataDir, "runtime.yaml")
	raw := []byte(`backup:
  keep: 9
server:
  mode: remote
  public_url: https://vernier.example.com
  trusted_proxies:
    - 10.0.0.0/8
    - 192.168.1.10
  db_max_conns: 24
  worktree_gc_age: 24h
  worktree_gc_interval: 1h
auth:
  session_ttl: 12h
  allowed_oauth_issuers:
    - https://git.example.com
integrations:
  pr_hosts:
    git.example.com:
      provider: gitea
      api_base: https://git.example.com/api/v1
`)
	if err := os.WriteFile(realFile, raw, 0640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(realFile, 0640); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(cfgDir, "runtime.yaml")
	if err := os.Symlink(realFile, linkPath); err != nil {
		t.Fatal(err)
	}

	t.Setenv("VRN_CONFIG_FILE", linkPath)
	// Strict local mode must still reject symlinks and non-0600 permissions.
	if _, err := Load(); err == nil {
		t.Fatal("expected local mode to reject ConfigMap symlink and 0640 permissions")
	}

	// Container mode (VRN_CONTAINER_MODE=1) accepts fsGroup + ConfigMap symlink.
	t.Setenv("VRN_CONTAINER_MODE", "1")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("container mode Load failed: %v", err)
	}
	if !cfg.RemoteMode() || cfg.Backup.Keep != 9 || cfg.Server.DBMaxConns != 24 || cfg.Auth.SessionTTL != 12*time.Hour {
		t.Fatalf("unexpected container config: %+v", cfg)
	}
	if got := cfg.Integrations.PRHosts["git.example.com"].Provider; got != "gitea" {
		t.Fatalf("expected gitea provider, got %q", got)
	}
	if len(cfg.Server.TrustedProxies) != 2 || cfg.Server.TrustedProxies[0] != "10.0.0.0/8" {
		t.Fatalf("unexpected trusted proxies: %+v", cfg.Server.TrustedProxies)
	}

	// VRN_MODE=remote also enables container-friendly config reading.
	t.Setenv("VRN_CONTAINER_MODE", "0")
	t.Setenv("VRN_MODE", "remote")
	if !IsContainerMode() {
		t.Fatal("expected VRN_MODE=remote to imply IsContainerMode()")
	}
	if _, err := Load(); err != nil {
		t.Fatalf("VRN_MODE=remote Load failed: %v", err)
	}

	// World-writable config file must still be rejected even in container mode.
	if err := os.Chmod(realFile, 0666); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "запись всем") {
		t.Fatalf("expected world-writable file rejection, got: %v", err)
	}

	// Missing explicit VRN_CONFIG_FILE fails closed.
	t.Setenv("VRN_CONFIG_FILE", filepath.Join(cfgDir, "missing.yaml"))
	if _, err := Load(); err == nil {
		t.Fatal("expected missing explicit VRN_CONFIG_FILE to fail")
	}

	// Relative VRN_CONFIG_FILE fails closed.
	t.Setenv("VRN_CONFIG_FILE", "relative/runtime.yaml")
	if _, err := Load(); err == nil {
		t.Fatal("expected relative VRN_CONFIG_FILE to fail")
	}
}

func TestServerAuthEnvOverridesAndValidation(t *testing.T) {
	testHome(t)
	t.Setenv("VRN_MODE", "remote")
	t.Setenv("VRN_PUBLIC_URL", "https://desk.corp.internal")
	t.Setenv("VRN_TRUSTED_PROXIES", "10.1.0.0/16, 172.16.0.5")
	t.Setenv("VRN_DB_MAX_CONNS", "32")
	t.Setenv("VRN_AUTH_SESSION_TTL", "24h")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load with env overrides failed: %v", err)
	}
	if !cfg.RemoteMode() || cfg.Server.PublicURL != "https://desk.corp.internal" || cfg.Server.DBMaxConns != 32 || cfg.Auth.SessionTTL != 24*time.Hour {
		t.Fatalf("unexpected env-overridden config: %+v", cfg)
	}
	if len(cfg.Server.TrustedProxies) != 2 || cfg.Sources["server.mode"] != "VRN_MODE" || cfg.Sources["server.db_max_conns"] != "VRN_DB_MAX_CONNS" {
		t.Fatalf("unexpected sources/proxies: %+v %+v", cfg.Server.TrustedProxies, cfg.Sources)
	}

	for _, raw := range []string{
		"server: {mode: invalid}",
		"server: {mode: remote, public_url: http://insecure.example.com}",
		"server: {trusted_proxies: [not-an-ip]}",
		"server: {db_max_conns: 999}",
		"server: {worktree_gc_age: 10s}",
		"auth: {session_ttl: 1m}",
		"auth: {allowed_oauth_issuers: [http://insecure.example.com]}",
		"integrations:\n  pr_hosts:\n    code.example.com: {provider: bitbucket}",
	} {
		t.Setenv("VRN_MODE", "")
		_ = os.Unsetenv("VRN_MODE")
		t.Setenv("VRN_PUBLIC_URL", "")
		_ = os.Unsetenv("VRN_PUBLIC_URL")
		t.Setenv("VRN_TRUSTED_PROXIES", "")
		_ = os.Unsetenv("VRN_TRUSTED_PROXIES")
		t.Setenv("VRN_DB_MAX_CONNS", "")
		_ = os.Unsetenv("VRN_DB_MAX_CONNS")
		t.Setenv("VRN_AUTH_SESSION_TTL", "")
		_ = os.Unsetenv("VRN_AUTH_SESSION_TTL")
		if _, err := parse([]byte(raw), ""); err == nil {
			t.Errorf("expected validation error for %q", raw)
		}
	}
}
