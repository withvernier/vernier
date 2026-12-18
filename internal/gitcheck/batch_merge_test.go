package gitcheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "gitcheck-home-*")
	if err != nil {
		os.Exit(1)
	}
	_ = os.Setenv("HOME", home)
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}

func TestCheckBatchCompatibilityContactless(t *testing.T) {
	t.Parallel()
	repo := Repository{Key: "repo", Path: t.TempDir(), Branch: "main"}
	git := func(args ...string) string {
		t.Helper()
		out, err := repo.git(t.Context(), args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	writeFile := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo.Path, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	git("init", "-b", "main")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.invalid")
	writeFile("shared.txt", "base\n")
	git("add", ".")
	git("commit", "-m", "base")
	base := git("rev-parse", "HEAD")

	makeBranch := func(branch, file, body string) string {
		t.Helper()
		git("checkout", "-b", branch, base)
		writeFile(file, body)
		git("add", file)
		git("commit", "-m", "feat "+branch)
		return git("rev-parse", "HEAD")
	}

	shaA := makeBranch("feat/a", "a.txt", "alpha\n")
	shaB := makeBranch("feat/b", "b.txt", "beta\n")
	shaC1 := makeBranch("feat/c1", "shared.txt", "from-c1\n")
	shaC2 := makeBranch("feat/c2", "shared.txt", "from-c2\n")

	git("checkout", "main")
	writeFile("main.txt", "main-advance\n")
	git("add", "main.txt")
	git("commit", "-m", "advance main")
	head := git("rev-parse", "HEAD")

	plans := []Integration{
		{Repo: "repo", Target: "main", TargetHead: head, Source: "feat/a", SHA: shaA, CanMerge: true, MergeMode: MergeModeThreeWay},
		{Repo: "repo", Target: "main", TargetHead: head, Source: "feat/b", SHA: shaB, CanMerge: true, MergeMode: MergeModeThreeWay},
		{Repo: "repo", Target: "main", TargetHead: head, Source: "feat/c1", SHA: shaC1, CanMerge: true, MergeMode: MergeModeThreeWay},
		{Repo: "repo", Target: "main", TargetHead: head, Source: "feat/c2", SHA: shaC2, CanMerge: true, MergeMode: MergeModeThreeWay},
	}

	got := repo.CheckBatchCompatibility(t.Context(), head, plans)
	if len(got.Compatible) != 3 {
		t.Fatalf("expected 3 compatible plans (a, b, and one of c1/c2), got %d: %+v", len(got.Compatible), got)
	}
	if len(got.Conflicts) != 1 || len(got.Conflicts[0].Conflicts) != 1 || got.Conflicts[0].Conflicts[0] != "shared.txt" {
		t.Fatalf("expected 1 conflict on shared.txt, got %+v", got.Conflicts)
	}
	if got.CombinedTreeOID == "" || got.CombinedCommit == "" {
		t.Fatalf("expected combined tree and commit OIDs, got %+v", got)
	}
	if cur := git("rev-parse", "main"); cur != head {
		t.Fatalf("main moved from %s to %s", head, cur)
	}
	if status := git("status", "--porcelain"); status != "" {
		t.Fatalf("working tree modified: %q", status)
	}

	// Verify CheckBatchIntegration + ApplyVerifiedBatch runs check ONCE and merges all 3 compatible branches.
	for i := range plans {
		plans[i].Commits = []string{plans[i].SHA}
		plans[i].UpdateCheckout = true
	}
	evalRuns := 0
	verified, compat, err := repo.CheckBatchIntegration(t.Context(), head, plans, "batch-policy", func(ctx context.Context, commit string) (IntegrationProof, error) {
		evalRuns++
		tree, treeErr := repo.CommitTreeSHA(ctx, commit)
		if treeErr != nil {
			return IntegrationProof{}, treeErr
		}
		return IntegrationProof{Tree: tree, Checks: "batch-policy", Passed: true}, nil
	})
	if err != nil {
		t.Fatalf("CheckBatchIntegration failed: %v", err)
	}
	if evalRuns != 1 || len(compat.Compatible) != 3 {
		t.Fatalf("expected 1 eval run for 3 compatible plans, got runs=%d compat=%d", evalRuns, len(compat.Compatible))
	}
	if err := repo.ApplyVerifiedBatch(t.Context(), verified, "batch-policy"); err != nil {
		t.Fatalf("ApplyVerifiedBatch failed: %v", err)
	}
	newHead := git("rev-parse", "main")
	for _, p := range compat.Compatible {
		if !repo.Contains(t.Context(), p.SHA, newHead) {
			t.Fatalf("expected main %s to contain compatible branch %s (%s)", newHead, p.Source, p.SHA)
		}
	}
	if repo.Contains(t.Context(), compat.Conflicts[0].Plan.SHA, newHead) {
		t.Fatalf("conflicting branch %s must not be merged", compat.Conflicts[0].Plan.Source)
	}
	assertBatchFirstParentChain(t, repo, head, newHead, verified.AppliedCommits(), compat.AppliedCommits, compat.Compatible)
}

func TestUpdateTargetBatchToVerifiesAllSourceRefs(t *testing.T) {
	t.Parallel()
	repo := Repository{Key: "repo", Path: t.TempDir(), Branch: "main"}
	git := func(args ...string) string {
		t.Helper()
		out, err := repo.git(t.Context(), args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	writeFile := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo.Path, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	git("init", "-b", "main")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.invalid")
	writeFile("base.txt", "base\n")
	git("add", ".")
	git("commit", "-m", "base")
	base := git("rev-parse", "HEAD")

	git("checkout", "-b", "feat/first", base)
	writeFile("first.txt", "first\n")
	git("add", "first.txt")
	git("commit", "-m", "feat first")
	shaFirst := git("rev-parse", "HEAD")

	git("checkout", "-b", "feat/second", base)
	writeFile("second.txt", "second\n")
	git("add", "second.txt")
	git("commit", "-m", "feat second")
	shaSecond := git("rev-parse", "HEAD")

	// Keep main unchecked-out so updateTargetBatchTo uses atomic `git update-ref --stdin`.
	git("checkout", "--detach", base)
	plans := []Integration{
		{Repo: "repo", Target: "main", TargetHead: base, Source: "feat/first", SHA: shaFirst, Commits: []string{shaFirst}, CanMerge: true, MergeMode: MergeModeThreeWay},
		{Repo: "repo", Target: "main", TargetHead: base, Source: "feat/second", SHA: shaSecond, Commits: []string{shaSecond}, CanMerge: true, MergeMode: MergeModeThreeWay},
	}

	verified, compat, err := repo.CheckBatchIntegration(t.Context(), base, plans, "batch-policy", func(ctx context.Context, commit string) (IntegrationProof, error) {
		tree, treeErr := repo.CommitTreeSHA(ctx, commit)
		if treeErr != nil {
			return IntegrationProof{}, treeErr
		}
		return IntegrationProof{Tree: tree, Checks: "batch-policy", Passed: true}, nil
	})
	if err != nil || len(compat.Compatible) != 2 {
		t.Fatalf("CheckBatchIntegration failed: compat=%+v err=%v", compat, err)
	}

	// Mutate the SECOND plan's branch after verification so plans[0] is still valid while plans[1] drifted.
	secondBranch := verified.Plans()[1].Source
	git("checkout", secondBranch)
	writeFile("drift.txt", "unreviewed\n")
	git("add", "drift.txt")
	git("commit", "-m", "unreviewed drift on second branch")
	git("checkout", "--detach", base)

	// Direct atomic updateTargetBatchTo MUST reject because refs/heads/<secondBranch> moved.
	if err := repo.updateTargetBatchTo(t.Context(), verified.Plans(), base, verified.Commit(), false, "CTX: batch merge test"); err == nil {
		t.Fatal("updateTargetBatchTo succeeded despite second branch drifting")
	}
	if cur := git("rev-parse", "main"); cur != base {
		t.Fatalf("main moved after updateTargetBatchTo failure: got %s want %s", cur, base)
	}

	// Full ApplyVerifiedBatch MUST also fail closed and leave main untouched.
	if err := repo.ApplyVerifiedBatch(t.Context(), verified, "batch-policy"); err == nil {
		t.Fatal("ApplyVerifiedBatch succeeded despite second branch drifting")
	}
	if cur := git("rev-parse", "main"); cur != base {
		t.Fatalf("main moved after ApplyVerifiedBatch failure: got %s want %s", cur, base)
	}
}

func TestBatchMergeNeutralizesExecutableGitConfig(t *testing.T) {
	t.Parallel()
	repo := Repository{Key: "repo", Path: t.TempDir(), Branch: "main"}
	git := func(args ...string) string {
		t.Helper()
		out, err := repo.git(t.Context(), args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	writeFile := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo.Path, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	git("init", "-b", "main")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.invalid")
	writeFile(".gitattributes", "* merge=evil filter=evil\n")
	writeFile("shared.txt", "line1\nline2\nline3\nline4\nline5\nline6\nline7\nline8\n")
	git("add", ".")
	git("commit", "-m", "base")
	base := git("rev-parse", "HEAD")

	git("checkout", "-b", "feat/left", base)
	writeFile("shared.txt", "left1\nline2\nline3\nline4\nline5\nline6\nline7\nline8\n")
	git("add", "shared.txt")
	git("commit", "-m", "left edit")
	shaLeft := git("rev-parse", "HEAD")

	git("checkout", "-b", "feat/right", base)
	writeFile("shared.txt", "line1\nline2\nline3\nline4\nline5\nline6\nline7\nright8\n")
	git("add", "shared.txt")
	git("commit", "-m", "right edit")
	shaRight := git("rev-parse", "HEAD")

	git("checkout", "-b", "feat/conflict", base)
	writeFile("shared.txt", "conflict1\nline2\nline3\nline4\nline5\nline6\nline7\nline8\n")
	git("add", "shared.txt")
	git("commit", "-m", "conflict edit")
	shaConflict := git("rev-parse", "HEAD")

	git("checkout", "-b", "feat/disjoint", base)
	writeFile("disjoint.txt", "clean\n")
	git("add", "disjoint.txt")
	git("commit", "-m", "disjoint edit")
	shaDisjoint := git("rev-parse", "HEAD")

	git("checkout", "main")

	marker := filepath.Join(t.TempDir(), "pwned")
	git("config", "merge.evil.driver", "touch '"+marker+"'")
	git("config", "filter.evil.clean", "touch '"+marker+"'")
	git("config", "filter.evil.smudge", "touch '"+marker+"'")

	plans := []Integration{
		{Repo: "repo", Target: "main", TargetHead: base, Source: "feat/left", SHA: shaLeft, Commits: []string{shaLeft}, CanMerge: true, MergeMode: MergeModeThreeWay},
		{Repo: "repo", Target: "main", TargetHead: base, Source: "feat/right", SHA: shaRight, Commits: []string{shaRight}, CanMerge: true, MergeMode: MergeModeThreeWay},
		{Repo: "repo", Target: "main", TargetHead: base, Source: "feat/conflict", SHA: shaConflict, Commits: []string{shaConflict}, CanMerge: true, MergeMode: MergeModeThreeWay},
		{Repo: "repo", Target: "main", TargetHead: base, Source: "feat/disjoint", SHA: shaDisjoint, Commits: []string{shaDisjoint}, CanMerge: true, MergeMode: MergeModeThreeWay},
	}

	compat := repo.CheckBatchCompatibility(t.Context(), base, plans)
	if len(compat.Compatible) < 2 {
		t.Fatalf("expected at least 2 compatible plans (disjoint + one shared.txt branch), got %+v", compat)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("hostile git merge driver or filter executed during CheckBatchCompatibility: %v", err)
	}
}

func TestAnnotateBatchCompatibilityDryRunContactlessAndCached(t *testing.T) {
	clearBatchDryRunCache()
	repo := Repository{Key: "repo", Path: t.TempDir(), Branch: "main"}
	git := func(args ...string) string {
		t.Helper()
		out, err := repo.git(t.Context(), args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	writeFile := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo.Path, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	git("init", "-b", "main")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.invalid")
	writeFile("shared.txt", "base\n")
	git("add", ".")
	git("commit", "-m", "base")
	base := git("rev-parse", "HEAD")

	makeBranch := func(branch, file, body string) string {
		t.Helper()
		git("checkout", "-b", branch, base)
		writeFile(file, body)
		git("add", file)
		git("commit", "-m", "feat "+branch)
		return git("rev-parse", "HEAD")
	}

	shaA := makeBranch("feat/a", "a.txt", "alpha\n")
	shaB := makeBranch("feat/b", "b.txt", "beta\n")
	shaC1 := makeBranch("feat/c1", "shared.txt", "from-c1\n")
	shaC2 := makeBranch("feat/c2", "shared.txt", "from-c2\n")

	git("checkout", "main")
	writeFile("main.txt", "main-advance\n")
	git("add", "main.txt")
	git("commit", "-m", "advance main")
	head := git("rev-parse", "HEAD")

	plans := []Integration{
		{Repo: "repo", Target: "main", TargetHead: head, Source: "feat/a", SHA: shaA, CanMerge: true, MergeMode: MergeModeThreeWay},
		{Repo: "repo", Target: "main", TargetHead: head, Source: "feat/b", SHA: shaB, CanMerge: true, MergeMode: MergeModeThreeWay},
		{Repo: "repo", Target: "main", TargetHead: head, Source: "feat/c1", SHA: shaC1, CanMerge: true, MergeMode: MergeModeThreeWay},
		{Repo: "repo", Target: "main", TargetHead: head, Source: "feat/c2", SHA: shaC2, CanMerge: true, MergeMode: MergeModeThreeWay},
	}

	repo.AnnotateBatchCompatibility(t.Context(), plans)

	compatCount := 0
	conflictCount := 0
	for _, p := range plans {
		if !p.CanMerge {
			t.Fatalf("dry-run must preserve CanMerge on %s", p.Source)
		}
		if p.BatchCompatible {
			compatCount++
			if p.BatchSize != 3 || len(p.BatchConflicts) != 0 || p.BatchReason != "" {
				t.Fatalf("unexpected compatible plan metadata: %+v", p)
			}
		} else {
			conflictCount++
			if p.BatchSize != 0 || len(p.BatchConflicts) != 1 || p.BatchConflicts[0] != "shared.txt" || p.BatchReason == "" {
				t.Fatalf("unexpected conflicting plan metadata: %+v", p)
			}
		}
	}
	if compatCount != 3 || conflictCount != 1 {
		t.Fatalf("expected 3 compatible and 1 conflicting plan, got compat=%d conflict=%d (%+v)", compatCount, conflictCount, plans)
	}
	if cur := git("rev-parse", "main"); cur != head {
		t.Fatalf("dry-run moved main from %s to %s", head, cur)
	}
	if status := git("status", "--porcelain"); status != "" {
		t.Fatalf("dry-run modified working tree: %q", status)
	}

	// Verify cache entry was stored for (repo, head, sortedSHAs).
	key := batchDryRunKey(repo, head, plans)
	if _, ok := lookupBatchDryRun(key); !ok {
		t.Fatalf("expected dry-run batch result to be cached under key %q", key)
	}

	// Two mutually conflicting branches alone must not form a batch (BatchCompatible=false for both).
	pairOnly := []Integration{
		{Repo: "repo", Target: "main", TargetHead: head, Source: "feat/c1", SHA: shaC1, CanMerge: true, MergeMode: MergeModeThreeWay},
		{Repo: "repo", Target: "main", TargetHead: head, Source: "feat/c2", SHA: shaC2, CanMerge: true, MergeMode: MergeModeThreeWay},
	}
	repo.AnnotateBatchCompatibility(t.Context(), pairOnly)
	pairConflicts := 0
	for _, p := range pairOnly {
		if p.BatchCompatible || p.BatchSize != 0 {
			t.Fatalf("mutually conflicting pair must not be marked batchCompatible: %+v", pairOnly)
		}
		if len(p.BatchConflicts) == 1 && p.BatchConflicts[0] == "shared.txt" {
			pairConflicts++
		}
	}
	if pairConflicts != 1 {
		t.Fatalf("expected 1 branch carrying shared.txt batch conflict, got %+v", pairOnly)
	}
}

func publishDerivedTestTree(t *testing.T, ctx context.Context, repo Repository, baseTree, name, body string) string {
	t.Helper()
	tmpFile := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(tmpFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	blob, err := repo.git(ctx, "hash-object", "-w", tmpFile)
	if err != nil {
		t.Fatalf("hash-object: %v", err)
	}
	idxFile := filepath.Join(t.TempDir(), "idx")
	runIdx := func(args ...string) string {
		c := repo.gitCommand(ctx, args...)
		c.Env = append(c.Env, "GIT_INDEX_FILE="+idxFile)
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return string(out)
	}
	runIdx("read-tree", baseTree)
	runIdx("update-index", "--add", "--cacheinfo", "100644,"+blob+","+name)
	return runIdx("write-tree")[:40]
}

func TestCheckBatchAndFastForwardWithTransform(t *testing.T) {
	t.Parallel()
	repo := Repository{Key: "repo", Path: t.TempDir(), Branch: "main"}
	git := func(args ...string) string {
		t.Helper()
		out, err := repo.git(t.Context(), args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	writeFile := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo.Path, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	git("init", "-b", "main")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.invalid")
	writeFile("base.txt", "base\n")
	git("add", ".")
	git("commit", "-m", "base")
	base := git("rev-parse", "HEAD")

	git("checkout", "-b", "feat/a", base)
	writeFile("a.txt", "alpha\n")
	git("add", "a.txt")
	git("commit", "-m", "feat a")
	shaA := git("rev-parse", "HEAD")

	git("checkout", "-b", "feat/b", base)
	writeFile("b.txt", "beta\n")
	git("add", "b.txt")
	git("commit", "-m", "feat b")
	shaB := git("rev-parse", "HEAD")
	git("checkout", "--detach", base)

	plans := []Integration{
		{Repo: "repo", Target: "main", TargetHead: base, Source: "feat/a", SHA: shaA, Commits: []string{shaA}, CanMerge: true, MergeMode: MergeModeThreeWay},
		{Repo: "repo", Target: "main", TargetHead: base, Source: "feat/b", SHA: shaB, Commits: []string{shaB}, CanMerge: true, MergeMode: MergeModeThreeWay},
	}

	// 1. Failing transform must fail closed.
	if _, _, err := repo.CheckBatchIntegrationWithTransform(t.Context(), base, plans, "p", func(context.Context, string, string, string) (string, error) {
		return "", errors.New("transform boom")
	}, func(ctx context.Context, commit string) (IntegrationProof, error) {
		t.Fatal("check should not run when transform fails")
		return IntegrationProof{}, nil
	}); err == nil {
		t.Fatal("expected transform error to fail closed")
	}

	// 2. Valid transform produces a batch commit with the transformed tree and both branches as ancestors.
	var transformedTree string
	verified, compat, err := repo.CheckBatchIntegrationWithTransform(t.Context(), base, plans, "p", func(ctx context.Context, _, _, mergeTree string) (string, error) {
		transformedTree = publishDerivedTestTree(t, ctx, repo, mergeTree, "dist.txt", "batch-derived\n")
		return transformedTree, nil
	}, func(ctx context.Context, commit string) (IntegrationProof, error) {
		tree, e := repo.CommitTreeSHA(ctx, commit)
		if e != nil {
			return IntegrationProof{}, e
		}
		return IntegrationProof{Tree: tree, Checks: "p", Passed: true}, nil
	})
	if err != nil {
		t.Fatalf("CheckBatchIntegrationWithTransform failed: %v", err)
	}
	if verified.Tree() != transformedTree || compat.CombinedTreeOID != transformedTree {
		t.Fatalf("expected transformed tree %s, got verified=%s compat=%s", transformedTree, verified.Tree(), compat.CombinedTreeOID)
	}
	if !repo.Contains(t.Context(), shaA, verified.Commit()) || !repo.Contains(t.Context(), shaB, verified.Commit()) {
		t.Fatal("transformed batch commit lost branch ancestry")
	}
	assertBatchFirstParentChain(t, repo, base, verified.Commit(), verified.AppliedCommits(), compat.AppliedCommits, compat.Compatible)

	// 3. CheckFastForwardWithTransform materializes derived tree on FF branch and passes ApplyVerified.
	ffPlan := Integration{Repo: "repo", Target: "main", TargetHead: base, Source: "feat/a", SHA: shaA, Commits: []string{shaA}, CanMerge: true, MergeMode: MergeModeFastForward}
	var ffTree string
	ffVerified, err := repo.CheckFastForwardWithTransform(t.Context(), ffPlan, "p", func(ctx context.Context, _, _, sourceTree string) (string, error) {
		ffTree = publishDerivedTestTree(t, ctx, repo, sourceTree, "ff-dist.txt", "ff-derived\n")
		return ffTree, nil
	}, func(ctx context.Context, commit string) (IntegrationProof, error) {
		tree, e := repo.CommitTreeSHA(ctx, commit)
		if e != nil {
			return IntegrationProof{}, e
		}
		return IntegrationProof{Tree: tree, Checks: "p", Passed: true}, nil
	})
	if err != nil {
		t.Fatalf("CheckFastForwardWithTransform failed: %v", err)
	}
	ffPlan.MergeMode = MergeModeThreeWay
	if err := repo.ApplyVerified(t.Context(), ffPlan, "p", ffVerified); err != nil {
		t.Fatalf("ApplyVerified on FF derived merge failed: %v", err)
	}
	if got := git("show", "main:ff-dist.txt"); got != "ff-derived" {
		t.Fatalf("main:ff-dist.txt = %q, want ff-derived", got)
	}
}

func assertBatchFirstParentChain(
	t *testing.T,
	repo Repository,
	oldHead, newHead string,
	verifiedCommits, compatCommits []string,
	plans []Integration,
) {
	t.Helper()
	raw, err := repo.git(t.Context(), "rev-list", "--first-parent", "--reverse", oldHead+".."+newHead)
	if err != nil {
		t.Fatalf("rev-list --first-parent %s..%s: %v", oldHead, newHead, err)
	}
	chain := strings.Fields(raw)
	if len(chain) != len(plans) {
		t.Fatalf("first-parent chain len=%d (%v), want %d", len(chain), chain, len(plans))
	}
	if !slices.Equal(verifiedCommits, chain) {
		t.Fatalf("verified.AppliedCommits()=%v, want first-parent chain %v", verifiedCommits, chain)
	}
	if !slices.Equal(compatCommits, chain) {
		t.Fatalf("compat.AppliedCommits=%v, want first-parent chain %v", compatCommits, chain)
	}
	for i, sha := range chain {
		subj, err := repo.git(t.Context(), "show", "-s", "--format=%s", sha)
		if err != nil {
			t.Fatalf("git show subject %s: %v", sha, err)
		}
		if strings.Contains(subj, "CTX:") || strings.Contains(subj, "dry-run") {
			t.Fatalf("commit %s has forbidden dry-run/CTX subject: %q", sha, subj)
		}
		want := fmt.Sprintf("merge %s into %s", plans[i].Source, plans[i].Target)
		if subj != want {
			t.Fatalf("commit %s subject = %q, want %q", sha, subj, want)
		}
	}
}
