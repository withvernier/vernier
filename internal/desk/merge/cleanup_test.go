package merge

import (
	"path/filepath"
	"testing"

	"vernier/internal/gitcheck"
)

func TestCleanupPinsRejectChangedTipAndProtectNestedPaths(t *testing.T) {
	pins := CleanupPins{"feature": {Branch: "feature", Head: "abc", Path: "/tmp/work"}}
	if got := pins.ForSource("feature", "different", ""); got.Branch != "" {
		t.Fatalf("accepted changed head: %+v", got)
	}
	if got := pins.ForSource("feature", "abc", ""); got.Head != "abc" {
		t.Fatalf("lost pin: %+v", got)
	}
	dir := t.TempDir()
	child := filepath.Join(dir, "child")
	if !isCleanupPathProtected(dir, map[string]bool{CanonicalCleanupPath(child): true}) {
		t.Fatal("failed to protect ancestor of active path")
	}
	if isCleanupPathProtected(child, map[string]bool{CanonicalCleanupPath(dir): true}) {
		t.Fatal("unexpected inverse ancestor match")
	}
	if got := CleanupPins(nil).ForSource("feature", "abc", ""); got != (gitcheck.WorktreeEntry{}) {
		t.Fatalf("nil pins accepted: %+v", got)
	}
}
