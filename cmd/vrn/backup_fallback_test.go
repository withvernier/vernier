package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBackupRestoreDryRunFindsPsqlFallbackWhenZonkyBinLacksClientTools(t *testing.T) {
	deskBin := filepath.Join(t.TempDir(), "vrn-desk-test")
	buildCmd := exec.CommandContext(t.Context(), "go", "build", "-o", deskBin, "../vrn-desk")
	if b, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build vrn-desk: %v\n%s", err, b)
	}

	// Create valid backup manifest + dump.sql.
	backupDir := t.TempDir()
	dumpData := []byte("-- test dump\n")
	if err := os.WriteFile(filepath.Join(backupDir, "dump.sql"), dumpData, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(dumpData)
	manifest := map[string]any{
		"version":        1,
		"created_at":     time.Now().UTC().Format(time.RFC3339Nano),
		"schema_version": 1,
		"dump_file":      "dump.sql",
		"sha256":         hex.EncodeToString(sum[:]),
		"size_bytes":     len(dumpData),
		"sanitized_dsn":  "host=/tmp/test port=5432 user=ctx_local dbname=postgres sslmode=disable",
	}
	rawManifest, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backupDir, "manifest.json"), rawManifest, 0600); err != nil {
		t.Fatal(err)
	}

	// Simulate Zonky portable VRN_PG_BIN containing only server tools, without psql/pg_dump.
	zonkyBin := filepath.Join(t.TempDir(), "zonky-bin")
	if err := os.MkdirAll(zonkyBin, 0755); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"postgres", "initdb", "pg_ctl"} {
		script := "#!/bin/sh\ntest \"$1\" = --version || exit 1\necho '" + tool + " (PostgreSQL) 17.12'\n"
		if err := os.WriteFile(filepath.Join(zonkyBin, tool), []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
	}

	// Provide a psql that records the version probe and refuses other calls.
	fallbackPathDir := filepath.Join(t.TempDir(), "pg-client-bin")
	if err := os.MkdirAll(fallbackPathDir, 0755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ntest \"$1\" = --version || exit 1\ntouch \"$HOME/psql-probed\"\necho 'psql (PostgreSQL) 17.12'\n"
	if err := os.WriteFile(filepath.Join(fallbackPathDir, "psql"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()

	cmd := exec.CommandContext(t.Context(), deskBin, "backup", "restore", "-backup", backupDir, "--dry-run")
	cmd.Env = []string{
		"HOME=" + home,
		"VRN_PG_BIN=" + zonkyBin,
		"PATH=" + fallbackPathDir + ":/usr/bin:/bin",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("vrn-desk backup restore --dry-run failed with fallback psql: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), `"verified": true`) && !strings.Contains(string(out), `"verified":true`) {
		t.Fatalf("unexpected dry-run backup restore output: %s", out)
	}
	if _, err := os.Stat(filepath.Join(home, "psql-probed")); err != nil {
		t.Fatalf("fallback psql was not probed: %v", err)
	}
}
