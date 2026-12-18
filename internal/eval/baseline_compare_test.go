package eval

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func initCompareBaseTestRepo(t *testing.T, baseFiles, headFiles map[string]string, onBranch bool) (repoDir, baseSHA, headSHA string) {
	t.Helper()
	repoDir = t.TempDir()
	if resolved, err := filepath.EvalSymlinks(repoDir); err == nil {
		repoDir = resolved
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", repoDir,
			"-c", "user.name=Eval Tester",
			"-c", "user.email=eval@example.invalid",
			"-c", "core.hooksPath=/dev/null",
			"-c", "commit.gpgSign=false",
		}, args...)...)
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + os.Getenv("HOME"),
			"LC_ALL=C",
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_NOSYSTEM=1",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	writeFiles := func(files map[string]string) {
		for rel, body := range files {
			full := filepath.Join(repoDir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}

	git("init", "-b", "main", "--template=")
	writeFiles(baseFiles)
	git("add", "-A")
	git("commit", "-m", "base commit")
	baseSHA = git("rev-parse", "--verify", "HEAD^{commit}")

	if onBranch {
		git("checkout", "-b", "feature/check")
	}
	writeFiles(headFiles)
	git("add", "-A")
	git("commit", "-m", "head commit")
	headSHA = git("rev-parse", "--verify", "HEAD^{commit}")

	t.Cleanup(func() {
		if commonDir, err := resolveRepoCommonGitDir(context.Background(), repoDir); err == nil {
			if slotsRoot, err := defaultEvalPool.resolveEvalSlotsRoot(); err == nil {
				_ = os.RemoveAll(filepath.Join(slotsRoot, repoSlotHash(commonDir)))
			}
		}
	})
	return repoDir, baseSHA, headSHA
}

func TestEvaluateCompareBasePreexistingFailure(t *testing.T) {
	repoDir, baseSHA, headSHA := initCompareBaseTestRepo(
		t,
		map[string]string{"lint.txt": "bad\n"},
		map[string]string{"other.txt": "touch\n"},
		true,
	)
	cache := newBaselineCache(t.TempDir(), time.Hour, 16)
	cmd := "grep -q '^ok$' lint.txt || exit 2"

	report, err := evaluateWithOptions(t.Context(), Request{
		RepoDir:     repoDir,
		Ref:         headSHA,
		BaseRef:     baseSHA,
		CompareBase: true,
		Commands:    []string{cmd},
		Timeout:     30 * time.Second,
	}, defaultEvalPool, cache)
	if err != nil {
		t.Fatalf("evaluateWithOptions failed: %v", err)
	}
	if err := ValidateReportEvidence(report); err != nil {
		t.Fatalf("ValidateReportEvidence failed: %v", err)
	}
	if report.Passed {
		t.Fatalf("red HEAD must never be weakened to passed=true: %+v", report)
	}
	if report.DirtyAfterEval {
		t.Fatalf("expected clean read-only eval, got dirty_files=%v", report.DirtyFiles)
	}
	if report.BaselineCompare == nil || report.Checks[0].BaselineCompare == nil {
		t.Fatalf("expected baseline_compare populated on report and check: %+v", report)
	}
	got := report.BaselineCompare
	if got.BaseSHA != baseSHA || got.BaseExitCode != 2 || got.HeadExitCode != 2 || !got.PreexistingBaseFailure || got.Cached {
		t.Fatalf("unexpected baseline_compare: %+v", got)
	}
	if report.BaseExitCode == nil || *report.BaseExitCode != 2 ||
		report.HeadExitCode == nil || *report.HeadExitCode != 2 ||
		report.PreexistingBaseFailure == nil || !*report.PreexistingBaseFailure {
		t.Fatalf("unexpected top-level baseline fields: base=%v head=%v preexisting=%v",
			report.BaseExitCode, report.HeadExitCode, report.PreexistingBaseFailure)
	}
	assertNoLingeringWorktrees(t, repoDir)
}

func TestEvaluateCompareBaseNewRegressionAndInferredBase(t *testing.T) {
	repoDir, baseSHA, headSHA := initCompareBaseTestRepo(
		t,
		map[string]string{"lint.txt": "ok\n"},
		map[string]string{"lint.txt": "broken\n"},
		true,
	)
	cache := newBaselineCache(t.TempDir(), time.Hour, 16)
	cmd := "grep -q '^ok$' lint.txt || exit 3"

	// Omit BaseRef to verify merge-base with main is resolved automatically.
	report, err := evaluateWithOptions(t.Context(), Request{
		RepoDir:     repoDir,
		Ref:         headSHA,
		CompareBase: true,
		Commands:    []string{cmd},
		Timeout:     30 * time.Second,
	}, defaultEvalPool, cache)
	if err != nil {
		t.Fatalf("evaluateWithOptions failed: %v", err)
	}
	if report.Passed {
		t.Fatalf("expected passed=false on new regression: %+v", report)
	}
	if report.BaselineCompare == nil {
		t.Fatalf("expected baseline_compare populated: %+v", report)
	}
	got := report.BaselineCompare
	if got.BaseSHA != baseSHA || got.BaseExitCode != 0 || got.HeadExitCode != 3 || got.PreexistingBaseFailure || got.Cached {
		t.Fatalf("unexpected new regression baseline_compare: %+v", got)
	}
	if report.PreexistingBaseFailure == nil || *report.PreexistingBaseFailure {
		t.Fatalf("expected top-level preexisting_base_failure=false, got %v", report.PreexistingBaseFailure)
	}
	assertNoLingeringWorktrees(t, repoDir)
}

func TestEvaluateCompareBaseCacheHitSkipsBaseExecution(t *testing.T) {
	repoDir, baseSHA, headSHA := initCompareBaseTestRepo(
		t,
		map[string]string{"lint.txt": "bad\n"},
		map[string]string{"other.txt": "touch\n"},
		true,
	)
	cacheDir := t.TempDir()
	counterFile := filepath.Join(t.TempDir(), "runs.log")
	cmd := fmt.Sprintf("echo run >> %q; grep -q '^ok$' lint.txt || exit 4", counterFile)

	countRuns := func() int {
		t.Helper()
		raw, err := os.ReadFile(counterFile)
		if err != nil {
			t.Fatalf("read counter file: %v", err)
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" {
			return 0
		}
		return len(strings.Split(trimmed, "\n"))
	}

	cache1 := newBaselineCache(cacheDir, time.Hour, 16)
	rep1, err := evaluateWithOptions(t.Context(), Request{
		RepoDir:     repoDir,
		Ref:         headSHA,
		BaseRef:     baseSHA,
		CompareBase: true,
		Commands:    []string{cmd},
		Timeout:     30 * time.Second,
	}, defaultEvalPool, cache1)
	if err != nil {
		t.Fatalf("first eval failed: %v", err)
	}
	if rep1.BaselineCompare == nil || rep1.BaselineCompare.Cached || !rep1.BaselineCompare.PreexistingBaseFailure || rep1.BaselineCompare.BaseExitCode != 4 {
		t.Fatalf("unexpected first baseline_compare: %+v", rep1.BaselineCompare)
	}
	if got := countRuns(); got != 2 {
		t.Fatalf("expected 2 executions on cache miss (HEAD + base), got %d", got)
	}

	// Second call with the same cache hits in-memory without re-running on base.
	rep2, err := evaluateWithOptions(t.Context(), Request{
		RepoDir:     repoDir,
		Ref:         headSHA,
		BaseRef:     baseSHA,
		CompareBase: true,
		Commands:    []string{cmd},
		Timeout:     30 * time.Second,
	}, defaultEvalPool, cache1)
	if err != nil {
		t.Fatalf("second eval failed: %v", err)
	}
	if rep2.BaselineCompare == nil || !rep2.BaselineCompare.Cached || !rep2.BaselineCompare.PreexistingBaseFailure || rep2.BaselineCompare.BaseExitCode != 4 {
		t.Fatalf("expected in-memory cache hit, got %+v", rep2.BaselineCompare)
	}
	if got := countRuns(); got != 3 {
		t.Fatalf("expected 3 total executions after in-memory cache hit (HEAD only), got %d", got)
	}

	// Third call with a fresh cache instance sharing cacheDir hits on-disk cache.
	cache2 := newBaselineCache(cacheDir, time.Hour, 16)
	rep3, err := evaluateWithOptions(t.Context(), Request{
		RepoDir:     repoDir,
		Ref:         headSHA,
		BaseRef:     baseSHA,
		CompareBase: true,
		Commands:    []string{cmd},
		Timeout:     30 * time.Second,
	}, defaultEvalPool, cache2)
	if err != nil {
		t.Fatalf("third eval failed: %v", err)
	}
	if rep3.BaselineCompare == nil || !rep3.BaselineCompare.Cached || rep3.BaselineCompare.BaseExitCode != 4 {
		t.Fatalf("expected disk cache hit across instances, got %+v", rep3.BaselineCompare)
	}
	if got := countRuns(); got != 4 {
		t.Fatalf("expected 4 total executions after disk cache hit (HEAD only), got %d", got)
	}
	assertNoLingeringWorktrees(t, repoDir)
}

func TestEvaluateCompareBaseFixedOnHeadAndMultiCommand(t *testing.T) {
	repoDir, baseSHA, headSHA := initCompareBaseTestRepo(
		t,
		map[string]string{"a.txt": "bad\n", "b.txt": "ok\n"},
		map[string]string{"a.txt": "bad\n", "b.txt": "bad\n"},
		true,
	)
	cache := newBaselineCache("", time.Hour, 16)
	cmdPreexisting := "grep -q '^ok$' a.txt || exit 2"
	cmdNewFail := "grep -q '^ok$' b.txt || exit 5"

	rep, err := evaluateWithOptions(t.Context(), Request{
		RepoDir:     repoDir,
		Ref:         headSHA,
		BaseRef:     baseSHA,
		CompareBase: true,
		Commands:    []string{cmdPreexisting, cmdNewFail},
		Timeout:     30 * time.Second,
	}, defaultEvalPool, cache)
	if err != nil {
		t.Fatalf("multi-cmd eval failed: %v", err)
	}
	if rep.Passed || rep.BaselineCompare == nil {
		t.Fatalf("expected failing multi-cmd report with baseline_compare: %+v", rep)
	}
	if !rep.Checks[0].BaselineCompare.PreexistingBaseFailure || rep.Checks[1].BaselineCompare.PreexistingBaseFailure {
		t.Fatalf("unexpected per-check preexisting flags: c0=%+v c1=%+v", rep.Checks[0].BaselineCompare, rep.Checks[1].BaselineCompare)
	}
	if rep.BaselineCompare.PreexistingBaseFailure || rep.BaselineCompare.HeadExitCode != 5 || rep.BaselineCompare.BaseExitCode != 0 {
		t.Fatalf("summary must flag new regression when any check regressed: %+v", rep.BaselineCompare)
	}

	// Also verify green HEAD over red base yields passed=true and preexisting_base_failure=false.
	repoDir2, baseSHA2, headSHA2 := initCompareBaseTestRepo(
		t,
		map[string]string{"lint.txt": "bad\n"},
		map[string]string{"lint.txt": "ok\n"},
		true,
	)
	repFixed, err := evaluateWithOptions(t.Context(), Request{
		RepoDir:     repoDir2,
		Ref:         headSHA2,
		BaseRef:     baseSHA2,
		CompareBase: true,
		Commands:    []string{"grep -q '^ok$' lint.txt || exit 2"},
		Timeout:     30 * time.Second,
	}, defaultEvalPool, cache)
	if err != nil {
		t.Fatalf("fixed eval failed: %v", err)
	}
	if !repFixed.Passed || repFixed.BaselineCompare == nil || repFixed.BaselineCompare.BaseExitCode != 2 || repFixed.BaselineCompare.HeadExitCode != 0 || repFixed.BaselineCompare.PreexistingBaseFailure {
		t.Fatalf("unexpected fixed-on-head report: %+v", repFixed)
	}
}

func TestBaselineCacheTTLEvictionAndConcurrency(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	cache := newBaselineCache("", 10*time.Minute, 2)
	cache.now = func() time.Time { return now }

	cache.Set("repo-a", "sha-1", "lint", 1)
	if code, ok := cache.Get("repo-a", "sha-1", "lint"); !ok || code != 1 {
		t.Fatalf("expected hit=1, got (%d, %v)", code, ok)
	}
	// Key isolation across repo, base_sha, cmd.
	if _, ok := cache.Get("repo-b", "sha-1", "lint"); ok {
		t.Fatal("different repo must miss cache")
	}
	if _, ok := cache.Get("repo-a", "sha-2", "lint"); ok {
		t.Fatal("different base_sha must miss cache")
	}
	if _, ok := cache.Get("repo-a", "sha-1", "typecheck"); ok {
		t.Fatal("different cmd must miss cache")
	}

	// Eviction of oldest entry when maxEntries=2 is exceeded.
	now = now.Add(time.Minute)
	cache.Set("repo-a", "sha-2", "lint", 2)
	now = now.Add(time.Minute)
	cache.Set("repo-a", "sha-3", "lint", 3)
	if _, ok := cache.Get("repo-a", "sha-1", "lint"); ok {
		t.Fatal("expected oldest key sha-1 to be evicted")
	}
	if code, ok := cache.Get("repo-a", "sha-3", "lint"); !ok || code != 3 {
		t.Fatalf("expected sha-3 hit=3, got (%d, %v)", code, ok)
	}

	// TTL expiration.
	now = now.Add(15 * time.Minute)
	if _, ok := cache.Get("repo-a", "sha-3", "lint"); ok {
		t.Fatal("expected expired entry to miss cache")
	}

	// Concurrency safety check (8*20 = 160 unique keys fits within maxEntries=256).
	concCache := newBaselineCache("", time.Hour, 256)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 20 {
				sha := fmt.Sprintf("sha-%d-%d", id, i)
				concCache.Set("repo-c", sha, "lint", i%5)
				if code, ok := concCache.Get("repo-c", sha, "lint"); !ok || code != i%5 {
					t.Errorf("concurrent Get(%s) = (%d, %v), want (%d, true)", sha, code, ok, i%5)
				}
			}
		}(g)
	}
	wg.Wait()
}
