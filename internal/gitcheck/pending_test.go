package gitcheck

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestPendingUnavailable(t *testing.T) {
	r, git, _ := newDivergenceFixture(t)
	target := git("rev-parse", "HEAD")
	before := snapshotRepo(t, r)
	for _, sha := range []string{"--help", strings.Repeat("a", 40)} {
		if _, err := r.PendingOutside(t.Context(), sha, target, target); err == nil {
			t.Fatalf("invalid result %s", sha)
		}
	}
	assertSnapshotEqual(t, before, snapshotRepo(t, r))
}

func TestPendingOutsideHistories(t *testing.T) {
	r, git, _ := newDivergenceFixture(t)
	base := git("rev-parse", "HEAD")
	git("commit", "--allow-empty", "-m", "result")
	result := git("rev-parse", "HEAD")
	git("commit", "--allow-empty", "-m", "successor")
	head := git("rev-parse", "HEAD")
	for _, test := range []struct {
		target, tip string
		outside     bool
	}{{base, base, true}, {head, base, false}, {base, head, false}} {
		if outside, err := r.PendingOutside(t.Context(), result, test.target, test.tip); err != nil || outside != test.outside {
			t.Fatalf("histories %+v: %v, %v", test, outside, err)
		}
	}
}

func TestPendingOutsideMemoizesAncestorLookup(t *testing.T) {
	pendingAncestorCache.clear()
	t.Cleanup(pendingAncestorCache.clear)

	r, git, _ := newDivergenceFixture(t)
	base := git("rev-parse", "HEAD")
	git("commit", "--allow-empty", "-m", "result")
	result := git("rev-parse", "HEAD")
	git("commit", "--allow-empty", "-m", "successor")
	head := git("rev-parse", "HEAD")

	orig := isAncestorCheck
	t.Cleanup(func() { isAncestorCheck = orig })

	var calls atomic.Int32
	isAncestorCheck = func(repo Repository, ctx context.Context, ancestorSHA, descendantSHA string) (bool, error) {
		calls.Add(1)
		return repo.isAncestor(ctx, ancestorSHA, descendantSHA)
	}

	// ancestor=true: result is in head -> outside=false; repeated calls hit cache.
	for i := 0; i < 5; i++ {
		outside, err := r.PendingOutside(t.Context(), result, head, base)
		if err != nil || outside {
			t.Fatalf("iter %d (ancestor=true): got outside=%v err=%v, want false nil", i, outside, err)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected 1 git merge-base call for memoized ancestor=true, got %d", got)
	}

	// ancestor=false: result is not in base -> outside=true; repeated calls hit cache.
	for i := 0; i < 5; i++ {
		outside, err := r.PendingOutside(t.Context(), result, base, base)
		if err != nil || !outside {
			t.Fatalf("iter %d (ancestor=false): got outside=%v err=%v, want true nil", i, outside, err)
		}
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("expected 2 total git merge-base calls after ancestor=false, got %d", got)
	}

	// Even if git starts failing transiently, memoized entries never flap.
	isAncestorCheck = func(Repository, context.Context, string, string) (bool, error) {
		calls.Add(1)
		return false, errors.New("simulated transient git failure")
	}
	if outside, err := r.PendingOutside(t.Context(), result, head, base); err != nil || outside {
		t.Fatalf("cached ancestor=true flapped: outside=%v err=%v", outside, err)
	}
	if outside, err := r.PendingOutside(t.Context(), result, base, base); err != nil || !outside {
		t.Fatalf("cached ancestor=false flapped: outside=%v err=%v", outside, err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("expected 0 new git calls on cache hits, total calls=%d", got)
	}
}

func TestPendingOutsideRetryAndContextCanceled(t *testing.T) {
	pendingAncestorCache.clear()
	t.Cleanup(pendingAncestorCache.clear)

	r := Repository{Key: "k", Path: t.TempDir(), Branch: "main"}
	shaA := strings.Repeat("1", 40)
	shaB := strings.Repeat("2", 40)
	shaC := strings.Repeat("3", 40)
	shaD := strings.Repeat("4", 64)

	orig := isAncestorCheck
	t.Cleanup(func() { isAncestorCheck = orig })

	// Transient error retries once and caches the recovered result.
	var attempts atomic.Int32
	isAncestorCheck = func(Repository, context.Context, string, string) (bool, error) {
		if attempts.Add(1) == 1 {
			return false, errors.New("transient process error")
		}
		return true, nil
	}
	if outside, err := r.PendingOutside(t.Context(), shaA, shaB, shaB); err != nil || outside {
		t.Fatalf("retry recovery failed: outside=%v err=%v", outside, err)
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("expected 2 attempts (1 retry), got %d", got)
	}
	// Third lookup must be served from cache without calling git.
	if outside, err := r.PendingOutside(t.Context(), shaA, shaB, shaB); err != nil || outside {
		t.Fatalf("cached after retry failed: outside=%v err=%v", outside, err)
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("expected cache hit after retry, attempts=%d", got)
	}

	// Persistent error retries once, returns stable error, and is not cached.
	attempts.Store(0)
	isAncestorCheck = func(Repository, context.Context, string, string) (bool, error) {
		attempts.Add(1)
		return false, errors.New("persistent failure")
	}
	if _, err := r.PendingOutside(t.Context(), shaC, shaD, shaD); err == nil || !strings.Contains(err.Error(), "не удалось проверить включение результата в Git") {
		t.Fatalf("expected git check error, got %v", err)
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("expected 2 attempts on persistent non-canceled error, got %d", got)
	}

	// context.Canceled must NOT retry.
	attempts.Store(0)
	isAncestorCheck = func(Repository, context.Context, string, string) (bool, error) {
		attempts.Add(1)
		return false, context.Canceled
	}
	if _, err := r.PendingOutside(t.Context(), shaC, shaD, shaD); err == nil {
		t.Fatal("expected error on context.Canceled")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("expected 1 attempt (no retry) on context.Canceled, got %d", got)
	}
}

func TestPendingOutsideCacheBoundedAndConcurrent(t *testing.T) {
	c := newAncestorCache(2)
	k1 := ancestorCacheKey{repoPath: "/repo", ancestorSHA: strings.Repeat("a", 40), descendantSHA: strings.Repeat("b", 40)}
	k2 := ancestorCacheKey{repoPath: "/repo", ancestorSHA: strings.Repeat("c", 40), descendantSHA: strings.Repeat("d", 40)}
	k3 := ancestorCacheKey{repoPath: "/repo", ancestorSHA: strings.Repeat("e", 40), descendantSHA: strings.Repeat("f", 40)}

	c.put(k1, true)
	c.put(k2, false)
	c.put(k3, true)

	if _, ok := c.get(k1); ok {
		t.Fatal("expected oldest entry k1 to be evicted at bound=2")
	}
	if v, ok := c.get(k2); !ok || v {
		t.Fatalf("expected k2=false, got %v %v", v, ok)
	}
	if v, ok := c.get(k3); !ok || !v {
		t.Fatalf("expected k3=true, got %v %v", v, ok)
	}

	r, git, _ := newDivergenceFixture(t)
	base := git("rev-parse", "HEAD")
	git("commit", "--allow-empty", "-m", "result")
	result := git("rev-parse", "HEAD")
	git("commit", "--allow-empty", "-m", "successor")
	head := git("rev-parse", "HEAD")

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				if out, err := r.PendingOutside(t.Context(), result, head, base); err != nil || out {
					t.Errorf("concurrent ancestor=true: out=%v err=%v", out, err)
				}
				if out, err := r.PendingOutside(t.Context(), result, base, base); err != nil || !out {
					t.Errorf("concurrent ancestor=false: out=%v err=%v", out, err)
				}
			}
		}()
	}
	wg.Wait()
}
