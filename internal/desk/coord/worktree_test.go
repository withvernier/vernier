package coord

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCoordinatorWorktreeRejectsSymlinkEscape(t *testing.T) {
	repo := t.TempDir()
	root := filepath.Join(repo, ".worktrees")
	inside := filepath.Join(root, "coord-worker")
	if err := os.MkdirAll(inside, 0700); err != nil {
		t.Fatal(err)
	}
	if !isCoordinatorWorktreeTarget(repo, inside, "coord/worker", "base") {
		t.Fatal("valid target rejected")
	}
	link := filepath.Join(root, "coord-outside")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{link, filepath.Join(inside, "coord-nested"), root} {
		if isCoordinatorWorktreeTarget(repo, bad, "coord/worker", "base") {
			t.Errorf("accepted unsafe target %q", bad)
		}
	}
	if isCoordinatorWorktreeTarget(repo, inside, "main", "base") || isCoordinatorWorktreeTarget(repo, inside, "coord/worker", "") {
		t.Fatal("accepted foreign branch or missing base")
	}
}
