package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"vernier/internal/gitcheck/gitcmd"
)

// ClassifyStaleWorktrees inspects linked worktrees and splits them into SafeToPrune and NeedsAttention.
// It is strictly read-only and fail-closed: any Git inspection error places a worktree in NeedsAttention,
// and any path in protected (canonical active work_run paths) is never placed in SafeToPrune.
func ClassifyStaleWorktrees(ctx context.Context, r gitcmd.Repo, staleAfter time.Duration, protected ...map[string]bool) (WorktreeAuditResult, error) {
	cwd, _ := os.Getwd()
	res, err := ClassifyStaleWorktreesAt(ctx, r, staleAfter, time.Now(), cwd, normalizeProtectedPaths(protected...))
	if err != nil {
		return res, err
	}
	// Locked worktrees already have a reason to keep them. The Git audit can
	// still verify the ancestry of their recorded HEAD without inspecting files.
	for i := range res.NeedsAttention {
		wt := &res.NeedsAttention[i]
		if wt.Locked {
			_ = wt.inspectMerge(ctx, r, res.TargetHead)
		}
	}
	return res, nil
}

func (wt *WorktreeEntry) inspectMerge(ctx context.Context, repo gitcmd.Repo, targetHead string) error {
	merged, err := isCommitAncestor(ctx, repo, wt.Head, targetHead)
	if err != nil {
		wt.MergeStatus = "unknown"
		wt.GitError = "не удалось проверить включение HEAD worktree в целевую ветку"
		return err
	}
	wt.Merged = merged
	wt.MergeStatus = "unmerged"
	if merged {
		wt.MergeStatus = "merged"
	}
	return nil
}

func ClassifyStaleWorktreesAt(ctx context.Context, r gitcmd.Repo, staleAfter time.Duration, now time.Time, cwd string, protected map[string]bool) (WorktreeAuditResult, error) {
	res := WorktreeAuditResult{
		TargetBranch:   r.Branch,
		StaleAfter:     staleAfter.String(),
		SafeToPrune:    []WorktreeEntry{},
		NeedsAttention: []WorktreeEntry{},
		Active:         []WorktreeEntry{},
	}
	targetHead, err := r.Head(ctx, r.Branch)
	if err != nil {
		return res, err
	}
	res.TargetHead = targetHead

	entries, err := ListWorktrees(ctx, r)
	if err != nil {
		return res, err
	}

	if len(entries) > 0 {
		res.MainRoot = entries[0].Path
	}
	cwdCanon := CanonicalPath(cwd)

	for _, wt := range entries {
		// Never include main worktree, bare worktree, or the target branch checkout.
		if wt.Main || wt.Bare || wt.Branch == r.Branch {
			continue
		}

		wt = classifyWorktree(ctx, r, wt, targetHead, cwdCanon, staleAfter, now, protected)
		switch wt.Reason {
		case "missing_dir", "merged_clean":
			res.SafeToPrune = append(res.SafeToPrune, wt)
		case "current_dir", "active", "active_run":
			res.Active = append(res.Active, wt)
		default:
			res.NeedsAttention = append(res.NeedsAttention, wt)
		}
	}
	return res, nil
}

func classifyWorktree(ctx context.Context, r gitcmd.Repo, wt WorktreeEntry, targetHead, cwd string, staleAfter time.Duration, now time.Time, protected map[string]bool) WorktreeEntry {
	wt.MergeStatus = "unknown"
	wtCanon := CanonicalPath(wt.Path)
	if wt.Locked {
		wt.Reason = "locked"
		return wt
	}

	// Missing worktree records are eligible for Git's metadata cleanup unless protected.
	_, statErr := os.Stat(wt.Path)
	if wt.Prunable || errors.Is(statErr, os.ErrNotExist) {
		wt.Prunable = true
		if wt.Head != "" {
			_ = wt.inspectMerge(ctx, r, targetHead)
		}
		if isProtectedWorktreePath(wtCanon, protected) {
			wt.Reason = "active_run"
			return wt
		}
		wt.Reason = "missing_dir"
		return wt
	}
	if statErr != nil {
		wt.GitError = "не удалось проверить каталог worktree"
		wt.Reason = "git_error"
		return wt
	}

	dirty, err := worktreeStatusDirty(ctx, wt.Path)
	if err != nil {
		wt.GitError = "не удалось получить состояние файлов worktree"
		wt.Reason = "git_error"
		return wt
	}
	wt.Dirty = dirty
	if err := wt.inspectMerge(ctx, r, targetHead); err != nil {
		wt.Reason = "git_error"
		return wt
	}

	ts, tsErr := worktreeLastActivity(ctx, wt)
	if tsErr == nil {
		wt.LastActivity = ts
		wt.Age = max(now.Sub(ts), 0).Truncate(time.Second).String()
	}

	switch {
	case wt.Dirty && !wt.Merged:
		wt.Reason = "dirty,unmerged"
	case wt.Dirty:
		wt.Reason = "dirty"
	case !wt.Merged:
		wt.Reason = "unmerged"
	case isSameOrSubpath(cwd, wtCanon):
		wt.Reason = "current_dir"
	case isProtectedWorktreePath(wtCanon, protected):
		wt.Reason = "active_run"
	case staleAfter > 0 && wt.LastActivity.IsZero():
		wt.GitError = "не удалось определить время последней активности worktree"
		wt.Reason = "git_error"
	default:
		wt.Reason = "merged_clean"
		if left := wt.LastActivity.Add(staleAfter).Sub(now); staleAfter > 0 && left > 0 {
			wt.RetentionLeft = max(time.Second, left.Truncate(time.Second)).String()
			wt.Reason = "active"
		}
	}
	return wt
}

// PruneSafeWorktrees classifies worktrees and safely removes ONLY those in SafeToPrune.
// It never uses --force for worktree removal, never uses -D for branch deletion,
// and never removes any path listed in protected.
func PruneSafeWorktrees(ctx context.Context, r gitcmd.Repo, staleAfter time.Duration, protected ...map[string]bool) (WorktreePruneResult, error) {
	cwd, _ := os.Getwd()
	return PruneSafeWorktreesAt(ctx, r, staleAfter, time.Now(), cwd, normalizeProtectedPaths(protected...))
}

func PruneSafeWorktreesAt(ctx context.Context, r gitcmd.Repo, staleAfter time.Duration, now time.Time, cwd string, protected map[string]bool) (WorktreePruneResult, error) {
	audit, err := ClassifyStaleWorktreesAt(ctx, r, staleAfter, now, cwd, protected)
	if err != nil {
		return WorktreePruneResult{}, err
	}
	res := WorktreePruneResult{
		TargetBranch:   audit.TargetBranch,
		TargetHead:     audit.TargetHead,
		StaleAfter:     audit.StaleAfter,
		SafeToPrune:    audit.SafeToPrune,
		NeedsAttention: audit.NeedsAttention,
		Active:         audit.Active,
		Pruned:         []WorktreeEntry{},
		Errors:         []WorktreePruneError{},
	}

	cwdCanon := CanonicalPath(cwd)
	ranWorktreePrune := false
	var worktreePruneErr error

	for _, wt := range audit.SafeToPrune {
		wtCanon := CanonicalPath(wt.Path)
		if isProtectedWorktreePath(wtCanon, protected) {
			res.Errors = append(res.Errors, WorktreePruneError{
				Path:  wt.Path,
				Error: "отказ от удаления защищённого worktree активного запуска",
			})
			continue
		}
		if wt.Prunable || wt.Reason == "missing_dir" {
			if !ranWorktreePrune {
				_, worktreePruneErr = gitcmd.DirRaw(ctx, r.Path, "worktree", "prune")
				ranWorktreePrune = true
			}
			if worktreePruneErr != nil {
				res.Errors = append(res.Errors, WorktreePruneError{
					Path:  wt.Path,
					Error: fmt.Sprintf("не удалось выполнить git worktree prune: %v", worktreePruneErr),
				})
				continue
			}
			res.Pruned = append(res.Pruned, wt)
			if wt.Branch != "" && wt.Branch != r.Branch && !wt.Detached && wt.Merged {
				_, _ = gitcmd.DirRaw(ctx, r.Path, "branch", "-d", "--", wt.Branch)
			}
			continue
		}

		// Re-check caller cwd, cleanliness, and merge inclusion immediately before removal.
		if cwdCanon != "" && isSameOrSubpath(cwdCanon, wtCanon) {
			res.Errors = append(res.Errors, WorktreePruneError{
				Path:  wt.Path,
				Error: "отказ от удаления текущего рабочего каталога",
			})
			continue
		}
		dirty, err := worktreeStatusDirty(ctx, wt.Path)
		if err != nil || dirty {
			msg := "рабочее дерево изменилось перед удалением"
			if err != nil {
				msg = fmt.Sprintf("не удалось повторно проверить состояние перед удалением: %v", err)
			}
			res.Errors = append(res.Errors, WorktreePruneError{Path: wt.Path, Error: msg})
			continue
		}
		curHead, err := worktreeHead(ctx, wt.Path)
		if err != nil {
			res.Errors = append(res.Errors, WorktreePruneError{
				Path:  wt.Path,
				Error: fmt.Sprintf("не удалось повторно проверить HEAD перед удалением: %v", err),
			})
			continue
		}
		merged, err := isCommitAncestor(ctx, r, curHead, audit.TargetHead)
		if err != nil || !merged {
			res.Errors = append(res.Errors, WorktreePruneError{
				Path:  wt.Path,
				Error: "коммит HEAD не входит в целевую ветку",
			})
			continue
		}

		// Strictly without --force.
		if _, err := gitcmd.DirRaw(ctx, r.Path, "worktree", "remove", "--", wt.Path); err != nil {
			res.Errors = append(res.Errors, WorktreePruneError{
				Path:  wt.Path,
				Error: fmt.Sprintf("не удалось удалить worktree: %v", err),
			})
			continue
		}
		res.Pruned = append(res.Pruned, wt)

		// Optionally delete the merged branch safely with -d (never -D).
		if wt.Branch != "" && wt.Branch != r.Branch && !wt.Detached {
			_, _ = gitcmd.DirRaw(ctx, r.Path, "branch", "-d", "--", wt.Branch)
		}
	}

	return res, nil
}
