package pgops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func expectedPG17TuningLines(goos string) []string {
	ioLine := "effective_io_concurrency = 200"
	if goos == "darwin" || goos == "windows" {
		ioLine = "effective_io_concurrency = 0"
	}
	return []string{
		"max_connections = 80",
		"max_locks_per_transaction = 256",
		"shared_buffers = '256MB'",
		"effective_cache_size = '1GB'",
		"work_mem = '16MB'",
		"maintenance_work_mem = '128MB'",
		"random_page_cost = 1.1",
		ioLine,
		"autovacuum_vacuum_scale_factor = 0.05",
		"autovacuum_analyze_scale_factor = 0.02",
		"statement_timeout = '45s'",
		"idle_in_transaction_session_timeout = '60s'",
		"fsync = on",
		"full_page_writes = on",
	}
}

func TestServerPG17Tuning(t *testing.T) {
	if DefaultLocalPGMaxConnections != 80 {
		t.Fatalf("DefaultLocalPGMaxConnections = %d, want 80", DefaultLocalPGMaxConnections)
	}
	if DefaultLocalPGSharedBuffers != "256MB" {
		t.Fatalf("DefaultLocalPGSharedBuffers = %q, want 256MB", DefaultLocalPGSharedBuffers)
	}
	if DefaultLocalPGEffectiveCacheSize != "1GB" {
		t.Fatalf("DefaultLocalPGEffectiveCacheSize = %q, want 1GB", DefaultLocalPGEffectiveCacheSize)
	}
	if DefaultLocalPGWorkMem != "16MB" {
		t.Fatalf("DefaultLocalPGWorkMem = %q, want 16MB", DefaultLocalPGWorkMem)
	}
	if DefaultLocalPGMaintenanceWorkMem != "128MB" {
		t.Fatalf("DefaultLocalPGMaintenanceWorkMem = %q, want 128MB", DefaultLocalPGMaintenanceWorkMem)
	}
	if DefaultLocalPGRandomPageCost != "1.1" {
		t.Fatalf("DefaultLocalPGRandomPageCost = %q, want 1.1", DefaultLocalPGRandomPageCost)
	}
	if DefaultLocalPGEffectiveIOConcurrency != 200 {
		t.Fatalf("DefaultLocalPGEffectiveIOConcurrency = %d, want 200", DefaultLocalPGEffectiveIOConcurrency)
	}
	if DefaultLocalPGAutovacuumVacuumScaleFactor != "0.05" {
		t.Fatalf("DefaultLocalPGAutovacuumVacuumScaleFactor = %q, want 0.05", DefaultLocalPGAutovacuumVacuumScaleFactor)
	}
	if DefaultLocalPGAutovacuumAnalyzeScaleFactor != "0.02" {
		t.Fatalf("DefaultLocalPGAutovacuumAnalyzeScaleFactor = %q, want 0.02", DefaultLocalPGAutovacuumAnalyzeScaleFactor)
	}
	t.Run("InitExtraConf", testPG17TuningInitExtraConf)
	t.Run("SyncRuntimeConfAppendAndIdempotent", testPG17TuningSyncAppendAndIdempotent)
	t.Run("SyncRuntimeConfUpgradesStaleTuning", testPG17TuningSyncUpgrade)
}

func testPG17TuningInitExtraConf(t *testing.T) {
	root := "/tmp/vrn's-data"
	for _, goos := range []string{"linux", "darwin"} {
		extra := InitExtraConf(root, goos)
		if !strings.Contains(extra, "unix_socket_directories = '/tmp/vrn''s-data'\n") {
			t.Fatalf("InitExtraConf(%q) failed to escape unix_socket_directories:\n%s", goos, extra)
		}
		for _, want := range expectedPG17TuningLines(goos) {
			if !strings.Contains(extra, want+"\n") {
				t.Fatalf("InitExtraConf(%q) missing %q:\n%s", goos, want, extra)
			}
		}
		hasWalSync := strings.Contains(extra, "wal_sync_method = 'fsync_writethrough'\n")
		if goos == "darwin" && !hasWalSync {
			t.Fatalf("InitExtraConf(darwin) missing wal_sync_method:\n%s", extra)
		}
		if goos == "linux" && hasWalSync {
			t.Fatalf("InitExtraConf(linux) unexpectedly set darwin wal_sync_method:\n%s", extra)
		}
	}
}

func testPG17TuningSyncAppendAndIdempotent(t *testing.T) {
	conf := filepath.Join(t.TempDir(), "postgresql.conf")
	if err := os.WriteFile(conf, []byte("listen_addresses = ''\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SyncRuntimeConf(conf, "/tmp/vrn-data", "darwin", WriteFileDurable); err != nil {
		t.Fatalf("SyncRuntimeConf append failed: %v", err)
	}
	got, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	for _, want := range append(expectedPG17TuningLines("darwin"), "wal_sync_method = 'fsync_writethrough'") {
		if !strings.Contains(text, want) {
			t.Fatalf("SyncRuntimeConf append missing %q:\n%s", want, text)
		}
	}

	writes := 0
	countingWrite := func(path string, data []byte, perm os.FileMode) error {
		writes++
		return WriteFileDurable(path, data, perm)
	}
	if err := SyncRuntimeConf(conf, "/tmp/vrn-data", "darwin", countingWrite); err != nil {
		t.Fatalf("SyncRuntimeConf idempotent call failed: %v", err)
	}
	if writes != 0 {
		t.Fatalf("expected 0 writes on aligned config, got %d", writes)
	}
}

func testPG17TuningSyncUpgrade(t *testing.T) {
	conf := filepath.Join(t.TempDir(), "postgresql.conf")
	stale := strings.Join([]string{
		"listen_addresses = ''",
		"unix_socket_directories = '/old/path'",
		"max_connections = 40",
		"max_locks_per_transaction = 64",
		"shared_buffers = '64MB'",
		"effective_cache_size = '4GB'\t# default",
		"work_mem = '4MB'",
		"maintenance_work_mem = '64MB'",
		"random_page_cost = 4.0",
		"effective_io_concurrency = 1",
		"autovacuum_vacuum_scale_factor = 0.2",
		"autovacuum_analyze_scale_factor = 0.1",
		"statement_timeout = '0'",
		"idle_in_transaction_session_timeout = '0'",
		"fsync = off",
		"full_page_writes = off",
		"",
	}, "\n")
	if err := os.WriteFile(conf, []byte(stale), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SyncRuntimeConf(conf, "/tmp/vrn-data", "linux", WriteFileDurable); err != nil {
		t.Fatalf("SyncRuntimeConf upgrade failed: %v", err)
	}
	got, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	for _, want := range append(expectedPG17TuningLines("linux"), "unix_socket_directories = '/tmp/vrn-data'") {
		if !strings.Contains(text, want) {
			t.Fatalf("SyncRuntimeConf upgrade missing %q:\n%s", want, text)
		}
	}
	staleLines := []string{
		"max_connections = 40",
		"shared_buffers = '64MB'",
		"effective_cache_size = '4GB'",
		"work_mem = '4MB'",
		"maintenance_work_mem = '64MB'",
		"random_page_cost = 4.0",
		"effective_io_concurrency = 1",
		"autovacuum_vacuum_scale_factor = 0.2",
		"autovacuum_analyze_scale_factor = 0.1",
	}
	for _, old := range staleLines {
		if strings.Contains(text, old) {
			t.Fatalf("SyncRuntimeConf upgrade left stale %q:\n%s", old, text)
		}
	}
}
