package gitcheck

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func divergedFixture(t *testing.T) (Repository, Integration, string, string, func(...string) string) {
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
	writeFile := func(name, content string) {
		t.Helper()
		full := filepath.Join(r.Path, name)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	git("init", "--template=", "-b", "main")
	writeFile("base.txt", "base\n")
	git("add", "base.txt")
	git("commit", "-m", "base")

	git("switch", "-c", "feat/threeway")
	writeFile("feat1.txt", "feat-1\n")
	git("add", "feat1.txt")
	git("commit", "-m", "feat 1")
	c1 := git("rev-parse", "HEAD")

	writeFile("feat2.txt", "feat-2\n")
	git("add", "feat2.txt")
	git("commit", "-m", "feat 2")
	c2 := git("rev-parse", "HEAD")

	// Move main ahead on an unrelated file, then leave checkout on feat/threeway.
	git("switch", "main")
	writeFile("main.txt", "main-change\n")
	git("add", "main.txt")
	git("commit", "-m", "main ahead")
	git("switch", "feat/threeway")

	plans := r.Integrations(ctx, map[string]*Candidate{
		c1: {Tasks: []string{"VRN-1"}},
		c2: {Branches: []string{"feat/threeway"}, Tasks: []string{"VRN-2"}},
	}, nil)
	if len(plans) != 1 || plans[0].MergeMode != MergeModeThreeWay || len(plans[0].Warnings) != 0 {
		t.Fatalf("expected clean three_way plan, got %+v", plans)
	}
	return r, plans[0], c1, c2, git
}

func TestIntegrateThreeWayPreservesCheckoutAndL0Proof(t *testing.T) {
	t.Parallel()
	r, plan, c1, c2, git := divergedFixture(t)
	ctx := t.Context()

	// Dirty staged + unstaged + untracked changes in current checkout must stay untouched.
	localFile := filepath.Join(r.Path, "dirty.txt")
	if err := os.WriteFile(localFile, []byte("staged"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "dirty.txt")
	if err := os.WriteFile(localFile, []byte("unstaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.Path, "untracked.txt"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := r.Integrate(ctx, plan); err != nil {
		t.Fatalf("Integrate three-way failed: %v", err)
	}

	newMain := git("rev-parse", "main")
	if newMain == plan.TargetHead || newMain == plan.SHA {
		t.Fatalf("expected new merge commit on main, got %s", newMain)
	}

	// Verify exact two parents: first is old targetHead, second is source SHA.
	parentsLine := git("rev-list", "--parents", "-n", "1", newMain)
	fields := strings.Fields(parentsLine)
	if !slices.Equal(fields, []string{newMain, plan.TargetHead, plan.SHA}) {
		t.Fatalf("unexpected merge commit parents: %v", fields)
	}

	// Verify clean merge commit subject without assistant/tool prefixes.
	mergeSubject := git("show", "-s", "--format=%s", newMain)
	if mergeSubject != "merge feat/threeway into main" || strings.Contains(mergeSubject, "CTX:") {
		t.Fatalf("unexpected merge commit subject: %q", mergeSubject)
	}

	// Verify tree contains files from both branches and NOT dirty checkout files.
	treeFiles := strings.Fields(git("ls-tree", "-r", "--name-only", newMain))
	slices.Sort(treeFiles)
	if !slices.Equal(treeFiles, []string{"base.txt", "feat1.txt", "feat2.txt", "main.txt"}) {
		t.Fatalf("unexpected merged tree files: %v", treeFiles)
	}

	// Verify L0 ancestry proof for every accepted commit in the chain.
	for _, sha := range []string{c1, c2} {
		head, err := r.Verify(ctx, sha)
		if err != nil || head != newMain {
			t.Fatalf("L0 Verify(%s) failed: head=%s err=%v", sha, head, err)
		}
	}

	// Verify checkout and index were untouched.
	if git("branch", "--show-current") != "feat/threeway" || git("rev-parse", "HEAD") != c2 {
		t.Fatal("working checkout HEAD or branch changed")
	}
	if data, err := os.ReadFile(localFile); err != nil || string(data) != "unstaged" || git("show", ":dirty.txt") != "staged" {
		t.Fatal("dirty checkout or index was modified by contactless 3-way merge")
	}

	// Replaying the same plan must fail.
	if err := r.Integrate(ctx, plan); err == nil {
		t.Fatal("expected replayed Integrate to fail")
	}
}

func TestMergeThreeWayRejectsConflictsAndOccupiedTarget(t *testing.T) {
	t.Parallel()
	r, plan, _, _, git := divergedFixture(t)
	ctx := t.Context()

	// Occupied target branch must be rejected.
	git("switch", "main")
	if err := r.Integrate(ctx, plan); err == nil || git("rev-parse", "main") != plan.TargetHead {
		t.Fatal("accepted 3-way merge while target branch checked out")
	}
	git("switch", "feat/threeway")

	// Conflicting branch rejected fail-closed even if plan warnings/conflicts are forged empty.
	git("switch", "-c", "feat/conflict", "main~1")
	if err := os.WriteFile(filepath.Join(r.Path, "main.txt"), []byte("conflict-from-feat\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "main.txt")
	git("commit", "-m", "conflict commit")
	conflictSHA := git("rev-parse", "HEAD")

	forged := Integration{
		Repo:       r.Key,
		Target:     "main",
		TargetHead: plan.TargetHead,
		SHA:        conflictSHA,
		Source:     "feat/conflict",
		Commits:    []string{conflictSHA},
		MergeMode:  MergeModeThreeWay,
	}
	if err := r.MergeThreeWay(ctx, forged); err == nil || git("rev-parse", "main") != plan.TargetHead {
		t.Fatal("forged conflicting 3-way merge should fail closed without moving main")
	}
}

func TestMergeThreeWayDisablesExecutableMergeDriver(t *testing.T) {
	t.Parallel()
	r, plan, _, _, git := divergedFixture(t)
	ctx := t.Context()

	marker := filepath.Join(t.TempDir(), "driver-ran")
	git("config", "merge.evil.driver", "touch "+marker)
	if err := os.WriteFile(filepath.Join(r.Path, ".gitattributes"), []byte("* merge=evil\n"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := r.MergeThreeWay(ctx, plan); err != nil {
		t.Fatalf("MergeThreeWay failed: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("executable merge driver was invoked during contactless 3-way merge")
	}
}

func TestMergeThreeWayRejectsUnrelatedHistories(t *testing.T) {
	t.Parallel()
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
	git("commit", "--allow-empty", "-m", "main root")
	mainHead := git("rev-parse", "HEAD")

	git("checkout", "--orphan", "orphan")
	git("commit", "--allow-empty", "-m", "orphan root")
	orphanHead := git("rev-parse", "HEAD")

	plans := r.Integrations(ctx, map[string]*Candidate{
		orphanHead: {Branches: []string{"orphan"}, Tasks: []string{"VRN-99"}},
	}, nil)
	if len(plans) != 1 || plans[0].MergeMode != "" || len(plans[0].Warnings) == 0 {
		t.Fatalf("expected fail-closed warning for unrelated histories, got %+v", plans)
	}

	forged := Integration{
		Repo:       r.Key,
		Target:     "main",
		TargetHead: mainHead,
		SHA:        orphanHead,
		Source:     "orphan",
		Commits:    []string{orphanHead},
		MergeMode:  MergeModeThreeWay,
	}
	if err := r.MergeThreeWay(ctx, forged); err == nil || git("rev-parse", "main") != mainHead {
		t.Fatal("expected unrelated history merge to fail closed")
	}
}

func TestIntegrateConcurrentThreeWaySerialization(t *testing.T) {
	t.Parallel()
	r, p1, _, _, git := divergedFixture(t)
	ctx := t.Context()

	// Create a second clean diverged branch in a linked worktree based on main~1.
	wtPath := filepath.Join(t.TempDir(), "wt-second")
	git("worktree", "add", "-b", "feat/second", wtPath, "main~1")
	if err := os.WriteFile(filepath.Join(wtPath, "second.txt"), []byte("second\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := gitDirRaw(ctx, wtPath, "add", "second.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := gitDirRaw(ctx, wtPath, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "second branch"); err != nil {
		t.Fatal(err)
	}
	sha2 := git("rev-parse", "feat/second")
	plans2 := r.Integrations(ctx, map[string]*Candidate{
		sha2: {Branches: []string{"feat/second"}, Tasks: []string{"VRN-3"}},
	}, nil)
	if len(plans2) != 1 || plans2[0].MergeMode != MergeModeThreeWay {
		t.Fatalf("expected clean three_way plan for second branch, got %+v", plans2)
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
		errs[0] = r.Integrate(ctx, p1)
	}()
	go func() {
		defer wg.Done()
		<-start
		errs[1] = wtRepo.Integrate(ctx, p2)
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
		t.Fatalf("expected exactly 1 concurrent 3-way Integrate to succeed and 1 to see stale target, got errs=%v", errs)
	}
}

func TestCheckIntegrationWithTransformPublishesDerivedTreeAndFailsClosed(t *testing.T) {
	t.Parallel()
	r, plan, _, c2, git := divergedFixture(t)
	plan.CanMerge = true
	ctx := t.Context()
	worktreesBefore := git("worktree", "list", "--porcelain")

	// 1. Transform error fails closed before run is called and leaves main untouched.
	runCalled := false
	_, err := r.CheckIntegrationWithTransform(ctx, plan, "suite", func(ctx context.Context, targetHead, sourceSHA, mergeTreeOID string) (string, error) {
		paths, diffErr := r.TreeDiffPaths(ctx, targetHead, mergeTreeOID)
		if diffErr != nil || !slices.Equal(paths, []string{"feat1.txt", "feat2.txt"}) {
			t.Fatalf("unexpected TreeDiffPaths: %v err=%v", paths, diffErr)
		}
		return "", errors.New("derived build failed")
	}, func(ctx context.Context, commit string) (IntegrationProof, error) {
		runCalled = true
		return IntegrationProof{}, nil
	})
	if err == nil || runCalled || git("rev-parse", "main") != plan.TargetHead {
		t.Fatalf("transform error did not fail closed: err=%v runCalled=%v", err, runCalled)
	}

	// 2. Transform returning invalid/missing treeOID fails closed before run is called.
	_, err = r.CheckIntegrationWithTransform(ctx, plan, "suite", func(ctx context.Context, _, _, _ string) (string, error) {
		return strings.Repeat("a", 40), nil
	}, func(ctx context.Context, commit string) (IntegrationProof, error) {
		runCalled = true
		return IntegrationProof{}, nil
	})
	if err == nil || runCalled || git("rev-parse", "main") != plan.TargetHead {
		t.Fatalf("missing treeOID did not fail closed: err=%v runCalled=%v", err, runCalled)
	}

	// 3. Transform publishing a valid derived file produces a new treeOID evaluated by run and applied to main.
	var evaluatedCommit, evaluatedTree string
	v, err := r.CheckIntegrationWithTransform(ctx, plan, "suite", func(ctx context.Context, _, _, mergeTreeOID string) (string, error) {
		tmpDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(tmpDir, "derived.txt"), []byte("built-from-merge\n"), 0600); err != nil {
			return "", err
		}
		// Compute expected treeOID via isolated index on the same temp dir.
		tmpIdx := filepath.Join(t.TempDir(), "idx")
		commonDir, err := r.CommonDir(ctx)
		if err != nil {
			return "", err
		}
		gitIsolated := func(args ...string) string {
			t.Helper()
			cmd := r.gitCommand(ctx, args...)
			cmd.Env = append(cmd.Env, "GIT_DIR="+commonDir, "GIT_WORK_TREE="+tmpDir, "GIT_INDEX_FILE="+tmpIdx)
			out, cmdErr := cmd.Output()
			if cmdErr != nil {
				t.Fatalf("git %v: %v", args, cmdErr)
			}
			return strings.TrimSpace(string(out))
		}
		gitIsolated("read-tree", mergeTreeOID)
		gitIsolated("add", "-f", "derived.txt")
		expectedTree := gitIsolated("write-tree")
		if err := r.PublishVerifiedTree(ctx, mergeTreeOID, expectedTree, tmpDir, []string{"derived.txt"}); err != nil {
			return "", err
		}
		return expectedTree, nil
	}, func(ctx context.Context, commit string) (IntegrationProof, error) {
		evaluatedCommit = commit
		tree, treeErr := r.CommitTreeSHA(ctx, commit)
		if treeErr != nil {
			return IntegrationProof{}, treeErr
		}
		evaluatedTree = tree
		return IntegrationProof{Tree: tree, Checks: "suite", Passed: true}, nil
	})
	if err != nil {
		t.Fatalf("CheckIntegrationWithTransform failed: %v", err)
	}
	if evaluatedCommit == "" || evaluatedTree == "" {
		t.Fatal("expected run callback to evaluate transformed commit")
	}
	if err := r.ApplyVerified(ctx, plan, "suite", v); err != nil {
		t.Fatalf("ApplyVerified failed: %v", err)
	}
	newMain := git("rev-parse", "main")
	if newMain != evaluatedCommit || git("rev-parse", "main^{tree}") != evaluatedTree {
		t.Fatalf("main does not match evaluated transformed commit: got %s want %s", newMain, evaluatedCommit)
	}
	if got := git("show", "main:derived.txt"); got != "built-from-merge" {
		t.Fatalf("expected derived.txt in merged main tree, got %q", got)
	}
	if git("branch", "--show-current") != "feat/threeway" || git("rev-parse", "HEAD") != c2 {
		t.Fatal("working checkout HEAD or branch changed during transformed merge")
	}
	if git("worktree", "list", "--porcelain") != worktreesBefore {
		t.Fatal("worktree list mutated during transformed merge")
	}
}
