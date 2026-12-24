package coord

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/gitcmd"
)

type poolTestRuntime struct {
	seq      atomic.Int64
	cleanups atomic.Int64
}

func (r *poolTestRuntime) GitEnv() []string {
	return []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
}

func (r *poolTestRuntime) ShortSuffix() string {
	return fmt.Sprintf("s%04d", r.seq.Add(1))
}

func (r *poolTestRuntime) Cleanup(repoPath, wtPath, branch string) {
	r.cleanups.Add(1)
	env := r.GitEnv()
	if wtPath != "" {
		rm := exec.Command("git", "-C", repoPath, "worktree", "remove", "--force", wtPath)
		rm.Env = env
		_ = rm.Run()
	}
	if branch != "" {
		br := exec.Command("git", "-C", repoPath, "branch", "-D", branch)
		br.Env = env
		_ = br.Run()
	}
}

func initPoolTestRepo(t *testing.T) (gitcheck.Repository, func(...string) string) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	runner := gitcmd.Repo{Path: dir}
	git := func(args ...string) string {
		t.Helper()
		cmd := runner.IsolatedCommand(ctx, append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	if err := os.MkdirAll(filepath.Join(dir, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "web", "app.ts"), []byte("export const v = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("web/node_modules/\nbuild/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-m", "initial")
	return gitcheck.Repository{Key: "repo", Path: dir, Branch: "main"}, git
}

func TestWorktreePoolReusePreservesWebNodeModulesAndResetsState(t *testing.T) {
	ctx := t.Context()
	repo, git := initPoolTestRepo(t)
	rt := &poolTestRuntime{}
	pool := NewWorktreePool(rt, 2)

	wt1, branch1, sha1, err := pool.Acquire(ctx, repo, "VRN-10", "R1", "agy", "main")
	if err != nil {
		t.Fatalf("Acquire #1: %v", err)
	}

	// Simulate dirty tracked edit, untracked file, ignored build dir, and web/node_modules.
	if err := os.WriteFile(filepath.Join(wt1, "README.md"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt1, "untracked.tmp"), []byte("junk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wt1, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt1, "build", "out.bin"), []byte("bin"), 0o644); err != nil {
		t.Fatal(err)
	}
	nmFile := filepath.Join(wt1, "web", "node_modules", "pkg", "index.js")
	if err := os.MkdirAll(filepath.Dir(nmFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nmFile, []byte("module.exports = 42;\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Advance main to a new commit so reuse verifies reset --hard <newSHA>.
	if err := os.WriteFile(filepath.Join(repo.Path, "README.md"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "README.md")
	git("commit", "-m", "v2")
	sha2 := git("rev-parse", "main")
	if sha2 == sha1 {
		t.Fatal("expected new commit SHA")
	}

	if ok := pool.Release(ctx, repo.Path, wt1, branch1); !ok {
		t.Fatal("expected Release to retain slot in pool")
	}
	if pool.Len(repo.Path) != 1 || !pool.Contains(wt1) {
		t.Fatalf("expected pool len=1 containing %s, got len=%d", wt1, pool.Len(repo.Path))
	}
	// Old dispatch branch must have been deleted.
	if out, err := (Worktrees{Runtime: rt}).GitOutput(ctx, repo.Path, "branch", "--list", branch1); err == nil && out != "" {
		t.Fatalf("expected old branch %s deleted, still exists: %q", branch1, out)
	}

	// Second Acquire must reuse wt1 on a new branch at sha2, cleaning junk while keeping web/node_modules.
	wt2, branch2, gotSHA2, err := pool.Acquire(ctx, repo, "VRN-10", "R1", "agy", sha2)
	if err != nil {
		t.Fatalf("Acquire #2: %v", err)
	}
	if wt2 != wt1 {
		t.Fatalf("expected pooled worktree reuse: got %s, want %s", wt2, wt1)
	}
	if branch2 == branch1 || !strings.HasPrefix(branch2, "coord/") {
		t.Fatalf("expected fresh coord/* branch, got %q (prev %q)", branch2, branch1)
	}
	if gotSHA2 != sha2 {
		t.Fatalf("expected HEAD %s, got %s", sha2, gotSHA2)
	}
	if pool.Len(repo.Path) != 0 {
		t.Fatalf("expected empty pool after reuse, got len=%d", pool.Len(repo.Path))
	}

	readme, err := os.ReadFile(filepath.Join(wt2, "README.md"))
	if err != nil || string(readme) != "v2\n" {
		t.Fatalf("expected README.md reset to v2, got %q err=%v", readme, err)
	}
	if _, err := os.Stat(filepath.Join(wt2, "untracked.tmp")); !os.IsNotExist(err) {
		t.Fatalf("expected untracked.tmp cleaned, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(wt2, "build")); !os.IsNotExist(err) {
		t.Fatalf("expected ignored build/ cleaned, err=%v", err)
	}
	if raw, err := os.ReadFile(nmFile); err != nil || string(raw) != "module.exports = 42;\n" {
		t.Fatalf("expected web/node_modules preserved, got %q err=%v", raw, err)
	}
}

func TestWorktreePoolBoundedCapacityCleansOverflow(t *testing.T) {
	ctx := t.Context()
	repo, _ := initPoolTestRepo(t)
	rt := &poolTestRuntime{}
	pool := NewWorktreePool(rt, 1)

	wt1, br1, _, err := pool.Acquire(ctx, repo, "VRN-11", "R1", "codex", "main")
	if err != nil {
		t.Fatal(err)
	}
	wt2, br2, _, err := pool.Acquire(ctx, repo, "VRN-12", "R1", "codex", "main")
	if err != nil {
		t.Fatal(err)
	}
	if !pool.Release(ctx, repo.Path, wt1, br1) {
		t.Fatal("expected first release to be pooled")
	}
	if pool.Release(ctx, repo.Path, wt2, br2) {
		t.Fatal("expected second release to overflow and be removed")
	}
	if pool.Len(repo.Path) != 1 {
		t.Fatalf("expected pool len=1, got %d", pool.Len(repo.Path))
	}
	if _, err := os.Stat(wt2); !os.IsNotExist(err) {
		t.Fatalf("expected overflow worktree %s removed, err=%v", wt2, err)
	}
	if rt.cleanups.Load() != 1 {
		t.Fatalf("expected 1 cleanup call for overflow, got %d", rt.cleanups.Load())
	}

	pool.Drain(repo.Path)
	if pool.Len(repo.Path) != 0 {
		t.Fatalf("expected pool len=0 after Drain, got %d", pool.Len(repo.Path))
	}
	if _, err := os.Stat(wt1); !os.IsNotExist(err) {
		t.Fatalf("expected drained worktree %s removed, err=%v", wt1, err)
	}
}

func TestWorktreePoolReleaseGuardsForeignAndReassignedWorktrees(t *testing.T) {
	ctx := t.Context()
	repo, _ := initPoolTestRepo(t)
	rt := &poolTestRuntime{}
	pool := NewWorktreePool(rt, 2)

	// Main checkout must never be touched.
	if pool.Release(ctx, repo.Path, repo.Path, "main") {
		t.Fatal("must reject main repo checkout")
	}
	if rt.cleanups.Load() != 0 {
		t.Fatalf("must not cleanup main repo checkout, cleanups=%d", rt.cleanups.Load())
	}

	// Reassigned worktree checked out on a different branch must not be touched by stale branch release.
	wt, br1, _, err := pool.Acquire(ctx, repo, "VRN-13", "R1", "agy", "main")
	if err != nil {
		t.Fatal(err)
	}
	if pool.Release(ctx, repo.Path, wt, "coord/vrn-13-r1-agy-stale") {
		t.Fatal("must reject release with mismatched branch")
	}
	if pool.Len(repo.Path) != 0 || rt.cleanups.Load() != 0 {
		t.Fatalf("mismatched branch release must be a no-op, len=%d cleanups=%d", pool.Len(repo.Path), rt.cleanups.Load())
	}
	if !pool.Release(context.Background(), repo.Path, wt, br1) {
		t.Fatal("expected release with matching branch to succeed")
	}
}
