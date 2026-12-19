package workflow

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckoutBoundaryFollowsExistingSymlinksForNewFiles(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(base, "link")); err != nil {
		t.Fatalf("symlink unavailable: %v", err)
	}
	if SameOrChildPath(base, filepath.Join(base, "link", "new", "file.go")) {
		t.Fatal("accepted a path through an external symlink")
	}
	if !SameOrChildPath(base, filepath.Join(base, "new", "file.go")) {
		t.Fatal("rejected a new checkout path")
	}
	if SameOrChildPath(base, base+"-other") {
		t.Fatal("accepted a sibling with a shared name prefix")
	}
}
