package pgops

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestWriteFileDurableWritesAtomicallyWithPermAndSync(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "state.conf")

	var syncCalls atomic.Int32
	origHook := syncFileDurableHook
	t.Cleanup(func() { syncFileDurableHook = origHook })
	syncFileDurableHook = func(f *os.File) error {
		syncCalls.Add(1)
		return origHook(f)
	}

	if err := WriteFileDurable(target, []byte("first-version\n"), 0600); err != nil {
		t.Fatalf("WriteFileDurable first: %v", err)
	}
	if syncCalls.Load() < 2 {
		t.Fatalf("expected >= 2 durable sync calls (file + parent dir), got %d", syncCalls.Load())
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "first-version\n" {
		t.Fatalf("read after first write: got=%q err=%v", got, err)
	}
	info, err := os.Stat(target)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected mode 0600, got %v err=%v", info.Mode().Perm(), err)
	}

	if err := WriteFileDurable(target, []byte("second-version\n"), 0600); err != nil {
		t.Fatalf("WriteFileDurable overwrite: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != "state.conf" {
		t.Fatalf("unexpected directory entries after durable write: %v err=%v", entries, err)
	}
}
