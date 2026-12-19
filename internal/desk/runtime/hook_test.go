package runtime

import (
	"path/filepath"
	"testing"
)

func TestBindingPhaseAndWorktreeFilter(t *testing.T) {
	for _, tc := range []struct{ verdict, state, want string }{
		{"return", "review", "spec"},
		{"approve", "review", "review"},
		{"approve", "active", "implement"},
	} {
		if got := hookBindingPhase(tc.verdict, tc.state); got != tc.want {
			t.Errorf("%+v gave %q", tc, got)
		}
	}
	root := t.TempDir()
	if !sameOrChildWorktreePath(root, root) || !sameOrChildWorktreePath(root, filepath.Join(root, ".")) {
		t.Fatal("worktree root excluded")
	}
	if sameOrChildWorktreePath(root, root+"-other") || sameOrChildWorktreePath("", root) {
		t.Fatal("unrelated worktree included")
	}
}
