package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func initGCTestRepo(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runGitGC(t, dir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitGC(t, dir, "add", "README.md")
	runGitGC(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "initial")
	return dir
}

func runGitGC(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

type gcTestFixture struct {
	repo                string
	coordCleanWT        string
	runnerUntrackedWT   string
	coordTrackedDirtyWT string
	coordProtectedWT    string
	runnerUnmergedWT    string
	manualWT            string
}

func setupGCTestFixture(t *testing.T) gcTestFixture {
	t.Helper()
	repo := initGCTestRepo(t)
	wtRoot := filepath.Join(repo, ".worktrees")
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	fx := gcTestFixture{
		repo:                repo,
		coordCleanWT:        filepath.Join(wtRoot, "coord-clean-1"),
		runnerUntrackedWT:   filepath.Join(wtRoot, "runner-dirty-untracked"),
		coordTrackedDirtyWT: filepath.Join(wtRoot, "coord-dirty-tracked"),
		coordProtectedWT:    filepath.Join(wtRoot, "coord-protected"),
		runnerUnmergedWT:    filepath.Join(wtRoot, "runner-unmerged"),
		manualWT:            filepath.Join(wtRoot, "manual-feature"),
	}
	runGitGC(t, repo, "worktree", "add", "-b", "coord/clean-1", fx.coordCleanWT, "main")

	runGitGC(t, repo, "worktree", "add", "-b", "runner/dirty-untracked", fx.runnerUntrackedWT, "main")
	if err := os.WriteFile(filepath.Join(fx.runnerUntrackedWT, "dist.tmp"), []byte("build artifact\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runGitGC(t, repo, "worktree", "add", "-b", "coord/dirty-tracked", fx.coordTrackedDirtyWT, "main")
	if err := os.WriteFile(filepath.Join(fx.coordTrackedDirtyWT, "README.md"), []byte("uncommitted edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runGitGC(t, repo, "worktree", "add", "-b", "coord/protected", fx.coordProtectedWT, "main")

	runGitGC(t, repo, "worktree", "add", "-b", "runner/unmerged", fx.runnerUnmergedWT, "main")
	if err := os.WriteFile(filepath.Join(fx.runnerUnmergedWT, "wip.txt"), []byte("wip\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitGC(t, fx.runnerUnmergedWT, "add", "wip.txt")
	runGitGC(t, fx.runnerUnmergedWT, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "unmerged wip")

	runGitGC(t, repo, "worktree", "add", "-b", "feat/manual", fx.manualWT, "main")
	runGitGC(t, repo, "branch", "coord/orphan-merged", "main")
	runGitGC(t, repo, "branch", "feat/keep-merged", "main")
	return fx
}

func TestPruneStaleWorktreesDryRunAndSafePass(t *testing.T) {
	fx := setupGCTestFixture(t)
	futureNow := time.Now().Add(48 * time.Hour)

	dryReport, err := PruneStaleWorktrees(t.Context(), fx.repo, StaleWorktreeGCOptions{
		TargetBranch:        "main",
		OlderThan:           24 * time.Hour,
		Now:                 futureNow,
		ProtectedRoots:      map[string]bool{fx.coordProtectedWT: true},
		ForceDirtyMerged:    false,
		PruneMergedBranches: true,
		DryRun:              true,
	})
	if err != nil {
		t.Fatalf("DryRun PruneStaleWorktrees failed: %v", err)
	}
	if len(dryReport.PrunedWorktrees) != 1 || dryReport.PrunedWorktrees[0].Path != fx.coordCleanWT {
		t.Fatalf("DryRun expected only coord-clean-1, got %+v", dryReport.PrunedWorktrees)
	}
	if _, err := os.Stat(fx.coordCleanWT); err != nil {
		t.Fatalf("DryRun must not remove worktree: %v", err)
	}

	report, err := PruneStaleWorktrees(t.Context(), fx.repo, StaleWorktreeGCOptions{
		TargetBranch:        "main",
		OlderThan:           24 * time.Hour,
		Now:                 futureNow,
		ProtectedRoots:      map[string]bool{fx.coordProtectedWT: true},
		ForceDirtyMerged:    false,
		PruneMergedBranches: true,
	})
	if err != nil {
		t.Fatalf("PruneStaleWorktrees safe pass failed: %v", err)
	}
	if len(report.Errors) != 0 {
		t.Fatalf("unexpected errors: %+v", report.Errors)
	}
	if len(report.PrunedWorktrees) != 1 || report.PrunedWorktrees[0].Path != fx.coordCleanWT {
		t.Fatalf("safe pass pruned = %+v, want [%s]", report.PrunedWorktrees, fx.coordCleanWT)
	}
	if !slices.Contains(report.PrunedBranches, "coord/clean-1") || !slices.Contains(report.PrunedBranches, "coord/orphan-merged") {
		t.Fatalf("safe pass pruned branches = %+v", report.PrunedBranches)
	}
	if slices.Contains(report.PrunedBranches, "feat/keep-merged") {
		t.Fatalf("unmanaged branch must not be pruned: %+v", report.PrunedBranches)
	}
	if _, err := os.Stat(fx.coordCleanWT); !os.IsNotExist(err) {
		t.Fatalf("expected coordCleanWT removed, err=%v", err)
	}
	if _, err := os.Stat(fx.runnerUntrackedWT); err != nil {
		t.Fatalf("expected runnerUntrackedWT preserved when ForceDirtyMerged=false: %v", err)
	}
}

func TestPruneStaleWorktreesForceDirtyMergedPreservesTrackedAndProtected(t *testing.T) {
	fx := setupGCTestFixture(t)
	futureNow := time.Now().Add(48 * time.Hour)

	report, err := PruneStaleWorktrees(t.Context(), fx.repo, StaleWorktreeGCOptions{
		TargetBranch:        "main",
		OlderThan:           24 * time.Hour,
		Now:                 futureNow,
		ProtectedRoots:      map[string]bool{fx.coordProtectedWT: true},
		ForceDirtyMerged:    true,
		PruneMergedBranches: true,
	})
	if err != nil {
		t.Fatalf("PruneStaleWorktrees ForceDirtyMerged failed: %v", err)
	}
	if len(report.Errors) != 0 {
		t.Fatalf("unexpected errors: %+v", report.Errors)
	}
	if len(report.PrunedWorktrees) != 2 {
		t.Fatalf("expected 2 pruned worktrees (clean + untracked merged), got %+v", report.PrunedWorktrees)
	}
	if _, err := os.Stat(fx.runnerUntrackedWT); !os.IsNotExist(err) {
		t.Fatalf("expected runnerUntrackedWT removed with ForceDirtyMerged=true, err=%v", err)
	}
	for _, keep := range []string{fx.coordTrackedDirtyWT, fx.coordProtectedWT, fx.runnerUnmergedWT, fx.manualWT} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected worktree %s to be preserved: %v", keep, err)
		}
	}
	branches := runGitGC(t, fx.repo, "branch", "--list")
	if !strings.Contains(branches, "feat/keep-merged") || !strings.Contains(branches, "runner/unmerged") {
		t.Fatalf("expected preserved branches missing from:\n%s", branches)
	}
	if strings.Contains(branches, "coord/orphan-merged") || strings.Contains(branches, "runner/dirty-untracked") {
		t.Fatalf("expected pruned branches still present:\n%s", branches)
	}
}

func TestPruneStaleWorktreesRespectsOlderThanAge(t *testing.T) {
	repo := initGCTestRepo(t)
	recentWT := filepath.Join(repo, ".worktrees", "coord-recent")
	if err := os.MkdirAll(filepath.Dir(recentWT), 0o755); err != nil {
		t.Fatal(err)
	}
	runGitGC(t, repo, "worktree", "add", "-b", "coord/recent", recentWT, "main")

	report, err := PruneStaleWorktrees(t.Context(), repo, StaleWorktreeGCOptions{
		TargetBranch: "main",
		OlderThan:    24 * time.Hour,
		Now:          time.Now().Add(2 * time.Hour),
	})
	if err != nil {
		t.Fatalf("PruneStaleWorktrees failed: %v", err)
	}
	if len(report.PrunedWorktrees) != 0 {
		t.Fatalf("recent worktree must not be pruned: %+v", report.PrunedWorktrees)
	}
	if len(report.SkippedWorktrees) != 1 || report.SkippedWorktrees[0].Reason != "too_recent" {
		t.Fatalf("expected too_recent skip reason, got %+v", report.SkippedWorktrees)
	}
}

func TestPruneStaleWorktreesMergedOlderThanAndProtectsPoolSlots(t *testing.T) {
	repo := initGCTestRepo(t)
	wtRoot := filepath.Join(repo, ".worktrees")
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	mergedWT := filepath.Join(wtRoot, "coord-merged-1")
	poolDetachedWT := filepath.Join(wtRoot, "coord-pool-0")
	poolBranchWT := filepath.Join(wtRoot, "coord-pool-1")
	runGitGC(t, repo, "worktree", "add", "-b", "coord/merged-1", mergedWT, "main")
	runGitGC(t, repo, "worktree", "add", "--detach", poolDetachedWT, "main")
	runGitGC(t, repo, "worktree", "add", "-b", "coord/pool-1", poolBranchWT, "main")

	// Before DefaultMergedWorktreeMaxAge elapses, merged worktree is kept as too_recent.
	tooEarly, err := PruneStaleWorktrees(t.Context(), repo, StaleWorktreeGCOptions{
		TargetBranch:        "main",
		OlderThan:           DefaultStaleWorktreeMaxAge,
		MergedOlderThan:     DefaultMergedWorktreeMaxAge,
		Now:                 time.Now().Add(DefaultMergedWorktreeMaxAge / 2),
		ForceDirtyMerged:    true,
		PruneMergedBranches: true,
	})
	if err != nil {
		t.Fatalf("PruneStaleWorktrees tooEarly failed: %v", err)
	}
	if len(tooEarly.PrunedWorktrees) != 0 {
		t.Fatalf("merged worktree younger than MergedOlderThan must not be pruned: %+v", tooEarly.PrunedWorktrees)
	}

	// After DefaultMergedWorktreeMaxAge (still well below 24h OlderThan), merged worktree is pruned
	// while coord-pool-* slots remain protected.
	report, err := PruneStaleWorktrees(t.Context(), repo, StaleWorktreeGCOptions{
		TargetBranch:        "main",
		OlderThan:           DefaultStaleWorktreeMaxAge,
		MergedOlderThan:     DefaultMergedWorktreeMaxAge,
		Now:                 time.Now().Add(DefaultMergedWorktreeMaxAge + 5*time.Minute),
		ForceDirtyMerged:    true,
		PruneMergedBranches: true,
	})
	if err != nil {
		t.Fatalf("PruneStaleWorktrees with MergedOlderThan failed: %v", err)
	}
	if len(report.Errors) != 0 {
		t.Fatalf("unexpected GC errors: %+v", report.Errors)
	}
	if len(report.PrunedWorktrees) != 1 || report.PrunedWorktrees[0].Path != mergedWT {
		t.Fatalf("expected only %s pruned, got %+v", mergedWT, report.PrunedWorktrees)
	}
	if !slices.Contains(report.PrunedBranches, "coord/merged-1") {
		t.Fatalf("expected coord/merged-1 branch pruned, got %+v", report.PrunedBranches)
	}
	if slices.Contains(report.PrunedBranches, "coord/pool-1") {
		t.Fatalf("pool branch must not be pruned: %+v", report.PrunedBranches)
	}
	for _, poolWT := range []string{poolDetachedWT, poolBranchWT} {
		if _, err := os.Stat(poolWT); err != nil {
			t.Fatalf("pool slot %s must remain intact: %v", poolWT, err)
		}
	}
	poolSkipped := 0
	for _, s := range report.SkippedWorktrees {
		if s.Reason == "pool_slot" {
			poolSkipped++
		}
	}
	if poolSkipped != 2 {
		t.Fatalf("expected 2 pool_slot skipped worktrees, got %+v", report.SkippedWorktrees)
	}
}

func TestPruneStaleWorktreesProtectsAlignedPoolPrefixesAndDetachedCoordSlots(t *testing.T) {
	repo := initGCTestRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("web/node_modules/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitGC(t, repo, "add", ".gitignore")
	runGitGC(t, repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "ignore node_modules")

	wtRoot := filepath.Join(repo, ".worktrees")
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	// Regular merged worktree that should be pruned after MergedOlderThan.
	mergedWT := filepath.Join(wtRoot, "coord-vrn-1200-r1-merged")
	runGitGC(t, repo, "worktree", "add", "-b", "coord/vrn-1200-r1-merged", mergedWT, "main")

	// Real WorktreePool idle slot: coord-<slug> detached HEAD with preserved ignored web/node_modules.
	detachedPoolSlotWT := filepath.Join(wtRoot, "coord-vrn-1200-r2-agy-abc123")
	runGitGC(t, repo, "worktree", "add", "--detach", detachedPoolSlotWT, "main")
	nmFile := filepath.Join(detachedPoolSlotWT, "web", "node_modules", "pkg", "index.js")
	if err := os.MkdirAll(filepath.Dir(nmFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nmFile, []byte("module.exports = 1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Explicit pool prefixes across both coord and runner namespaces (dir and branch).
	runnerPoolDetachedWT := filepath.Join(wtRoot, "runner-pool-0")
	runnerPoolBranchWT := filepath.Join(wtRoot, "runner-pool-1")
	coordPoolBranchOnlyWT := filepath.Join(wtRoot, "coord-slot-branch")
	runGitGC(t, repo, "worktree", "add", "--detach", runnerPoolDetachedWT, "main")
	runGitGC(t, repo, "worktree", "add", "-b", "runner/pool-1", runnerPoolBranchWT, "main")
	runGitGC(t, repo, "worktree", "add", "-b", "coord/pool/slot-1", coordPoolBranchOnlyWT, "main")

	// Orphan merged pool branches must never be pruned, while regular orphan branches must be pruned.
	for _, br := range []string{"coord/pool/orphan", "runner/pool-orphan", "runner/pool/orphan", "runner/orphan-merged"} {
		runGitGC(t, repo, "branch", br, "main")
	}

	// Pass 1: after MergedOlderThan (15m) but before OlderThan (24h).
	// Regular merged worktree is pruned; detached WorktreePool slot and explicit pool slots stay protected.
	midReport, err := PruneStaleWorktrees(t.Context(), repo, StaleWorktreeGCOptions{
		TargetBranch:        "main",
		OlderThan:           DefaultStaleWorktreeMaxAge,
		MergedOlderThan:     DefaultMergedWorktreeMaxAge,
		Now:                 time.Now().Add(DefaultMergedWorktreeMaxAge + 5*time.Minute),
		ForceDirtyMerged:    true,
		PruneMergedBranches: true,
	})
	if err != nil {
		t.Fatalf("mid-window PruneStaleWorktrees failed: %v", err)
	}
	if len(midReport.Errors) != 0 {
		t.Fatalf("unexpected mid-window GC errors: %+v", midReport.Errors)
	}
	if len(midReport.PrunedWorktrees) != 1 || midReport.PrunedWorktrees[0].Path != mergedWT {
		t.Fatalf("mid-window expected only %s pruned, got %+v", mergedWT, midReport.PrunedWorktrees)
	}
	if !slices.Contains(midReport.PrunedBranches, "coord/vrn-1200-r1-merged") || !slices.Contains(midReport.PrunedBranches, "runner/orphan-merged") {
		t.Fatalf("mid-window expected regular merged branches pruned, got %+v", midReport.PrunedBranches)
	}
	for _, keptBranch := range []string{"coord/pool/orphan", "runner/pool-orphan", "runner/pool/orphan", "runner/pool-1", "coord/pool/slot-1"} {
		if slices.Contains(midReport.PrunedBranches, keptBranch) {
			t.Fatalf("pool branch %s must not be pruned: %+v", keptBranch, midReport.PrunedBranches)
		}
	}
	skipReasons := make(map[string]string, len(midReport.SkippedWorktrees))
	for _, s := range midReport.SkippedWorktrees {
		skipReasons[s.Path] = s.Reason
	}
	for _, protectedWT := range []string{detachedPoolSlotWT, runnerPoolDetachedWT, runnerPoolBranchWT, coordPoolBranchOnlyWT} {
		if _, err := os.Stat(protectedWT); err != nil {
			t.Fatalf("expected pool worktree %s preserved in mid-window: %v", protectedWT, err)
		}
		if skipReasons[protectedWT] != "pool_slot" {
			t.Fatalf("expected pool_slot reason for %s, got %q (all=%+v)", protectedWT, skipReasons[protectedWT], skipReasons)
		}
	}

	// Pass 2: after OlderThan (48h > 24h).
	// Abandoned detached coord-* slot is reclaimed (preventing post-crash leak),
	// while explicit pool worktrees and pool branches remain protected.
	staleReport, err := PruneStaleWorktrees(t.Context(), repo, StaleWorktreeGCOptions{
		TargetBranch:        "main",
		OlderThan:           DefaultStaleWorktreeMaxAge,
		MergedOlderThan:     DefaultMergedWorktreeMaxAge,
		Now:                 time.Now().Add(48 * time.Hour),
		ForceDirtyMerged:    true,
		PruneMergedBranches: true,
	})
	if err != nil {
		t.Fatalf("stale-window PruneStaleWorktrees failed: %v", err)
	}
	if len(staleReport.Errors) != 0 {
		t.Fatalf("unexpected stale-window GC errors: %+v", staleReport.Errors)
	}
	if len(staleReport.PrunedWorktrees) != 1 || staleReport.PrunedWorktrees[0].Path != detachedPoolSlotWT {
		t.Fatalf("stale-window expected abandoned detached slot %s pruned, got %+v", detachedPoolSlotWT, staleReport.PrunedWorktrees)
	}
	if _, err := os.Stat(detachedPoolSlotWT); !os.IsNotExist(err) {
		t.Fatalf("expected abandoned detached slot %s removed after OlderThan, err=%v", detachedPoolSlotWT, err)
	}
	for _, explicitPoolWT := range []string{runnerPoolDetachedWT, runnerPoolBranchWT, coordPoolBranchOnlyWT} {
		if _, err := os.Stat(explicitPoolWT); err != nil {
			t.Fatalf("explicit pool worktree %s must remain intact after OlderThan: %v", explicitPoolWT, err)
		}
	}
	branches := runGitGC(t, repo, "branch", "--list")
	for _, keptBranch := range []string{"coord/pool/orphan", "runner/pool-orphan", "runner/pool/orphan", "runner/pool-1", "coord/pool/slot-1"} {
		if !strings.Contains(branches, keptBranch) {
			t.Fatalf("expected pool branch %s preserved, got:\n%s", keptBranch, branches)
		}
	}
}
