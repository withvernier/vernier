package gitcheck

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gofrs/flock"
)

func mergeFixture(t *testing.T) (Repository, Integration, func(...string) string) {
	t.Helper()
	ctx := t.Context()
	r := Repository{"repo", t.TempDir(), "main"}
	git := func(args ...string) string {
		t.Helper()
		s, err := r.git(ctx, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return s
	}
	git("init", "--template=", "-b", "main")
	git("commit", "--allow-empty", "-m", "base")
	git("switch", "-c", "topic/test")
	git("commit", "--allow-empty", "-m", "first")
	first := git("rev-parse", "HEAD")
	git("commit", "--allow-empty", "-m", "second")
	tip := git("rev-parse", "HEAD")
	plans := r.Integrations(ctx, map[string]*Candidate{
		first: {Tasks: []string{"VRN-1"}},
		tip:   {Branches: []string{"topic/test"}, Tasks: []string{"VRN-2"}},
	}, nil)
	if len(plans) != 1 || len(plans[0].Warnings) != 0 || len(plans[0].Commits) != 2 {
		t.Fatal(plans)
	}
	return r, plans[0], git
}

func TestFastForwardPreservesCheckout(t *testing.T) {
	t.Parallel()
	r, p, git := mergeFixture(t)
	ctx := t.Context()
	path := filepath.Join(r.Path, "local")
	for _, contents := range []string{"staged", "unstaged"} {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		if contents == "staged" {
			git("add", "local")
		}
	}
	if err := r.CheckTarget(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.FastForward(ctx, p); err != nil {
		t.Fatal(err)
	}
	if git("rev-parse", "main") != p.SHA || git("branch", "--show-current") != p.Source || git("rev-parse", "HEAD") != p.SHA {
		t.Fatal("wrong branch moved")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "unstaged" || git("show", ":local") != "staged" {
		t.Fatal("checkout or index changed")
	}
	if r.FastForward(ctx, p) == nil {
		t.Fatal("replayed merge")
	}
}

func TestFastForwardRejectsChangedPlan(t *testing.T) {
	t.Parallel()
	r, p, git := mergeFixture(t)
	for name, change := range map[string]func(*Integration){
		"project":      func(q *Integration) { q.Repo = "elsewhere" },
		"target":       func(q *Integration) { q.Target = "other" },
		"source":       func(q *Integration) { q.Source = p.Source + "\ncommit" },
		"shorthand":    func(q *Integration) { q.Source = "@{-1}" },
		"abbreviation": func(q *Integration) { q.SHA = p.SHA[:8] },
		"warning":      func(q *Integration) { q.Warnings = []string{"blocked"} },
		"gap":          func(q *Integration) { q.Commits = q.Commits[:1] },
	} {
		t.Run(name, func(t *testing.T) {
			q := p
			change(&q)
			if r.FastForward(t.Context(), q) == nil || git("rev-parse", "main") != p.TargetHead {
				t.Fatal("invalid plan accepted")
			}
		})
	}
	git("symbolic-ref", "refs/heads/alias", "refs/heads/"+p.Source)
	q := p
	q.Source = "alias"
	if r.FastForward(t.Context(), q) == nil {
		t.Fatal("symbolic source accepted")
	}
	git("branch", "backup", "main")
	git("symbolic-ref", "refs/heads/main", "refs/heads/backup")
	if r.CheckTarget(t.Context()) == nil || r.FastForward(t.Context(), p) == nil || git("symbolic-ref", "refs/heads/main") != "refs/heads/backup" {
		t.Fatal("symbolic target accepted")
	}
}

func TestFastForwardRejectsOccupiedTarget(t *testing.T) {
	t.Parallel()
	r, p, git := mergeFixture(t)
	check := func() {
		t.Helper()
		if r.CheckTarget(t.Context()) == nil || r.FastForward(t.Context(), p) == nil || git("rev-parse", "main") != p.TargetHead {
			t.Fatal("occupied target accepted")
		}
	}
	git("switch", "main")
	check()
	git("switch", p.Source)
	git("worktree", "add", filepath.Join(t.TempDir(), "other"), "main")
	check()
}

func TestFastForwardRequiresBothExpectedTips(t *testing.T) {
	t.Parallel()
	r, p, git := mergeFixture(t)
	ctx := t.Context()
	git("commit", "--allow-empty", "-m", "unreviewed")
	if r.updateTarget(ctx, p) == nil || git("rev-parse", "main") != p.TargetHead {
		t.Fatal("updated despite stale source")
	}
	git("switch", "main")
	git("commit", "--allow-empty", "-m", "diverged")
	newMain := git("rev-parse", "HEAD")
	git("switch", "-c", "reviewed", p.SHA)
	p.Source = "reviewed"
	if r.updateTarget(ctx, p) == nil || git("rev-parse", "main") != newMain {
		t.Fatal("updated despite stale target")
	}
	p.TargetHead = newMain
	if r.FastForward(ctx, p) == nil || git("rev-parse", "main") != newMain {
		t.Fatal("accepted divergent target")
	}
}

func TestFastForwardRespectsHooksAndRechecksWorktrees(t *testing.T) {
	t.Parallel()
	r, p, git := mergeFixture(t)
	dir := t.TempDir()
	other := "other"
	git("worktree", "add", "--detach", other, "main")
	git("config", "core.hooksPath", dir)
	checkout := `unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE
git -C other -c core.hooksPath=/dev/null symbolic-ref HEAD refs/heads/main`
	for _, action := range []string{"exit 1", checkout} {
		script := "#!/bin/sh\n[ \"$1\" = prepared ] || exit 0\n" + action + "\n"
		if err := os.WriteFile(filepath.Join(dir, "reference-transaction"), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		if r.FastForward(t.Context(), p) == nil || git("rev-parse", "main") != p.TargetHead {
			t.Fatal("target changed despite hook")
		}
	}
	if git("-C", other, "branch", "--show-current") != "main" {
		t.Fatal("checkout hook did not run")
	}
}

func TestFastForwardFlockBlocksAndRespectsContext(t *testing.T) {
	t.Parallel()
	r, p, git := mergeFixture(t)
	ctx := t.Context()

	// Linked worktree must resolve the exact same `<git-common-dir>/ctx-merge.lock`.
	wtPath := filepath.Join(t.TempDir(), "wt")
	git("worktree", "add", "--detach", wtPath, p.SHA)
	wtRepo := Repository{Key: r.Key, Path: wtPath, Branch: r.Branch}

	mainLock, err := r.MergeLockPath(ctx)
	if err != nil {
		t.Fatalf("main MergeLockPath: %v", err)
	}
	wtLock, err := wtRepo.MergeLockPath(ctx)
	if err != nil {
		t.Fatalf("worktree MergeLockPath: %v", err)
	}
	if mainLock != wtLock || filepath.Base(mainLock) != "ctx-merge.lock" {
		t.Fatalf("expected shared ctx-merge.lock path across worktrees, got main=%q wt=%q", mainLock, wtLock)
	}

	// Hold an external exclusive gofrs/flock on ctx-merge.lock.
	extLock := flock.New(mainLock, flock.SetPermissions(0o600))
	if err := extLock.Lock(); err != nil {
		t.Fatalf("external flock: %v", err)
	}
	defer func() { _ = extLock.Unlock() }()

	// 1. Context timeout aborts waiting for the held lock without modifying main.
	shortCtx, cancel := context.WithTimeout(ctx, 120*time.Millisecond)
	defer cancel()
	err = wtRepo.FastForward(shortCtx, p)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context deadline exceeded while lock held, got %v", err)
	}
	if git("rev-parse", "main") != p.TargetHead {
		t.Fatal("main ref changed while lock was held")
	}

	// 1b. Explicit context cancellation also aborts waiting cleanly without modifying main.
	cancelCtx, doCancel := context.WithCancel(ctx)
	cancelDone := make(chan error, 1)
	go func() {
		cancelDone <- wtRepo.FastForward(cancelCtx, p)
	}()
	time.Sleep(50 * time.Millisecond)
	doCancel()
	if err := <-cancelDone; err == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled while lock held, got %v", err)
	}
	if git("rev-parse", "main") != p.TargetHead {
		t.Fatal("main ref changed after context cancellation")
	}

	// 2. Releasing the external lock allows a waiting FastForward to proceed and succeed.
	done := make(chan error, 1)
	started := time.Now()
	go func() {
		done <- wtRepo.FastForward(ctx, p)
	}()
	time.Sleep(100 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("FastForward returned before lock was released: %v", err)
	default:
	}
	if err := extLock.Unlock(); err != nil {
		t.Fatalf("unlock external flock: %v", err)
	}

	if err := <-done; err != nil {
		t.Fatalf("FastForward after lock release failed: %v", err)
	}
	if elapsed := time.Since(started); elapsed < 90*time.Millisecond {
		t.Fatalf("FastForward did not wait for lock release (elapsed=%v)", elapsed)
	}
	if git("rev-parse", "main") != p.SHA {
		t.Fatalf("expected main=%s, got %s", p.SHA, git("rev-parse", "main"))
	}
}

func TestFastForwardConcurrentSerialization(t *testing.T) {
	t.Parallel()
	r, p1, git := mergeFixture(t)
	ctx := t.Context()

	// Create a second independent topic branch based on the same TargetHead in a linked worktree.
	wtPath := filepath.Join(t.TempDir(), "wt-second")
	git("worktree", "add", "-b", "topic/second", wtPath, p1.TargetHead)
	if _, err := gitDirRaw(ctx, wtPath, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "second branch"); err != nil {
		t.Fatalf("commit in wt-second: %v", err)
	}
	sha2 := git("rev-parse", "topic/second")
	plans2 := r.Integrations(ctx, map[string]*Candidate{
		sha2: {Branches: []string{"topic/second"}, Tasks: []string{"VRN-3"}},
	}, nil)
	if len(plans2) != 1 {
		t.Fatalf("expected second integration plan, got %+v", plans2)
	}
	p2 := plans2[0]
	wtRepo := Repository{Key: r.Key, Path: wtPath, Branch: r.Branch}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	start := make(chan struct{})

	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		errs[0] = r.FastForward(ctx, p1)
	}()
	go func() {
		defer wg.Done()
		<-start
		errs[1] = wtRepo.FastForward(ctx, p2)
	}()

	close(start)
	wg.Wait()

	successes := 0
	for _, err := range errs {
		if err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("expected exactly 1 concurrent FastForward to succeed and 1 to see stale target, got errs=%v", errs)
	}
	mainHead := git("rev-parse", "main")
	if mainHead != p1.SHA && mainHead != p2.SHA {
		t.Fatalf("unexpected main head after concurrent FastForward: %s", mainHead)
	}
}
