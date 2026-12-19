package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStartupConfiguredMigrationIdle(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for _, tc := range []struct {
		raw  string
		want time.Duration
	}{{"12000", 12 * time.Second}, {"1", deskMigrationIdleTimeout}, {"999999999", deskMigrationIdleTimeout}, {"bad", deskMigrationIdleTimeout}} {
		if err := os.WriteFile(filepath.Join(dir, "migration-idle-ms"), []byte(tc.raw), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "migrate"), 0700); err != nil {
			t.Fatal(err)
		}
		d := newDeskStartupDeadline(now, time.Second, deskMigrationIdleTimeout)
		d.observe(dir, now)
		if d.timeout != tc.want {
			t.Fatal(tc, d)
		}
	}
}
