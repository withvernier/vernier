package ops

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSetupRejectsSymlinkParent(t *testing.T) {
	home := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(home, ".vernier")); err != nil {
		t.Fatalf("symlink unavailable: %v", err)
	}
	if _, err := RunSetup(home, false, false, false, false); err == nil {
		t.Fatal("setup accepted a symlinked state directory")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("outside directory contains %v, %v", entries, err)
	}
}
