package projection

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func installFreshnessTestHooks(
	t *testing.T,
	nowFn func() time.Time,
	ttl time.Duration,
	detectFn func(context.Context, string, string, BuildInfo) (bool, string),
) {
	t.Helper()
	prevBuild := GetBuildInfo()
	resetBinaryFreshnessCache()
	waitBinaryFreshnessBackground()

	binaryFreshnessCache.mu.Lock()
	binaryFreshnessCache.nowFn = nowFn
	binaryFreshnessCache.ttl = ttl
	binaryFreshnessCache.detectFn = detectFn
	binaryFreshnessCache.mu.Unlock()

	t.Cleanup(func() {
		resetBinaryFreshnessCache()
		waitBinaryFreshnessBackground()
		binaryFreshnessCache.mu.Lock()
		binaryFreshnessCache.nowFn = nil
		binaryFreshnessCache.ttl = 0
		binaryFreshnessCache.detectFn = nil
		binaryFreshnessCache.mu.Unlock()
		SetBuildInfo(prevBuild)
	})
}

func writeTimedFile(t *testing.T, path string, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte("package sample\n"), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatalf("chtimes %s: %v", path, err)
	}
}

func TestFindNewestDeskSourceFileEarlyExitAndFullScan(t *testing.T) {
	repo := t.TempDir()
	base := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	// First alphabetically in cmd/vrn-desk is newer than base.
	writeTimedFile(t, filepath.Join(repo, "cmd", "vrn-desk", "a_newer.go"), base.Add(10*time.Second))
	for i := 0; i < 20; i++ {
		name := fmt.Sprintf("b_old_%02d.go", i)
		writeTimedFile(t, filepath.Join(repo, "cmd", "vrn-desk", name), base.Add(-10*time.Second))
	}
	for i := 0; i < 50; i++ {
		name := fmt.Sprintf("file_%02d.go", i)
		writeTimedFile(t, filepath.Join(repo, "internal", "pkg", name), base.Add(-5*time.Second))
	}
	// Even newer file in web/src to distinguish early-exit from full scan.
	writeTimedFile(t, filepath.Join(repo, "web", "src", "App.tsx"), base.Add(20*time.Second))
	const totalFiles = 1 + 20 + 50 + 1

	t.Run("early_exit_stops_on_first_newer_file", func(t *testing.T) {
		var statCount int
		file, mt := findNewestDeskSourceFileWithHook(repo, base, func(string) {
			statCount++
		})
		if file != "cmd/vrn-desk/a_newer.go" {
			t.Fatalf("expected cmd/vrn-desk/a_newer.go, got %q", file)
		}
		if !mt.After(base) {
			t.Fatalf("expected mtime after %v, got %v", base, mt)
		}
		if statCount != 1 {
			t.Fatalf("expected early exit after 1 stat, got %d (out of %d files)", statCount, totalFiles)
		}
	})

	t.Run("zero_binMtime_preserves_full_scan", func(t *testing.T) {
		var statCount int
		file, mt := findNewestDeskSourceFileWithHook(repo, time.Time{}, func(string) {
			statCount++
		})
		if statCount != totalFiles {
			t.Fatalf("expected full scan of %d files, got %d", totalFiles, statCount)
		}
		if file != "web/src/App.tsx" {
			t.Fatalf("expected globally newest file web/src/App.tsx, got %q", file)
		}
		if !mt.Equal(base.Add(20 * time.Second)) {
			t.Fatalf("expected mtime %v, got %v", base.Add(20*time.Second), mt)
		}
	})

	t.Run("all_files_older_scans_all_without_false_positive", func(t *testing.T) {
		var statCount int
		futureBin := base.Add(time.Hour)
		file, mt := findNewestDeskSourceFileWithHook(repo, futureBin, func(string) {
			statCount++
		})
		if statCount != totalFiles {
			t.Fatalf("expected scan of all %d files when none newer, got %d", totalFiles, statCount)
		}
		if file != "web/src/App.tsx" || mt.After(futureBin) {
			t.Fatalf("unexpected newest=%q mt=%v for binMtime=%v", file, mt, futureBin)
		}
	})
}

func TestDetectBinaryFreshnessSingleflightCoalescesConcurrentCalls(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{}, 1)
	release := make(chan struct{})

	installFreshnessTestHooks(t, nil, 30*time.Second, func(ctx context.Context, repoPath, branch string, info BuildInfo) (bool, string) {
		if calls.Add(1) == 1 {
			entered <- struct{}{}
		}
		select {
		case <-release:
		case <-ctx.Done():
			return false, "cancelled"
		}
		return true, "coalesced-stale"
	})

	info := BuildInfo{Commit: "abcdef1", ExePath: "/tmp/vrn-desk-test-sf"}
	const workers = 16
	type result struct {
		stale  bool
		reason string
	}
	results := make([]result, workers)
	start := make(chan struct{})
	var ready sync.WaitGroup
	ready.Add(workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			ready.Done()
			<-start
			s, r := DetectBinaryFreshnessCached(t.Context(), "/tmp/repo-sf", "main", info)
			results[idx] = result{stale: s, reason: r}
		}(i)
	}
	ready.Wait()
	close(start)

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for singleflight leader to enter detector")
	}
	close(release)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("expected singleflight to coalesce %d concurrent calls into 1, got %d", workers, got)
	}
	for i, res := range results {
		if !res.stale || res.reason != "coalesced-stale" {
			t.Fatalf("worker %d got stale=%v reason=%q, want true/coalesced-stale", i, res.stale, res.reason)
		}
	}
}

func TestDetectBinaryFreshnessSingleflightSiblingCancelIsolation(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{}, 1)
	release := make(chan struct{})

	installFreshnessTestHooks(t, nil, 30*time.Second, func(ctx context.Context, repoPath, branch string, info BuildInfo) (bool, string) {
		if calls.Add(1) == 1 {
			entered <- struct{}{}
		}
		select {
		case <-release:
		case <-ctx.Done():
			return false, "cancelled"
		}
		return true, "survived-sibling-cancel"
	})

	info := BuildInfo{Commit: "abcdef2", ExePath: "/tmp/vrn-desk-test-cancel"}
	leaderDone := make(chan string, 1)
	go func() {
		stale, reason := DetectBinaryFreshnessCached(t.Context(), "/tmp/repo-cancel", "main", info)
		if !stale {
			leaderDone <- "not-stale"
			return
		}
		leaderDone <- reason
	}()

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("leader did not enter detector")
	}

	siblingCtx, cancelSibling := context.WithCancel(t.Context())
	siblingDone := make(chan struct{})
	go func() {
		defer close(siblingDone)
		_, _ = DetectBinaryFreshnessCached(siblingCtx, "/tmp/repo-cancel", "main", info)
	}()
	cancelSibling()

	select {
	case <-siblingDone:
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled sibling blocked on active singleflight")
	}

	close(release)
	select {
	case reason := <-leaderDone:
		if reason != "survived-sibling-cancel" {
			t.Fatalf("leader poisoned by sibling cancel: got %q", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("leader did not complete")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected 1 detector call, got %d", got)
	}
}

func TestDetectBinaryFreshnessStaleWhileRevalidate(t *testing.T) {
	if binaryFreshnessCacheTTL != 30*time.Second {
		t.Fatalf("expected binaryFreshnessCacheTTL=30s, got %v", binaryFreshnessCacheTTL)
	}

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	var calls atomic.Int32
	refreshEntered := make(chan struct{}, 1)
	refreshRelease := make(chan struct{})

	installFreshnessTestHooks(t, nowFn, binaryFreshnessCacheTTL, func(ctx context.Context, repoPath, branch string, info BuildInfo) (bool, string) {
		n := calls.Add(1)
		if n == 1 {
			return false, "initial-fresh"
		}
		if n == 2 {
			refreshEntered <- struct{}{}
			select {
			case <-refreshRelease:
			case <-ctx.Done():
				return false, "cancelled"
			}
			return true, "refreshed-stale"
		}
		return true, fmt.Sprintf("unexpected-call-%d", n)
	})

	info := BuildInfo{Commit: "abcdef3", ExePath: "/tmp/vrn-desk-test-swr"}

	// Cold miss populates cache.
	stale, reason := DetectBinaryFreshnessCached(t.Context(), "/tmp/repo-swr", "main", info)
	if stale || reason != "initial-fresh" || calls.Load() != 1 {
		t.Fatalf("cold miss got stale=%v reason=%q calls=%d", stale, reason, calls.Load())
	}

	// Within 30s TTL: cache hit, no refresh.
	advance(29 * time.Second)
	stale, reason = DetectBinaryFreshnessCached(t.Context(), "/tmp/repo-swr", "main", info)
	if stale || reason != "initial-fresh" || calls.Load() != 1 {
		t.Fatalf("within TTL got stale=%v reason=%q calls=%d", stale, reason, calls.Load())
	}

	// Past 30s TTL: concurrent callers return previous cached value immediately while one async refresh runs.
	advance(2 * time.Second)
	const swrCallers = 12
	var wg sync.WaitGroup
	wg.Add(swrCallers)
	errCh := make(chan error, swrCallers)
	for i := 0; i < swrCallers; i++ {
		go func() {
			defer wg.Done()
			s, r := DetectBinaryFreshnessCached(t.Context(), "/tmp/repo-swr", "main", info)
			if s || r != "initial-fresh" {
				errCh <- fmt.Errorf("expected immediate stale value (false, initial-fresh), got (%v, %q)", s, r)
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	select {
	case <-refreshEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("background SWR refresh did not start")
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("expected exactly 1 background refresh (total calls=2), got %d", got)
	}

	close(refreshRelease)
	waitBinaryFreshnessBackground()

	// Next call observes the refreshed value without running detector again.
	stale, reason = DetectBinaryFreshnessCached(t.Context(), "/tmp/repo-swr", "main", info)
	if !stale || reason != "refreshed-stale" || calls.Load() != 2 {
		t.Fatalf("after SWR got stale=%v reason=%q calls=%d", stale, reason, calls.Load())
	}
}

func TestSetBuildInfoInvalidatesCacheAndDiscardsStaleBackgroundRefresh(t *testing.T) {
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	var calls atomic.Int32
	bgEntered := make(chan struct{}, 1)
	bgCtxCancelled := make(chan struct{}, 1)

	installFreshnessTestHooks(t, nowFn, binaryFreshnessCacheTTL, func(ctx context.Context, repoPath, branch string, info BuildInfo) (bool, string) {
		switch calls.Add(1) {
		case 1:
			return false, "epoch-1-initial"
		case 2:
			bgEntered <- struct{}{}
			<-ctx.Done()
			bgCtxCancelled <- struct{}{}
			return true, "stale-from-previous-epoch"
		default:
			return false, "epoch-2-fresh"
		}
	})

	info := BuildInfo{Commit: "1111111", ExePath: "/tmp/vrn-desk-test-epoch"}
	stale, reason := DetectBinaryFreshnessCached(t.Context(), "/tmp/repo-epoch", "main", info)
	if stale || reason != "epoch-1-initial" {
		t.Fatalf("initial call got stale=%v reason=%q", stale, reason)
	}

	// Expire entry and kick off epoch-1 background refresh.
	advance(31 * time.Second)
	stale, reason = DetectBinaryFreshnessCached(t.Context(), "/tmp/repo-epoch", "main", info)
	if stale || reason != "epoch-1-initial" {
		t.Fatalf("SWR call got stale=%v reason=%q", stale, reason)
	}
	select {
	case <-bgEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("background refresh did not start")
	}

	// SetBuildInfo invalidates cache, bumps epoch, and cancels in-flight background refresh.
	SetBuildInfo(info)
	select {
	case <-bgCtxCancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("SetBuildInfo did not cancel in-flight background refresh")
	}
	waitBinaryFreshnessBackground()

	// Next call must not see discarded epoch-1 result; it must compute epoch-2 result.
	stale, reason = DetectBinaryFreshnessCached(t.Context(), "/tmp/repo-epoch", "main", info)
	if stale || reason != "epoch-2-fresh" {
		t.Fatalf("post-SetBuildInfo call got stale=%v reason=%q, want false/epoch-2-fresh", stale, reason)
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("expected 3 detector calls total, got %d", got)
	}
}
