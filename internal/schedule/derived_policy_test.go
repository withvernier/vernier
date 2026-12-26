package schedule

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func commitDerivedPolicyRepo(t *testing.T, root string, files map[string]string, message string) string {
	t.Helper()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	var paths []string
	for name, body := range files {
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, name)
	}
	slices.Sort(paths)
	run(append([]string{"add", "--"}, paths...)...)
	run("-c", "user.name=Tester", "-c", "user.email=test@example.com", "commit", "-m", message)
	return run("rev-parse", "HEAD")
}

func TestLoadDerivedRulesCacheHitAndDefensiveCopy(t *testing.T) {
	defaultDerivedRulesCache.clear()
	t.Cleanup(defaultDerivedRulesCache.clear)

	root := initTestRepo(t)
	head := commitDerivedPolicyRepo(t, root, map[string]string{
		derivedPolicyPath: "version: 1\nderived_paths:\n  - paths:\n      - gen/proto/\n    regen: buf generate\n",
	}, "add derived policy")

	var gitCalls atomic.Int32
	origGit := runDerivedGitFn
	runDerivedGitFn = func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		gitCalls.Add(1)
		return origGit(ctx, dir, args...)
	}
	t.Cleanup(func() { runDerivedGitFn = origGit })

	repo := Repo{Path: root, Branch: "main"}
	first, err := LoadDerivedRules(t.Context(), repo, head)
	if err != nil {
		t.Fatalf("first LoadDerivedRules: %v", err)
	}
	want := []DerivedRule{{Paths: []string{"gen/proto/"}, Regen: "buf generate"}}
	if !reflect.DeepEqual(first, want) {
		t.Fatalf("first = %+v, want %+v", first, want)
	}
	if gitCalls.Load() == 0 {
		t.Fatal("expected initial git calls on cache miss")
	}

	// Mutate the returned slice and nested Paths to verify cache isolation.
	first[0].Paths[0] = "corrupted/"
	first[0].Regen = "corrupted"
	_ = append(first, DerivedRule{Paths: []string{"extra/"}, Regen: "extra"})

	gitCalls.Store(0)
	second, err := LoadDerivedRules(t.Context(), repo, head)
	if err != nil {
		t.Fatalf("second LoadDerivedRules: %v", err)
	}
	if !reflect.DeepEqual(second, want) {
		t.Fatalf("second = %+v, want %+v (cache was corrupted)", second, want)
	}
	if got := gitCalls.Load(); got != 0 {
		t.Fatalf("expected 0 git calls on cache hit, got %d", got)
	}

	// Empty head resolves branch HEAD first and then hits the same cache entry.
	third, err := LoadDerivedRules(t.Context(), repo, "")
	if err != nil {
		t.Fatalf("third LoadDerivedRules: %v", err)
	}
	if !reflect.DeepEqual(third, want) {
		t.Fatalf("third = %+v, want %+v", third, want)
	}
	if got := gitCalls.Load(); got != 0 {
		t.Fatalf("expected 0 runDerivedGit calls when resolving cached branch HEAD, got %d", got)
	}
}

func TestLoadDerivedRulesCacheMissOnDifferentHeadSHA(t *testing.T) {
	defaultDerivedRulesCache.clear()
	t.Cleanup(defaultDerivedRulesCache.clear)

	root := initTestRepo(t)
	head1 := commitDerivedPolicyRepo(t, root, map[string]string{
		derivedPolicyPath: "version: 1\nderived_paths:\n  - paths:\n      - gen/v1/\n    regen: gen-v1\n",
	}, "v1 policy")
	head2 := commitDerivedPolicyRepo(t, root, map[string]string{
		derivedPolicyPath: "version: 1\nderived_paths:\n  - paths:\n      - gen/v2/\n    regen: gen-v2\n",
	}, "v2 policy")

	var gitCalls atomic.Int32
	origGit := runDerivedGitFn
	runDerivedGitFn = func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		gitCalls.Add(1)
		return origGit(ctx, dir, args...)
	}
	t.Cleanup(func() { runDerivedGitFn = origGit })

	repo := Repo{Path: root, Branch: "main"}
	r1, err := LoadDerivedRules(t.Context(), repo, head1)
	if err != nil {
		t.Fatalf("LoadDerivedRules(head1): %v", err)
	}
	want1 := []DerivedRule{{Paths: []string{"gen/v1/"}, Regen: "gen-v1"}}
	if !reflect.DeepEqual(r1, want1) {
		t.Fatalf("head1 rules = %+v, want %+v", r1, want1)
	}

	gitCalls.Store(0)
	r2, err := LoadDerivedRules(t.Context(), repo, head2)
	if err != nil {
		t.Fatalf("LoadDerivedRules(head2): %v", err)
	}
	want2 := []DerivedRule{{Paths: []string{"gen/v2/"}, Regen: "gen-v2"}}
	if !reflect.DeepEqual(r2, want2) {
		t.Fatalf("head2 rules = %+v, want %+v", r2, want2)
	}
	if gitCalls.Load() == 0 {
		t.Fatal("expected git calls on cache miss for new headSHA")
	}

	// Original headSHA remains cached without additional git calls.
	gitCalls.Store(0)
	r1Again, err := LoadDerivedRules(t.Context(), repo, head1)
	if err != nil {
		t.Fatalf("LoadDerivedRules(head1 again): %v", err)
	}
	if !reflect.DeepEqual(r1Again, want1) || gitCalls.Load() != 0 {
		t.Fatalf("head1 again = %+v calls=%d, want %+v calls=0", r1Again, gitCalls.Load(), want1)
	}
}

func TestLoadDerivedRulesNeverCachesTransientGitErrors(t *testing.T) {
	defaultDerivedRulesCache.clear()
	t.Cleanup(defaultDerivedRulesCache.clear)

	root := initTestRepo(t)
	head := commitDerivedPolicyRepo(t, root, map[string]string{
		derivedPolicyPath: "version: 1\nderived_paths:\n  - paths:\n      - gen/out/\n    regen: gen-out\n",
	}, "add policy")

	transientErr := errors.New("transient git failure")
	var failNext atomic.Bool
	failNext.Store(true)
	origGit := runDerivedGitFn
	runDerivedGitFn = func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if failNext.Load() {
			return nil, transientErr
		}
		return origGit(ctx, dir, args...)
	}
	t.Cleanup(func() { runDerivedGitFn = origGit })

	repo := Repo{Path: root, Branch: "main"}
	if rules, err := LoadDerivedRules(t.Context(), repo, head); !errors.Is(err, transientErr) || rules != nil {
		t.Fatalf("expected transient error, got rules=%+v err=%v", rules, err)
	}

	failNext.Store(false)
	rules, err := LoadDerivedRules(t.Context(), repo, head)
	if err != nil {
		t.Fatalf("retry LoadDerivedRules: %v", err)
	}
	want := []DerivedRule{{Paths: []string{"gen/out/"}, Regen: "gen-out"}}
	if !reflect.DeepEqual(rules, want) {
		t.Fatalf("retry rules = %+v, want %+v", rules, want)
	}
}

func TestLoadDerivedRulesCachesEmptyPolicyAndRespectsBoundAndConcurrency(t *testing.T) {
	defaultDerivedRulesCache.clear()
	t.Cleanup(defaultDerivedRulesCache.clear)

	// Verify bounded eviction in derivedRulesCache.
	small := &derivedRulesCache{max: 2}
	k1 := derivedRulesCacheKey{repoPath: "/r", headSHA: "sha1"}
	k2 := derivedRulesCacheKey{repoPath: "/r", headSHA: "sha2"}
	k3 := derivedRulesCacheKey{repoPath: "/r", headSHA: "sha3"}
	small.set(k1, []DerivedRule{{Paths: []string{"a/"}, Regen: "r1"}})
	small.set(k2, []DerivedRule{{Paths: []string{"b/"}, Regen: "r2"}})
	small.set(k3, []DerivedRule{{Paths: []string{"c/"}, Regen: "r3"}})
	if _, ok := small.get(k1); ok {
		t.Fatal("expected oldest key to be evicted when cache exceeds max")
	}
	if _, ok := small.get(k2); !ok {
		t.Fatal("expected k2 to remain cached")
	}
	if _, ok := small.get(k3); !ok {
		t.Fatal("expected k3 to remain cached")
	}

	// Verify empty policy commit is cached and concurrent callers cannot race or corrupt cache.
	emptyRepoRoot := initTestRepo(t)
	emptyHead := commitDerivedPolicyRepo(t, emptyRepoRoot, map[string]string{
		"README.md": "no derived policy\n",
	}, "no policy")
	var gitCalls atomic.Int32
	origGit := runDerivedGitFn
	runDerivedGitFn = func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		gitCalls.Add(1)
		return origGit(ctx, dir, args...)
	}
	t.Cleanup(func() { runDerivedGitFn = origGit })

	emptyRepo := Repo{Path: emptyRepoRoot, Branch: "main"}
	if rules, err := LoadDerivedRules(t.Context(), emptyRepo, emptyHead); err != nil || len(rules) != 0 {
		t.Fatalf("empty policy first call: rules=%+v err=%v", rules, err)
	}
	gitCalls.Store(0)
	if rules, err := LoadDerivedRules(t.Context(), emptyRepo, emptyHead); err != nil || len(rules) != 0 || gitCalls.Load() != 0 {
		t.Fatalf("empty policy cached call: rules=%+v err=%v calls=%d", rules, err, gitCalls.Load())
	}

	root := initTestRepo(t)
	head := commitDerivedPolicyRepo(t, root, map[string]string{
		derivedPolicyPath: "version: 1\nderived_paths:\n  - paths:\n      - gen/concurrent/\n    regen: gen-concurrent\n",
	}, "concurrent policy")
	repo := Repo{Path: root, Branch: "main"}
	want := []DerivedRule{{Paths: []string{"gen/concurrent/"}, Regen: "gen-concurrent"}}

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := LoadDerivedRules(t.Context(), repo, head)
			if err != nil {
				errs <- err
				return
			}
			if !reflect.DeepEqual(got, want) {
				errs <- errors.New("unexpected cached rules under concurrency")
				return
			}
			got[0].Paths[0] = "mutated-by-goroutine/"
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	got, err := LoadDerivedRules(t.Context(), repo, head)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("post-concurrency rules = %+v err=%v, want %+v", got, err, want)
	}
}
