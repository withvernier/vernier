package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/gitcheck"
	"vernier/internal/schedule"
)

func sampleScheduleReport(task string) schedule.Report {
	return schedule.Report{
		Compatible: []schedule.Part{{
			Task:      task,
			Part:      "R1",
			Plan:      1,
			Paths:     []string{"internal/a.go"},
			Depends:   []string{"R0"},
			StackBase: &schedule.StackBase{Part: "R0", SHA: "abc", ExtraParents: []string{"def"}},
		}},
		Waiting: []schedule.Waiting{{
			Task:    task,
			Part:    "R2",
			Paths:   []string{"internal/b.go"},
			Unblock: &schedule.UnblockHint{Action: "wait", Hint: "hint"},
			Reasons: []schedule.Reason{{
				Code:      "dependency",
				Paths:     []string{"internal/a.go"},
				Owner:     &schedule.Owner{Task: task, Part: "R1"},
				Depends:   []string{"R1"},
				Files:     []string{"spec.md"},
				Providers: []string{"prov"},
			}},
		}},
		Active:      []schedule.Active{{Task: task, Part: "R0", Paths: []string{"internal/init.go"}}},
		BusyHolders: []schedule.Holder{{Holder: "worker-1", Task: task, Part: "R0", Run: 10}},
	}
}

func TestScheduleCacheSingleflightCoalescesAndClones(t *testing.T) {
	t.Parallel()

	var cache scheduleCache
	key := scheduleCacheKey{rev: 10, activeBranch: "main", targetHead: "repo=main:aaaa;"}

	var builds atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})

	build := func(_ context.Context) (schedule.Report, json.RawMessage, error) {
		if builds.Add(1) == 1 {
			close(started)
		}
		<-release
		return sampleScheduleReport("VRN-10"), json.RawMessage(`{"rev":10}`), nil
	}

	const waiters = 8
	var wg sync.WaitGroup
	errs := make(chan error, waiters)
	results := make(chan schedule.Report, waiters)

	for range waiters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rep, raw, err := cache.getOrBuild(t.Context(), key, build)
			if err != nil {
				errs <- err
				return
			}
			// Mutate returned report and raw state to confirm deep isolation across callers.
			rep.Compatible[0].Paths[0] = "mutated.go"
			rep.Compatible[0].StackBase.ExtraParents[0] = "mutated-sha"
			rep.Waiting[0].Unblock.Hint = "mutated-hint"
			rep.Waiting[0].Reasons[0].Owner.Part = "MUTATED"
			raw[0] = 'X'
			results <- rep
		}()
	}

	<-started
	time.Sleep(25 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)
	close(results)

	for err := range errs {
		t.Fatalf("unexpected concurrent getOrBuild error: %v", err)
	}
	if got := builds.Load(); got != 1 {
		t.Fatalf("singleflight executed build %d times for %d concurrent callers, want 1", got, waiters)
	}

	// Subsequent hit must see pristine unmutated data and zero extra builds.
	rep, raw, err := cache.getOrBuild(t.Context(), key, build)
	if err != nil {
		t.Fatalf("cached getOrBuild error: %v", err)
	}
	if got := builds.Load(); got != 1 {
		t.Fatalf("cached hit triggered build, total=%d want 1", got)
	}
	if rep.Compatible[0].Paths[0] != "internal/a.go" ||
		rep.Compatible[0].StackBase.ExtraParents[0] != "def" ||
		rep.Waiting[0].Unblock.Hint != "hint" ||
		rep.Waiting[0].Reasons[0].Owner.Part != "R1" ||
		string(raw) != `{"rev":10}` {
		t.Fatalf("cached report/raw was mutated by caller: rep=%+v raw=%s", rep, string(raw))
	}
}

func TestScheduleCacheLeaderCancelDoesNotPoisonFollower(t *testing.T) {
	t.Parallel()

	var cache scheduleCache
	key := scheduleCacheKey{rev: 20, activeBranch: "main", targetHead: "repo=main:bbbb;"}

	started := make(chan struct{})
	release := make(chan struct{})
	var builds atomic.Int32
	build := func(ctx context.Context) (schedule.Report, json.RawMessage, error) {
		if builds.Add(1) == 1 {
			close(started)
		}
		<-release
		if err := ctx.Err(); err != nil {
			return schedule.Report{}, nil, err
		}
		return sampleScheduleReport("VRN-20"), json.RawMessage(`{"rev":20}`), nil
	}

	leaderCtx, cancelLeader := context.WithCancel(t.Context())
	leaderErr := make(chan error, 1)
	go func() {
		_, _, err := cache.getOrBuild(leaderCtx, key, build)
		leaderErr <- err
	}()
	<-started

	followerRes := make(chan error, 1)
	go func() {
		rep, _, err := cache.getOrBuild(t.Context(), key, build)
		if err == nil && (len(rep.Compatible) != 1 || rep.Compatible[0].Task != "VRN-20") {
			err = errors.New("unexpected follower report")
		}
		followerRes <- err
	}()
	time.Sleep(25 * time.Millisecond)

	cancelLeader()
	if err := <-leaderErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("leader err = %v, want context.Canceled", err)
	}

	close(release)
	if err := <-followerRes; err != nil {
		t.Fatalf("follower must succeed after leader cancel, got: %v", err)
	}
	if got := builds.Load(); got != 1 {
		t.Fatalf("expected 1 singleflight build, got %d", got)
	}
}

func TestScheduleCacheInvalidationAndErrorsNotCached(t *testing.T) {
	t.Parallel()

	var cache scheduleCache
	var builds atomic.Int32
	baseKey := scheduleCacheKey{rev: 30, activeBranch: "main", targetHead: "repo=main:1111;", prioritySig: "VRN-1=p0;"}

	// Errors must not be cached.
	boom := errors.New("temporary failure")
	_, _, err := cache.getOrBuild(t.Context(), baseKey, func(context.Context) (schedule.Report, json.RawMessage, error) {
		builds.Add(1)
		return schedule.Report{}, nil, boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("expected boom, got %v", err)
	}

	// Report with Failure != nil must not be cached either.
	failRep := schedule.Report{Failure: &schedule.AssessmentFailure{Code: "assessment_timeout", Message: "timeout"}}
	_, _, err = cache.getOrBuild(t.Context(), baseKey, func(context.Context) (schedule.Report, json.RawMessage, error) {
		builds.Add(1)
		return failRep, nil, failRep.Failure
	})
	if err == nil {
		t.Fatal("expected assessment failure")
	}

	okBuild := func(task string) func(context.Context) (schedule.Report, json.RawMessage, error) {
		return func(context.Context) (schedule.Report, json.RawMessage, error) {
			builds.Add(1)
			return sampleScheduleReport(task), json.RawMessage(`{"ok":true}`), nil
		}
	}

	if _, _, err := cache.getOrBuild(t.Context(), baseKey, okBuild("VRN-30")); err != nil {
		t.Fatalf("first ok build failed: %v", err)
	}
	if builds.Load() != 3 {
		t.Fatalf("expected 3 builds (2 failed + 1 ok), got %d", builds.Load())
	}

	// Same key hits cache.
	if _, _, err := cache.getOrBuild(t.Context(), baseKey, okBuild("VRN-30")); err != nil {
		t.Fatalf("cache hit failed: %v", err)
	}
	if builds.Load() != 3 {
		t.Fatalf("expected cache hit with 3 total builds, got %d", builds.Load())
	}

	// Changing targetHead, rev, activeBranch, or prioritySig must miss and rebuild.
	variants := []scheduleCacheKey{
		{rev: 30, activeBranch: "main", targetHead: "repo=main:2222;", prioritySig: "VRN-1=p0;"},
		{rev: 31, activeBranch: "main", targetHead: "repo=main:2222;", prioritySig: "VRN-1=p0;"},
		{rev: 31, activeBranch: "feat/a", targetHead: "repo=main:2222;", prioritySig: "VRN-1=p0;"},
		{rev: 31, activeBranch: "feat/a", targetHead: "repo=main:2222;", prioritySig: "VRN-1=p1;"},
	}
	for i, k := range variants {
		if _, _, err := cache.getOrBuild(t.Context(), k, okBuild("VRN-31")); err != nil {
			t.Fatalf("variant %d build failed: %v", i, err)
		}
	}
	if got := builds.Load(); got != 7 {
		t.Fatalf("expected 7 total builds after 4 key changes, got %d", got)
	}

	// Older rev finishing late must not evict newer cached rev (31).
	olderKey := scheduleCacheKey{rev: 29, activeBranch: "main", targetHead: "repo=main:0000;"}
	if _, _, err := cache.getOrBuild(t.Context(), olderKey, okBuild("VRN-29")); err != nil {
		t.Fatalf("older rev build failed: %v", err)
	}
	lastKey := variants[len(variants)-1]
	if _, _, err := cache.getOrBuild(t.Context(), lastKey, okBuild("VRN-31")); err != nil {
		t.Fatalf("newer rev lookup after older rev build failed: %v", err)
	}
	if got := builds.Load(); got != 8 {
		t.Fatalf("newer rev (31) should still be cached (builds=8), got %d", got)
	}

	// Explicit invalidate forces rebuild on the same key.
	cache.invalidate()
	if _, _, err := cache.getOrBuild(t.Context(), lastKey, okBuild("VRN-31")); err != nil {
		t.Fatalf("post-invalidate build failed: %v", err)
	}
	if got := builds.Load(); got != 9 {
		t.Fatalf("expected rebuild after invalidate (builds=9), got %d", got)
	}
}

func TestScheduleCacheResolveTargetHeadDetectsGitCommit(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@local",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@local",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "a.txt")
	runGit("commit", "-m", "init")

	svc := &Services{
		Workspace: Workspace{
			Repos: map[string]gitcheck.Repository{
				"proj": {Key: "proj", Path: dir, Branch: "main"},
			},
		},
	}

	head1, ok := svc.resolveScheduleTargetHead(t.Context(), "main")
	if !ok || head1 == "" {
		t.Fatalf("first resolveScheduleTargetHead = (%q, %v), want non-empty, true", head1, ok)
	}

	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "a.txt")
	runGit("commit", "-m", "second")

	head2, ok := svc.resolveScheduleTargetHead(t.Context(), "main")
	if !ok || head2 == "" || head2 == head1 {
		t.Fatalf("second resolveScheduleTargetHead = (%q, %v), want different from %q", head2, ok, head1)
	}

	if _, err := svc.CachedScheduleReport(t.Context()); err == nil {
		t.Fatal("expected error when DB is nil")
	}
}
