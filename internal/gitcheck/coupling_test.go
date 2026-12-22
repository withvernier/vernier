package gitcheck

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAnalyzeCommitCouplingThresholds(t *testing.T) {
	commits := [][]string{
		{"a.go", "b.go", "c.go"},
		{"a.go", "b.go"},
		{"a.go", "b.go"},
		{"a.go", "d.go"}, // b.go is 3/4 = 75% (>= 70%), c.go and d.go are 1/4 = 25%
		{"x.go", "y.go"},
		{"x.go", "y.go"}, // only 2 commits (< MinSupport=3)
	}

	got := AnalyzeCommitCoupling(commits, []string{"a.go", "x.go"}, CouplingOptions{})
	if len(got) != 1 {
		t.Fatalf("expected 1 coupled path, got %+v", got)
	}
	if got[0].Source != "a.go" || got[0].Target != "b.go" || got[0].CoCommits != 3 || got[0].SourceCommits != 4 {
		t.Fatalf("unexpected coupled path: %+v", got[0])
	}

	// Already covered by planned file or directory -> no warning
	gotCovered := AnalyzeCommitCoupling(commits, []string{"a.go", "b.go"}, CouplingOptions{})
	if len(gotCovered) != 0 {
		t.Fatalf("expected 0 coupled paths when b.go is already planned, got %+v", gotCovered)
	}
}

func setupCouplingTestRepo(tb testing.TB) (string, func(args ...string), func(rel, content string)) {
	tb.Helper()
	dir := tb.TempDir()
	runGit := func(args ...string) {
		tb.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			tb.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	write := func(rel, content string) {
		tb.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			tb.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			tb.Fatal(err)
		}
	}

	runGit("init", "-b", "main")
	for i := 1; i <= 4; i++ {
		write("pkg/api.go", "package pkg // v"+string(rune('0'+i))+"\n")
		write("pkg/router.go", "package pkg // v"+string(rune('0'+i))+"\n")
		if i == 1 {
			write("pkg/deleted.go", "package pkg\n")
		}
		runGit("add", ".")
		runGit("commit", "-m", "co-change commit")
	}
	return dir, runGit, write
}

func clearCouplingCacheForRepo(repoPath string) {
	prefix := repoPath + "\x00"
	couplingCacheMu.Lock()
	for k := range couplingCache {
		if strings.HasPrefix(k, prefix) {
			delete(couplingCache, k)
		}
	}
	couplingCacheMu.Unlock()
}

func TestDetectGitCouplingRealRepoAndCacheSpeed(t *testing.T) {
	dir, runGit, write := setupCouplingTestRepo(t)
	clearCouplingCacheForRepo(dir)
	t.Cleanup(func() {
		clearCouplingCacheForRepo(dir)
	})

	var loads atomic.Int64
	couplingCacheMu.Lock()
	prevLog := runCouplingGitLog
	runCouplingGitLog = func(ctx context.Context, repoPath, headSHA string, maxCommits int) (string, error) {
		if repoPath == dir {
			loads.Add(1)
		}
		return prevLog(ctx, repoPath, headSHA, maxCommits)
	}
	couplingCacheMu.Unlock()
	t.Cleanup(func() {
		couplingCacheMu.Lock()
		runCouplingGitLog = prevLog
		couplingCacheMu.Unlock()
	})

	coupled, err := DetectGitCoupling(t.Context(), dir, []string{"pkg/api.go"}, CouplingOptions{})
	if err != nil {
		t.Fatalf("DetectGitCoupling failed: %v", err)
	}
	if len(coupled) != 1 || coupled[0].Target != "pkg/router.go" || coupled[0].Confidence < 0.99 || coupled[0].CoCommits != 4 || coupled[0].SourceCommits != 4 {
		t.Fatalf("expected pkg/router.go coupled at 100%% (4/4), got %+v", coupled)
	}
	if got := loads.Load(); got != 1 {
		t.Fatalf("expected 1 git log load on cold cache, got %d", got)
	}

	// Warm call with identical HEAD and options must hit the cache without re-running git log.
	coupled2, err := DetectGitCoupling(t.Context(), dir, []string{"pkg/api.go"}, CouplingOptions{})
	if err != nil {
		t.Fatalf("warm DetectGitCoupling failed: %v", err)
	}
	if got := loads.Load(); got != 1 {
		t.Fatalf("expected cache hit with 1 total git log load, got %d", got)
	}
	if !slices.Equal(coupled, coupled2) {
		t.Fatalf("cached result mismatch: got %+v, want %+v", coupled2, coupled)
	}

	// Advancing HEAD must invalidate the cache key and reload history.
	write("pkg/api.go", "package pkg // v5\n")
	write("pkg/router.go", "package pkg // v5\n")
	runGit("add", ".")
	runGit("commit", "-m", "co-change commit 5")

	coupled3, err := DetectGitCoupling(t.Context(), dir, []string{"pkg/api.go"}, CouplingOptions{})
	if err != nil {
		t.Fatalf("DetectGitCoupling after HEAD update failed: %v", err)
	}
	if got := loads.Load(); got != 2 {
		t.Fatalf("expected 2 git log loads after HEAD change, got %d", got)
	}
	if len(coupled3) != 1 || coupled3[0].Target != "pkg/router.go" || coupled3[0].CoCommits != 5 || coupled3[0].SourceCommits != 5 || coupled3[0].Confidence < 0.99 {
		t.Fatalf("expected updated pkg/router.go coupling (5/5) after HEAD change, got %+v", coupled3)
	}
}

func TestDetectGitCouplingPinnedToHeadSHA(t *testing.T) {
	dir, runGit, write := setupCouplingTestRepo(t)
	clearCouplingCacheForRepo(dir)
	t.Cleanup(func() {
		clearCouplingCacheForRepo(dir)
	})

	runGit("checkout", "-b", "other")
	for i := 1; i <= 4; i++ {
		write("pkg/api.go", fmt.Sprintf("package pkg // other v%d\n", i))
		write("pkg/another.go", fmt.Sprintf("package pkg // other v%d\n", i))
		runGit("add", "pkg/api.go", "pkg/another.go")
		runGit("commit", "-m", fmt.Sprintf("other co-change %d", i))
	}
	runGit("checkout", "main")

	mainHead := fastReadGitHeadSHA(t.Context(), dir)
	if mainHead == "" {
		t.Fatal("expected non-empty main HEAD SHA")
	}

	var loads atomic.Int64
	var switched atomic.Bool
	couplingCacheMu.Lock()
	prevLog := runCouplingGitLog
	runCouplingGitLog = func(ctx context.Context, repoPath, headSHA string, maxCommits int) (string, error) {
		if repoPath != dir {
			return prevLog(ctx, repoPath, headSHA, maxCommits)
		}
		loads.Add(1)
		if headSHA != mainHead {
			return "", fmt.Errorf("expected pinned headSHA %q, got %q", mainHead, headSHA)
		}
		if switched.CompareAndSwap(false, true) {
			// Simulate concurrent branch switch between reading HEAD and running git log.
			runGit("checkout", "other")
			defer runGit("checkout", "main")
		}
		return prevLog(ctx, repoPath, headSHA, maxCommits)
	}
	couplingCacheMu.Unlock()
	t.Cleanup(func() {
		couplingCacheMu.Lock()
		runCouplingGitLog = prevLog
		couplingCacheMu.Unlock()
	})

	coupledDuring, err := DetectGitCoupling(t.Context(), dir, []string{"pkg/api.go"}, CouplingOptions{})
	if err != nil {
		t.Fatalf("DetectGitCoupling during branch switch failed: %v", err)
	}
	if len(coupledDuring) != 1 || coupledDuring[0].Target != "pkg/router.go" || coupledDuring[0].CoCommits != 4 || coupledDuring[0].SourceCommits != 4 {
		t.Fatalf("expected pkg/router.go (4/4) from pinned main HEAD, got %+v", coupledDuring)
	}

	// Second call on main must reuse the cached main history rather than poisoned other-branch history.
	coupledCached, err := DetectGitCoupling(t.Context(), dir, []string{"pkg/api.go"}, CouplingOptions{})
	if err != nil {
		t.Fatalf("cached DetectGitCoupling failed: %v", err)
	}
	if got := loads.Load(); got != 1 {
		t.Fatalf("expected cache hit with 1 git log load, got %d", got)
	}
	if len(coupledCached) != 1 || coupledCached[0].Target != "pkg/router.go" || coupledCached[0].CoCommits != 4 || coupledCached[0].SourceCommits != 4 {
		t.Fatalf("cached result for main must keep pkg/router.go (4/4), got %+v", coupledCached)
	}

	clearCouplingCacheForRepo(dir)
	coupledFresh, err := DetectGitCoupling(t.Context(), dir, []string{"pkg/api.go"}, CouplingOptions{})
	if err != nil {
		t.Fatalf("fresh DetectGitCoupling failed: %v", err)
	}
	if !slices.Equal(coupledCached, coupledFresh) {
		t.Fatalf("cached main result %+v disagrees with fresh main result %+v", coupledCached, coupledFresh)
	}
}

func BenchmarkDetectGitCouplingCached(b *testing.B) {
	dir, _, _ := setupCouplingTestRepo(b)
	clearCouplingCacheForRepo(dir)
	b.Cleanup(func() {
		clearCouplingCacheForRepo(dir)
	})

	coupled, err := DetectGitCoupling(b.Context(), dir, []string{"pkg/api.go"}, CouplingOptions{})
	if err != nil {
		b.Fatalf("warm-up DetectGitCoupling failed: %v", err)
	}
	if len(coupled) != 1 {
		b.Fatalf("expected 1 coupled path on warm-up, got %+v", coupled)
	}

	for b.Loop() {
		got, err := DetectGitCoupling(b.Context(), dir, []string{"pkg/api.go"}, CouplingOptions{})
		if err != nil {
			b.Fatalf("cached DetectGitCoupling failed: %v", err)
		}
		if len(got) != 1 {
			b.Fatalf("expected 1 coupled path, got %+v", got)
		}
	}
}
