package gitcheck

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func worktreeFixture(t *testing.T) (Repository, func(string, ...string) string) {
	t.Helper()
	ctx := t.Context()
	root := t.TempDir()
	r := Repository{Key: "repo", Path: root, Branch: "main"}
	runGit := func(dir string, args ...string) string {
		t.Helper()
		out, err := gitDirRaw(ctx, dir, args...)
		if err != nil {
			t.Fatalf("git -C %s %v: %v (out=%q)", dir, args, err, out)
		}
		return out
	}
	runGit(root, "init", "--template=", "-b", "main")
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit(root, "add", "README.md")
	runGit(root, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "init")
	resolved, err := filepath.EvalSymlinks(root)
	if err == nil {
		r.Path = resolved
	}
	return r, runGit
}

func TestClassifyAndPruneThreeWorktrees(t *testing.T) {
	t.Parallel()
	r, runGit := worktreeFixture(t)
	ctx := t.Context()
	wtBase := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(wtBase); err == nil {
		wtBase = resolved
	}

	// 1. Merged & clean worktree.
	wtClean := filepath.Join(wtBase, "wt-clean")
	runGit(r.Path, "worktree", "add", "-b", "feat/clean", wtClean, "main")

	// 2. Merged & dirty worktree (modified tracked file + untracked file).
	wtDirty := filepath.Join(wtBase, "wt-dirty")
	runGit(r.Path, "worktree", "add", "-b", "feat/dirty", wtDirty, "main")
	if err := os.WriteFile(filepath.Join(wtDirty, "README.md"), []byte("dirty change\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDirty, "untracked.txt"), []byte("wip\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// 3. Clean & unmerged worktree (new commit not in main).
	wtUnmerged := filepath.Join(wtBase, "wt-unmerged")
	runGit(r.Path, "worktree", "add", "-b", "feat/unmerged", wtUnmerged, "main")
	if err := os.WriteFile(filepath.Join(wtUnmerged, "new.txt"), []byte("unmerged\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit(wtUnmerged, "add", "new.txt")
	runGit(wtUnmerged, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "unmerged work")

	// Read-only classification with staleAfter=0.
	audit, err := r.ClassifyStaleWorktrees(ctx, 0)
	if err != nil {
		t.Fatalf("ClassifyStaleWorktrees: %v", err)
	}
	if len(audit.SafeToPrune) != 1 {
		t.Fatalf("expected 1 SafeToPrune, got %+v", audit.SafeToPrune)
	}
	if canonicalPath(audit.SafeToPrune[0].Path) != canonicalPath(wtClean) || audit.SafeToPrune[0].Reason != "merged_clean" {
		t.Fatalf("unexpected SafeToPrune[0]: %+v", audit.SafeToPrune[0])
	}

	if len(audit.NeedsAttention) != 2 {
		t.Fatalf("expected 2 NeedsAttention, got %+v", audit.NeedsAttention)
	}
	reasons := map[string]string{}
	for _, item := range audit.NeedsAttention {
		reasons[canonicalPath(item.Path)] = item.Reason
	}
	if reasons[canonicalPath(wtDirty)] != "dirty" {
		t.Fatalf("expected wt-dirty reason 'dirty', got %+v", reasons)
	}
	if reasons[canonicalPath(wtUnmerged)] != "unmerged" {
		t.Fatalf("expected wt-unmerged reason 'unmerged', got %+v", reasons)
	}

	// Verify read-only audit did not delete anything.
	for _, p := range []string{wtClean, wtDirty, wtUnmerged} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("read-only audit modified %s: %v", p, err)
		}
	}

	// Safe prune removes ONLY wt-clean.
	pruned, err := r.PruneSafeWorktrees(ctx, 0)
	if err != nil {
		t.Fatalf("PruneSafeWorktrees: %v", err)
	}
	if len(pruned.Errors) != 0 {
		t.Fatalf("unexpected prune errors: %+v", pruned.Errors)
	}
	if len(pruned.Pruned) != 1 || canonicalPath(pruned.Pruned[0].Path) != canonicalPath(wtClean) {
		t.Fatalf("expected only wt-clean pruned, got %+v", pruned.Pruned)
	}
	if _, err := os.Stat(wtClean); !os.IsNotExist(err) {
		t.Fatalf("wt-clean should be removed, stat err=%v", err)
	}
	// Verify wt-dirty and wt-unmerged are completely preserved.
	if data, err := os.ReadFile(filepath.Join(wtDirty, "README.md")); err != nil || string(data) != "dirty change\n" {
		t.Fatalf("wt-dirty modified or missing: %q %v", string(data), err)
	}
	if data, err := os.ReadFile(filepath.Join(wtDirty, "untracked.txt")); err != nil || string(data) != "wip\n" {
		t.Fatalf("wt-dirty untracked file missing: %q %v", string(data), err)
	}
	if data, err := os.ReadFile(filepath.Join(wtUnmerged, "new.txt")); err != nil || string(data) != "unmerged\n" {
		t.Fatalf("wt-unmerged modified or missing: %q %v", string(data), err)
	}
	// Verify merged branch feat/clean was safely deleted while feat/dirty and feat/unmerged remain.
	if _, err := r.Head(ctx, "feat/clean"); err == nil {
		t.Fatal("expected merged branch feat/clean to be deleted")
	}
	if _, err := r.Head(ctx, "feat/dirty"); err != nil {
		t.Fatalf("expected feat/dirty branch preserved: %v", err)
	}
	if _, err := r.Head(ctx, "feat/unmerged"); err != nil {
		t.Fatalf("expected feat/unmerged branch preserved: %v", err)
	}
}

func TestClassifyStaleThresholdLockedCurrentAndFailClosed(t *testing.T) {
	t.Parallel()
	r, runGit := worktreeFixture(t)
	ctx := t.Context()
	wtBase := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(wtBase); err == nil {
		wtBase = resolved
	}

	wtFresh := filepath.Join(wtBase, "wt-fresh")
	runGit(r.Path, "worktree", "add", "-b", "feat/fresh", wtFresh, "main")

	wtLocked := filepath.Join(wtBase, "wt-locked")
	runGit(r.Path, "worktree", "add", "-b", "feat/locked", wtLocked, "main")
	runGit(r.Path, "worktree", "lock", "--reason", "in use", wtLocked)

	wtDetachedUnmerged := filepath.Join(wtBase, "wt-detached")
	runGit(r.Path, "worktree", "add", "--detach", wtDetachedUnmerged, "main")
	runGit(wtDetachedUnmerged, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "detached work")

	wtBroken := filepath.Join(wtBase, "wt-broken")
	runGit(r.Path, "worktree", "add", "-b", "feat/broken", wtBroken, "main")
	// Corrupt the linked worktree .git pointer so git status fails (fail-closed).
	if err := os.WriteFile(filepath.Join(wtBroken, ".git"), []byte("gitdir: /nonexistent/path\n"), 0600); err != nil {
		t.Fatal(err)
	}

	wtMissing := filepath.Join(wtBase, "wt-missing")
	runGit(r.Path, "worktree", "add", "-b", "feat/missing", wtMissing, "main")
	if err := os.RemoveAll(wtMissing); err != nil {
		t.Fatal(err)
	}

	// 1. Fresh worktree with 72h stale threshold stays Active (not SafeToPrune).
	now := time.Now()
	audit, err := r.classifyStaleWorktrees(ctx, 72*time.Hour, now, r.Path, nil)
	if err != nil {
		t.Fatalf("classifyStaleWorktrees(72h): %v", err)
	}
	if len(audit.SafeToPrune) != 1 || canonicalPath(audit.SafeToPrune[0].Path) != canonicalPath(wtMissing) || audit.SafeToPrune[0].Reason != "missing_dir" {
		t.Fatalf("expected only wt-missing in SafeToPrune when fresh, got %+v", audit.SafeToPrune)
	}
	if len(audit.Active) != 1 || canonicalPath(audit.Active[0].Path) != canonicalPath(wtFresh) || audit.Active[0].Reason != "active" {
		t.Fatalf("expected wt-fresh to be retained, got %+v", audit.Active)
	}
	fresh := audit.Active[0]
	if left, err := time.ParseDuration(fresh.RetentionLeft); err != nil || left <= 0 || left > 72*time.Hour || fresh.MergeStatus != "merged" {
		t.Fatalf("invalid retention or merge status: %+v, parsed=%v err=%v", fresh, left, err)
	}
	needs := map[string]string{}
	for _, item := range audit.NeedsAttention {
		needs[canonicalPath(item.Path)] = item.Reason
		if item.Path == wtBroken && (item.GitError == "" || item.MergeStatus != "unknown") {
			t.Fatalf("failed inspection must report the failure and unknown merge status: %+v", item)
		}
	}
	if needs[canonicalPath(wtLocked)] != "locked" {
		t.Fatalf("expected wt-locked reason 'locked', got %+v", needs)
	}
	if needs[canonicalPath(wtDetachedUnmerged)] != "unmerged" {
		t.Fatalf("expected wt-detached reason 'unmerged', got %+v", needs)
	}
	if needs[canonicalPath(wtBroken)] != "git_error" {
		t.Fatalf("expected wt-broken reason 'git_error', got %+v", needs)
	}

	// 2. When 73h have passed, wt-fresh becomes SafeToPrune unless it is cwd.
	future := now.Add(73 * time.Hour)
	auditCwd, err := r.classifyStaleWorktrees(ctx, 72*time.Hour, future, wtFresh, nil)
	if err != nil {
		t.Fatalf("classifyStaleWorktrees(cwd=wtFresh): %v", err)
	}
	for _, item := range auditCwd.SafeToPrune {
		if canonicalPath(item.Path) == canonicalPath(wtFresh) {
			t.Fatalf("cwd worktree must never be SafeToPrune: %+v", auditCwd.SafeToPrune)
		}
	}
	if len(auditCwd.Active) != 1 || auditCwd.Active[0].Reason != "current_dir" {
		t.Fatalf("expected wt-fresh protected as current_dir, got %+v", auditCwd.Active)
	}

	// 3. When cwd is outside wt-fresh and 73h have passed, wt-fresh and wt-missing are pruned,
	// while locked, detached unmerged, and broken remain untouched.
	pruned, err := r.pruneSafeWorktrees(ctx, 72*time.Hour, future, r.Path, nil)
	if err != nil {
		t.Fatalf("pruneSafeWorktrees: %v", err)
	}
	if len(pruned.Errors) != 0 {
		t.Fatalf("unexpected prune errors: %+v", pruned.Errors)
	}
	if len(pruned.Pruned) != 2 {
		t.Fatalf("expected 2 pruned (wt-fresh + wt-missing), got %+v", pruned.Pruned)
	}
	if _, err := os.Stat(wtFresh); !os.IsNotExist(err) {
		t.Fatalf("expected wt-fresh removed, stat err=%v", err)
	}
	for _, keep := range []string{r.Path, wtLocked, wtDetachedUnmerged, wtBroken} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("protected worktree %s was removed: %v", keep, err)
		}
	}
}

func TestProtectedWorktreesNeverPrunedEvenAtZeroStaleAfter(t *testing.T) {
	t.Parallel()
	r, runGit := worktreeFixture(t)
	ctx := t.Context()
	wtBase := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(wtBase); err == nil {
		wtBase = resolved
	}

	wtActive := filepath.Join(wtBase, "wt-active-run")
	wtSubProtected := filepath.Join(wtBase, "wt-sub-protected")
	wtInactive := filepath.Join(wtBase, "wt-inactive")
	wtProtectedMissing := filepath.Join(wtBase, "wt-protected-missing")

	runGit(r.Path, "worktree", "add", "-b", "feat/active-run", wtActive, "main")
	runGit(r.Path, "worktree", "add", "-b", "feat/sub-protected", wtSubProtected, "main")
	runGit(r.Path, "worktree", "add", "-b", "feat/inactive", wtInactive, "main")
	runGit(r.Path, "worktree", "add", "-b", "feat/protected-missing", wtProtectedMissing, "main")
	if err := os.RemoveAll(wtProtectedMissing); err != nil {
		t.Fatal(err)
	}
	nestedDir := filepath.Join(wtSubProtected, "nested")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}

	protected := map[string]bool{
		wtActive:           true,
		nestedDir:          true,
		wtProtectedMissing: true,
	}

	audit, err := r.ClassifyStaleWorktrees(ctx, 0, protected)
	if err != nil {
		t.Fatalf("ClassifyStaleWorktrees: %v", err)
	}
	if len(audit.SafeToPrune) != 1 || canonicalPath(audit.SafeToPrune[0].Path) != canonicalPath(wtInactive) {
		t.Fatalf("expected only wt-inactive in SafeToPrune, got %+v", audit.SafeToPrune)
	}
	if len(audit.Active) != 3 {
		t.Fatalf("expected 3 protected worktrees in Active, got %+v", audit.Active)
	}
	for _, wt := range audit.Active {
		if wt.Reason != "active_run" {
			t.Fatalf("expected reason active_run for protected worktree %s, got %+v", wt.Path, wt)
		}
	}

	pruned, err := r.PruneSafeWorktrees(ctx, 0, protected)
	if err != nil {
		t.Fatalf("PruneSafeWorktrees: %v", err)
	}
	if len(pruned.Errors) != 0 {
		t.Fatalf("unexpected prune errors: %+v", pruned.Errors)
	}
	if len(pruned.Pruned) != 1 || canonicalPath(pruned.Pruned[0].Path) != canonicalPath(wtInactive) {
		t.Fatalf("expected only wt-inactive pruned, got %+v", pruned.Pruned)
	}
	if _, err := os.Stat(wtInactive); !os.IsNotExist(err) {
		t.Fatalf("expected wt-inactive removed, stat err=%v", err)
	}
	for _, keep := range []string{wtActive, wtSubProtected} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("protected worktree %s must remain intact: %v", keep, err)
		}
	}
	if _, err := r.Head(ctx, "feat/active-run"); err != nil {
		t.Fatalf("protected branch feat/active-run must remain intact: %v", err)
	}
}
