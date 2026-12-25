package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"vernier/internal/gitcheck/gitcmd"
)

// DefaultStaleWorktreeMaxAge is the minimum age before abandoned managed worktrees become GC candidates.
const DefaultStaleWorktreeMaxAge = 24 * time.Hour

// DefaultMergedWorktreeMaxAge is the minimal retention window before merged managed worktrees become GC candidates.
const DefaultMergedWorktreeMaxAge = 15 * time.Minute

// StaleWorktreeGCOptions configures server-side background garbage collection
// of stale coord-*/runner-* worktrees and merged coord/*/runner/* branches.
// Explicit pool slots (coord-pool-*/runner-pool-* and coord/pool*/runner/pool*)
// are always protected; detached coord-* slots from WorktreePool use OlderThan
// rather than MergedOlderThan retention.
type StaleWorktreeGCOptions struct {
	TargetBranch        string
	OlderThan           time.Duration
	MergedOlderThan     time.Duration
	Now                 time.Time
	ProtectedRoots      map[string]bool
	ForceDirtyMerged    bool
	PruneMergedBranches bool
	DryRun              bool
}

// StaleWorktreeGCReport summarizes pruned, skipped, and failed items during GC.
type StaleWorktreeGCReport struct {
	TargetBranch     string               `json:"target_branch"`
	TargetHead       string               `json:"target_head"`
	PrunedWorktrees  []WorktreeEntry      `json:"pruned_worktrees"`
	PrunedBranches   []string             `json:"pruned_branches"`
	SkippedWorktrees []WorktreeEntry      `json:"skipped_worktrees"`
	Errors           []WorktreePruneError `json:"errors,omitempty"`
}

// PruneStaleWorktrees safely garbage-collects old coord-*/runner-* worktrees that are
// merged into the target branch and outside ProtectedRoots, plus optional merged ephemeral branches.
func PruneStaleWorktrees(ctx context.Context, repoRoot string, opts StaleWorktreeGCOptions) (StaleWorktreeGCReport, error) {
	if strings.TrimSpace(repoRoot) == "" {
		return StaleWorktreeGCReport{}, errors.New("не указан каталог репозитория")
	}
	targetBranch, err := resolveGCTargetBranch(ctx, repoRoot, opts.TargetBranch)
	if err != nil {
		return StaleWorktreeGCReport{}, err
	}
	r := gitcmd.Repo{Path: repoRoot, Branch: targetBranch}
	targetHead, err := r.Head(ctx, targetBranch)
	if err != nil {
		return StaleWorktreeGCReport{}, err
	}
	olderThan := opts.OlderThan
	if olderThan <= 0 {
		olderThan = DefaultStaleWorktreeMaxAge
	}
	mergedOlderThan := olderThan
	if opts.MergedOlderThan > 0 && opts.MergedOlderThan < mergedOlderThan {
		mergedOlderThan = opts.MergedOlderThan
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	protected := normalizeProtectedPaths(opts.ProtectedRoots)
	cwd, _ := os.Getwd()
	cwdCanon := CanonicalPath(cwd)

	entries, err := ListWorktrees(ctx, r)
	if err != nil {
		return StaleWorktreeGCReport{}, err
	}
	report := StaleWorktreeGCReport{
		TargetBranch:     targetBranch,
		TargetHead:       targetHead,
		PrunedWorktrees:  []WorktreeEntry{},
		PrunedBranches:   []string{},
		SkippedWorktrees: []WorktreeEntry{},
	}

	prunedBranches := map[string]bool{}
	ranMetadataPrune := false
	var metadataPruneErr error

	for _, wt := range entries {
		if wt.Main || wt.Bare || wt.Branch == targetBranch {
			continue
		}
		candidate, eligible, needsForce := evaluateGCWorktree(ctx, r, wt, targetHead, cwdCanon, olderThan, mergedOlderThan, now, protected, opts.ForceDirtyMerged)
		if !eligible {
			report.SkippedWorktrees = append(report.SkippedWorktrees, candidate)
			continue
		}
		if opts.DryRun {
			report.PrunedWorktrees = append(report.PrunedWorktrees, candidate)
			continue
		}
		if err := removeGCWorktree(ctx, r, candidate, targetHead, needsForce, &ranMetadataPrune, &metadataPruneErr); err != nil {
			report.Errors = append(report.Errors, WorktreePruneError{Path: candidate.Path, Error: err.Error()})
			continue
		}
		report.PrunedWorktrees = append(report.PrunedWorktrees, candidate)
		if candidate.Branch != "" && !candidate.Detached && isManagedEphemeralBranch(candidate.Branch) && candidate.Branch != targetBranch {
			if _, delErr := gitcmd.DirRaw(ctx, r.Path, "branch", "-d", "--", candidate.Branch); delErr == nil {
				report.PrunedBranches = append(report.PrunedBranches, candidate.Branch)
				prunedBranches[candidate.Branch] = true
			}
		}
	}

	if opts.PruneMergedBranches {
		pruneMergedEphemeralBranches(ctx, r, targetBranch, targetHead, mergedOlderThan, now, opts.DryRun, prunedBranches, &report)
	}
	return report, nil
}

func resolveGCTargetBranch(ctx context.Context, repoRoot, explicit string) (string, error) {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed, nil
	}
	out, err := gitcmd.DirRaw(ctx, repoRoot, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return "", errors.New("не удалось определить целевую ветку репозитория")
	}
	branch := strings.TrimSpace(out)
	if branch == "" {
		return "", errors.New("пустое имя целевой ветки репозитория")
	}
	return branch, nil
}

var (
	ephemeralWorktreePrefixes = []string{"coord-", "runner-"}
	ephemeralBranchPrefixes   = []string{"coord/", "runner/"}
	poolWorktreePrefixes      = []string{"coord-pool-", "runner-pool-"}
	poolBranchPrefixes        = []string{"coord/pool-", "coord/pool/", "runner/pool-", "runner/pool/"}
)

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

func isPoolBranch(branch string) bool {
	return hasAnyPrefix(branch, poolBranchPrefixes)
}

func isPoolWorktree(wt WorktreeEntry) bool {
	base := filepath.Base(filepath.Clean(wt.Path))
	return hasAnyPrefix(base, poolWorktreePrefixes) || isPoolBranch(wt.Branch)
}

// isDetachedCoordPoolSlot matches idle WorktreePool slots: WorktreePool.Release
// keeps the original coord-<slug> directory and detaches HEAD after deleting
// its ephemeral coord/* branch.
func isDetachedCoordPoolSlot(wt WorktreeEntry) bool {
	if isPoolWorktree(wt) || !wt.Detached || wt.Branch != "" {
		return false
	}
	base := filepath.Base(filepath.Clean(wt.Path))
	return strings.HasPrefix(base, "coord-")
}

func isManagedEphemeralWorktree(wt WorktreeEntry) bool {
	if isPoolWorktree(wt) {
		return false
	}
	base := filepath.Base(filepath.Clean(wt.Path))
	if !hasAnyPrefix(base, ephemeralWorktreePrefixes) {
		return false
	}
	return wt.Branch == "" || wt.Detached || isManagedEphemeralBranch(wt.Branch)
}

func isManagedEphemeralBranch(branch string) bool {
	if isPoolBranch(branch) {
		return false
	}
	return hasAnyPrefix(branch, ephemeralBranchPrefixes)
}

func evaluateGCWorktree(
	ctx context.Context,
	r gitcmd.Repo,
	wt WorktreeEntry,
	targetHead, cwdCanon string,
	olderThan, mergedOlderThan time.Duration,
	now time.Time,
	protected map[string]bool,
	forceDirtyMerged bool,
) (WorktreeEntry, bool, bool) {
	wt.MergeStatus = "unknown"
	if isPoolWorktree(wt) {
		wt.Reason = "pool_slot"
		return wt, false, false
	}
	if !isManagedEphemeralWorktree(wt) {
		wt.Reason = "unmanaged"
		return wt, false, false
	}
	if wt.Locked {
		wt.Reason = "locked"
		return wt, false, false
	}
	wtCanon := CanonicalPath(wt.Path)
	if isProtectedWorktreePath(wtCanon, protected) {
		wt.Reason = "protected"
		return wt, false, false
	}
	if cwdCanon != "" && isSameOrSubpath(cwdCanon, wtCanon) {
		wt.Reason = "current_dir"
		return wt, false, false
	}

	_, statErr := os.Stat(wt.Path)
	if wt.Prunable || errors.Is(statErr, os.ErrNotExist) {
		wt.Prunable = true
		if wt.Head != "" {
			_ = wt.inspectMerge(ctx, r, targetHead)
		}
		wt.Reason = "missing_dir"
		return wt, true, false
	}
	if statErr != nil {
		wt.GitError = "не удалось проверить каталог worktree"
		wt.Reason = "git_error"
		return wt, false, false
	}

	if err := wt.inspectMerge(ctx, r, targetHead); err != nil {
		wt.Reason = "git_error"
		return wt, false, false
	}
	if !wt.Merged {
		wt.Reason = "unmerged"
		return wt, false, false
	}

	ts, tsErr := worktreeLastActivity(ctx, wt)
	if tsErr != nil {
		wt.GitError = "не удалось определить время последней активности worktree"
		wt.Reason = "git_error"
		return wt, false, false
	}
	wt.LastActivity = ts
	wt.Age = max(now.Sub(ts), 0).Truncate(time.Second).String()
	if isDetachedCoordPoolSlot(wt) {
		if now.Sub(ts) < olderThan {
			wt.Reason = "pool_slot"
			return wt, false, false
		}
	} else if now.Sub(ts) < mergedOlderThan {
		wt.Reason = "too_recent"
		return wt, false, false
	}

	trackedDirty, untrackedDirty, err := worktreeDirtyState(ctx, wt.Path)
	if err != nil {
		wt.GitError = "не удалось получить состояние файлов worktree"
		wt.Reason = "git_error"
		return wt, false, false
	}
	wt.Dirty = trackedDirty || untrackedDirty
	if trackedDirty {
		wt.Reason = "dirty_tracked"
		return wt, false, false
	}
	if untrackedDirty {
		if !forceDirtyMerged {
			wt.Reason = "dirty"
			return wt, false, false
		}
		wt.Reason = "merged_untracked_gc"
		return wt, true, true
	}
	wt.Reason = "merged_clean_gc"
	return wt, true, forceDirtyMerged
}

func worktreeDirtyState(ctx context.Context, dir string) (hasTrackedChanges bool, hasUntracked bool, err error) {
	keys, err := gitcmd.DirRaw(ctx, dir, "config", "--name-only", "--null", "--list")
	if err != nil {
		return false, false, err
	}
	var args []string
	for key := range strings.SplitSeq(keys, "\x00") {
		if strings.HasPrefix(key, "filter.") && (strings.HasSuffix(key, ".clean") || strings.HasSuffix(key, ".process")) {
			args = append(args, "-c", key+"=")
		}
	}
	args = append(args,
		"status", "--porcelain=v2", "-z",
		"--no-renames", "--untracked-files=normal", "--ignore-submodules=dirty",
	)
	out, err := gitcmd.DirRaw(ctx, dir, args...)
	if err != nil {
		return false, false, err
	}
	for entry := range strings.SplitSeq(out, "\x00") {
		if entry == "" {
			continue
		}
		switch {
		case strings.HasPrefix(entry, "? "), strings.HasPrefix(entry, "! "):
			hasUntracked = true
		default:
			hasTrackedChanges = true
		}
	}
	return hasTrackedChanges, hasUntracked, nil
}

func removeGCWorktree(
	ctx context.Context,
	r gitcmd.Repo,
	wt WorktreeEntry,
	targetHead string,
	allowForce bool,
	ranMetadataPrune *bool,
	metadataPruneErr *error,
) error {
	if wt.Prunable || wt.Reason == "missing_dir" {
		if !*ranMetadataPrune {
			_, *metadataPruneErr = gitcmd.DirRaw(ctx, r.Path, "worktree", "prune")
			*ranMetadataPrune = true
		}
		if *metadataPruneErr != nil {
			return fmt.Errorf("не удалось выполнить git worktree prune: %w", *metadataPruneErr)
		}
		return nil
	}

	curHead, err := worktreeHead(ctx, wt.Path)
	if err != nil {
		return fmt.Errorf("не удалось повторно проверить HEAD перед удалением: %w", err)
	}
	merged, err := isCommitAncestor(ctx, r, curHead, targetHead)
	if err != nil || !merged {
		return errors.New("коммит HEAD не входит в целевую ветку")
	}
	trackedDirty, untrackedDirty, err := worktreeDirtyState(ctx, wt.Path)
	if err != nil {
		return fmt.Errorf("не удалось повторно проверить состояние перед удалением: %w", err)
	}
	if trackedDirty {
		return errors.New("в рабочем дереве появились незафиксированные изменения отслеживаемых файлов")
	}
	if untrackedDirty && !allowForce {
		return errors.New("рабочее дерево содержит неотслеживаемые файлы перед удалением")
	}

	if !untrackedDirty {
		if _, err := gitcmd.DirRaw(ctx, r.Path, "worktree", "remove", "--", wt.Path); err == nil {
			return nil
		} else if !allowForce {
			return fmt.Errorf("не удалось удалить worktree: %w", err)
		}
	}
	if _, err := gitcmd.DirRaw(ctx, r.Path, "worktree", "remove", "--force", "--", wt.Path); err != nil {
		return fmt.Errorf("не удалось принудительно удалить слитый worktree: %w", err)
	}
	return nil
}

func pruneMergedEphemeralBranches(
	ctx context.Context,
	r gitcmd.Repo,
	targetBranch, targetHead string,
	olderThan time.Duration,
	now time.Time,
	dryRun bool,
	alreadyPruned map[string]bool,
	report *StaleWorktreeGCReport,
) {
	activeBranches := map[string]bool{targetBranch: true}
	if entries, err := ListWorktrees(ctx, r); err == nil {
		for _, wt := range entries {
			if wt.Branch != "" {
				activeBranches[wt.Branch] = true
			}
		}
	}
	out, err := gitcmd.DirRaw(
		ctx, r.Path,
		"for-each-ref",
		"--format=%(refname:short)\t%(committerdate:unix)",
		"--merged="+targetHead,
		"refs/heads/coord",
		"refs/heads/runner",
	)
	if err != nil {
		return
	}
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		branch, rawUnix, _ := strings.Cut(line, "\t")
		branch = strings.TrimSpace(branch)
		if branch == "" || activeBranches[branch] || alreadyPruned[branch] || !isManagedEphemeralBranch(branch) {
			continue
		}
		if sec, parseErr := strconv.ParseInt(strings.TrimSpace(rawUnix), 10, 64); parseErr == nil && sec > 0 {
			if now.Sub(time.Unix(sec, 0).UTC()) < olderThan {
				continue
			}
		}
		if !dryRun {
			if _, delErr := gitcmd.DirRaw(ctx, r.Path, "branch", "-d", "--", branch); delErr != nil {
				continue
			}
		}
		alreadyPruned[branch] = true
		report.PrunedBranches = append(report.PrunedBranches, branch)
	}
}
