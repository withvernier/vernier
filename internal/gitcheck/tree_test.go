package gitcheck

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestWorktreeTreeSHAAndCommitTreeSHA(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "repo")
	r, err := Demo(ctx, dir)
	if err != nil {
		t.Fatalf("Demo: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*.ignored\nignored-dir/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("v1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", "--", ".gitignore", "tracked.txt"},
		{"commit", "-m", "chore: add gitignore and tracked file"},
	} {
		if _, err := r.git(ctx, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}

	head, err := r.Head(ctx, "main")
	if err != nil {
		t.Fatalf("Head: %v", err)
	}

	// Clean worktree tree SHA matches CommitTreeSHA(HEAD) on both Repository and standalone helper.
	repoTree, err := r.CommitTreeSHA(ctx, head)
	if err != nil {
		t.Fatalf("Repository.CommitTreeSHA: %v", err)
	}
	helperTree, err := CommitTreeSHA(ctx, dir, head)
	if err != nil {
		t.Fatalf("CommitTreeSHA helper: %v", err)
	}
	if repoTree != helperTree || !shaPattern.MatchString(repoTree) {
		t.Fatalf("commit tree mismatch: repo=%q helper=%q", repoTree, helperTree)
	}
	wtTree, err := WorktreeTreeSHA(ctx, dir)
	if err != nil {
		t.Fatalf("WorktreeTreeSHA(clean): %v", err)
	}
	if wtTree != repoTree {
		t.Fatalf("clean worktree tree_sha %q != commit tree_sha %q", wtTree, repoTree)
	}

	// .gitignored files do not affect WorktreeTreeSHA.
	if err := os.WriteFile(filepath.Join(dir, "temp.ignored"), []byte("noise\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "ignored-dir"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ignored-dir", "artifact.bin"), []byte("skip\n"), 0600); err != nil {
		t.Fatal(err)
	}
	wtIgnored, err := WorktreeTreeSHA(ctx, dir)
	if err != nil {
		t.Fatalf("WorktreeTreeSHA(ignored): %v", err)
	}
	if wtIgnored != repoTree {
		t.Fatalf("gitignored files mutated tree_sha: got %q want %q", wtIgnored, repoTree)
	}

	// Capture real .git/index bytes before modifying the worktree and ensure WorktreeTreeSHA never mutates it.
	wtDirty := assertWorktreeTreeReadsPreserveIndex(ctx, t, dir, repoTree, r)

	// Committing the exact worktree state produces a commit whose CommitTreeSHA equals wtDirty.
	for _, args := range [][]string{
		{"add", "-A"},
		{"commit", "-m", "feat: commit edited and untracked files"},
	} {
		if _, err := r.git(ctx, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	head2, err := r.Head(ctx, "main")
	if err != nil {
		t.Fatalf("Head2: %v", err)
	}
	commitTree2, err := r.CommitTreeSHA(ctx, head2)
	if err != nil {
		t.Fatalf("CommitTreeSHA(head2): %v", err)
	}
	if commitTree2 != wtDirty {
		t.Fatalf("committed tree_sha %q != pre-commit WorktreeTreeSHA %q", commitTree2, wtDirty)
	}

	// Reject malformed or unknown SHAs in CommitTreeSHA.
	for _, bad := range []string{"", "not-a-sha", "HEAD", "0000000000000000000000000000000000000000"} {
		if _, err := r.CommitTreeSHA(ctx, bad); err == nil {
			t.Fatalf("Repository.CommitTreeSHA(%q): expected error", bad)
		}
		if _, err := CommitTreeSHA(ctx, dir, bad); err == nil {
			t.Fatalf("CommitTreeSHA(%q): expected error", bad)
		}
	}
}

func assertWorktreeTreeReadsPreserveIndex(ctx context.Context, t *testing.T, dir, repoTree string, r Repository) string {
	t.Helper()
	indexPath := filepath.Join(dir, ".git", "index")
	indexBefore, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read .git/index: %v", err)
	}

	// Editing a tracked file and adding an untracked file changes WorktreeTreeSHA without touching .git/index.
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("v2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	wtDirty, err := WorktreeTreeSHA(ctx, dir)
	if err != nil {
		t.Fatalf("WorktreeTreeSHA(dirty): %v", err)
	}
	if wtDirty == repoTree {
		t.Fatalf("dirty worktree produced identical tree_sha %q", wtDirty)
	}
	indexAfter, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read .git/index after: %v", err)
	}
	if !bytes.Equal(indexBefore, indexAfter) {
		t.Fatal("WorktreeTreeSHA mutated real .git/index")
	}
	cachedDiff, err := r.git(ctx, "diff", "--cached", "--name-only")
	if err != nil || cachedDiff != "" {
		t.Fatalf("expected clean staging area after WorktreeTreeSHA, got %q (err=%v)", cachedDiff, err)
	}
	return wtDirty
}

func TestWorktreeTreeSHAUnbornBranchAndInvalidDir(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	r := Repository{Path: dir, Branch: "main"}
	if _, err := r.git(ctx, "init", "-b", "main", "--template="); err != nil {
		t.Fatalf("git init: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("init\n"), 0600); err != nil {
		t.Fatal(err)
	}
	treeSHA, err := WorktreeTreeSHA(ctx, dir)
	if err != nil || !shaPattern.MatchString(treeSHA) {
		t.Fatalf("WorktreeTreeSHA on unborn branch failed: sha=%q err=%v", treeSHA, err)
	}

	if _, err := WorktreeTreeSHA(ctx, t.TempDir()); err == nil {
		t.Fatal("expected error for non-git directory")
	}
}
