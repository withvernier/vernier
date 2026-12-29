package runtimeconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, key := range []string{
		"VRN_BACKUP_INTERVAL", "VRN_BACKUP_KEEP", "VRN_BACKUP_TIMEOUT", "VRN_MIGRATION_IDLE_TIMEOUT",
		"VRN_CONFIG_FILE", "VRN_CONTAINER_MODE", "VRN_MODE", "VRN_PUBLIC_URL",
		"VRN_TRUSTED_PROXIES", "VRN_DB_MAX_CONNS", "VRN_AUTH_SESSION_TTL",
	} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	d := filepath.Join(home, ".vernier")
	if err := os.Mkdir(d, 0700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(d, "runtime.yaml")
}

func TestRuntimeConfigPrecedence(t *testing.T) {
	path := testHome(t)
	c, err := Load()
	if err != nil || c.Backup.Keep != 5 || c.Backup.Interval != 6*time.Hour || c.Startup.MigrationIdleTimeout != 15*time.Minute || c.Integrations.JiraTimeout != 5*time.Second {
		t.Fatal(c, err)
	}
	if err := os.WriteFile(path, []byte(`backup:
  keep: 7
  interval: 3h
projects:
  project-1:
    backup:
      keep: 12
startup: {migration_idle_timeout: 45m}
integrations:
  tree_max_bytes: 4096
  pr_hosts:
    code.example.internal:8443:
      provider: github
      api_base: https://code.example.internal:8443/api/v3
`), 0600); err != nil {
		t.Fatal(err)
	}
	c, err = LoadForProject("project-1")
	if err != nil || c.Backup.Keep != 12 || c.Backup.Interval != 3*time.Hour || c.Backup.Timeout != 2*time.Minute || c.Sources["backup.keep"] != "projects.project-1" || c.Startup.MigrationIdleTimeout != 45*time.Minute || c.Integrations.TreeMaxBytes != 4096 || len(c.Integrations.PRHosts) != 1 {
		t.Fatal(c, err)
	}
	c, err = LoadForProject("other")
	if err != nil || c.Backup.Keep != 7 || c.Sources["backup.keep"] != "runtime.yaml" {
		t.Fatal(c, err)
	}
	t.Setenv("VRN_BACKUP_KEEP", "16")
	t.Setenv("VRN_MIGRATION_IDLE_TIMEOUT", "20m")
	c, err = LoadForProject("project-1")
	if err != nil || c.Backup.Keep != 16 || c.Sources["backup.keep"] != "VRN_BACKUP_KEEP" || c.Startup.MigrationIdleTimeout != 20*time.Minute {
		t.Fatal(c, err)
	}
	t.Setenv("VRN_BACKUP_KEEP", "0")
	if _, err = Load(); err == nil {
		t.Fatal("zero retention")
	}
}

func TestRuntimeConfigValidation(t *testing.T) {
	testHome(t)
	for _, raw := range []string{"backup: {kepp: 3}", "backup: {keep: 1, keep: 2}", "backup: {keep: null}", "backup: {keep: -1}", "backup: {timeout: 7}", "backup: {timeout: 0s}", "backup: {interval: 1s}", "backup: {directory: ../foo}", "startup: {migration_idle_timeout: 30h}", "backup: {}\n---\nbackup: {}", "integrations: {jira_timeout: -1s}", "integrations: {tree_max_bytes: 999999999}", "projects: {other: {backup: {keep: 0}}}", "projects: {other: {integrations: {}}}", "backup: &a {keep: 2}\nstartup: *a", "unknown: hello"} {
		if _, err := parse([]byte(raw), ""); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	for _, host := range []string{"a:0", "a:", "a:443", "a:65536", "a:0044", "User@a", "a/b", "a?bad", "a#x"} {
		if _, err := parse([]byte("integrations:\n  pr_hosts:\n    '"+host+"': {provider: github}"), ""); err == nil {
			t.Error(host)
		}
	}
}

func TestRuntimeConfigRejectsUnsafePath(t *testing.T) {
	path := testHome(t)
	if err := os.WriteFile(path, []byte("backup: {keep: 2}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "0600") {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".saved", path); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err == nil {
		t.Fatal("symlink")
	}
}

func TestRuntimeConfigDiskCleanupDefaultsAndOverrides(t *testing.T) {
	path := testHome(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() defaults error = %v", err)
	}
	if !cfg.DiskCleanup.Enabled || cfg.DiskCleanup.ThresholdMB != 5120 || cfg.DiskCleanup.Cooldown != 30*time.Minute {
		t.Fatalf("unexpected default DiskCleanup = %+v", cfg.DiskCleanup)
	}

	if err := os.WriteFile(path, []byte(`disk_cleanup:
  enabled: false
  threshold_mb: 2048
  cooldown: 15m
`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() override error = %v", err)
	}
	if cfg.DiskCleanup.Enabled || cfg.DiskCleanup.ThresholdMB != 2048 || cfg.DiskCleanup.Cooldown != 15*time.Minute {
		t.Fatalf("unexpected overridden DiskCleanup = %+v", cfg.DiskCleanup)
	}
	if cfg.Sources["disk_cleanup.threshold_mb"] != "runtime.yaml" {
		t.Fatalf("expected runtime.yaml source, got %q", cfg.Sources["disk_cleanup.threshold_mb"])
	}

	// Partial override preserves remaining defaults.
	if err := os.WriteFile(path, []byte(`disk_cleanup:
  threshold_mb: 8192
`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load() partial override error = %v", err)
	}
	if !cfg.DiskCleanup.Enabled || cfg.DiskCleanup.ThresholdMB != 8192 || cfg.DiskCleanup.Cooldown != 30*time.Minute {
		t.Fatalf("unexpected partial DiskCleanup = %+v", cfg.DiskCleanup)
	}
}

func TestRuntimeConfigDiskCleanupValidation(t *testing.T) {
	testHome(t)
	invalidCases := []string{
		"disk_cleanup: {threshold_mb: 0}",
		"disk_cleanup: {threshold_mb: -10}",
		"disk_cleanup: {threshold_mb: 2000000}",
		"disk_cleanup: {cooldown: 0s}",
		"disk_cleanup: {cooldown: -5m}",
		"disk_cleanup: {cooldown: 500ms}",
		"disk_cleanup: {cooldown: 200h}",
		"disk_cleanup: {enabled: null}",
		"disk_cleanup: {unknown_field: true}",
	}
	for _, raw := range invalidCases {
		if _, err := parse([]byte(raw), ""); err == nil {
			t.Errorf("expected error for invalid disk_cleanup config %q, got nil", raw)
		}
	}
}
