package gitcheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// WorktreeEntry describes a Git worktree and its audit classification state.
type WorktreeEntry struct {
	Path           string    `json:"path"`
	Head           string    `json:"head,omitempty"`
	Branch         string    `json:"branch,omitempty"`
	Bare           bool      `json:"bare,omitempty"`
	Detached       bool      `json:"detached,omitempty"`
	Main           bool      `json:"main,omitempty"`
	Locked         bool      `json:"locked,omitempty"`
	LockReason     string    `json:"lock_reason,omitempty"`
	Prunable       bool      `json:"prunable,omitempty"`
	PrunableReason string    `json:"prunable_reason,omitempty"`
	Dirty          bool      `json:"dirty,omitempty"`
	Merged         bool      `json:"merged,omitempty"`
	MergeStatus    string    `json:"merge_status,omitempty"`
	RetentionLeft  string    `json:"retention_left,omitempty"`
	GitError       string    `json:"git_error,omitempty"`
	LastActivity   time.Time `json:"last_activity,omitempty"`
	Age            string    `json:"age,omitempty"`
	Reason         string    `json:"reason,omitempty"`
}

// WorktreeAuditResult holds the read-only classification of linked worktrees.
type WorktreeAuditResult struct {
	MainRoot       string          `json:"-"`
	TargetBranch   string          `json:"target_branch"`
	TargetHead     string          `json:"target_head"`
	StaleAfter     string          `json:"stale_after"`
	SafeToPrune    []WorktreeEntry `json:"safe_to_prune"`
	NeedsAttention []WorktreeEntry `json:"needs_attention"`
	Active         []WorktreeEntry `json:"active,omitempty"`
}

// WorktreePruneError records a non-fatal error while pruning a single worktree.
type WorktreePruneError struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

// WorktreePruneResult holds the audit classification and the outcome of safe pruning.
type WorktreePruneResult struct {
	TargetBranch   string               `json:"target_branch"`
	TargetHead     string               `json:"target_head"`
	StaleAfter     string               `json:"stale_after"`
	SafeToPrune    []WorktreeEntry      `json:"safe_to_prune"`
	NeedsAttention []WorktreeEntry      `json:"needs_attention"`
	Active         []WorktreeEntry      `json:"active,omitempty"`
	Pruned         []WorktreeEntry      `json:"pruned"`
	Errors         []WorktreePruneError `json:"errors"`
}

func gitDirRaw(ctx context.Context, dir string, args ...string) (string, error) {
	if dir == "" {
		return "", errors.New("не задан каталог Git")
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	fullArgs := append([]string{
		"-C", dir,
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "core.fsmonitor=false",
	}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"HOME=" + os.Getenv("HOME"),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
	}
	cmd.WaitDelay = 250 * time.Millisecond
	out, err := cmd.Output()
	return string(out), err
}

// ListWorktrees parses `git worktree list --porcelain -z` for the repository.
func (r Repository) ListWorktrees(ctx context.Context) ([]WorktreeEntry, error) {
	listing, err := gitDirRaw(ctx, r.Path, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, errors.New("не удалось получить список рабочих деревьев")
	}
	entries := []WorktreeEntry{}
	for record := range strings.SplitSeq(listing, "\x00\x00") {
		if record == "" {
			continue
		}
		fields := strings.Split(record, "\x00")
		if len(fields) == 0 || !strings.HasPrefix(fields[0], "worktree ") {
			continue
		}
		entry := WorktreeEntry{
			Path: strings.TrimPrefix(fields[0], "worktree "),
			Main: len(entries) == 0,
		}
		for _, field := range fields[1:] {
			switch {
			case field == "":
				continue
			case strings.HasPrefix(field, "HEAD "):
				entry.Head = strings.TrimPrefix(field, "HEAD ")
			case strings.HasPrefix(field, "branch "):
				ref := strings.TrimPrefix(field, "branch ")
				entry.Branch = strings.TrimPrefix(ref, "refs/heads/")
			case field == "bare":
				entry.Bare = true
			case field == "detached":
				entry.Detached = true
			case field == "locked":
				entry.Locked = true
			case strings.HasPrefix(field, "locked "):
				entry.Locked = true
				entry.LockReason = strings.TrimPrefix(field, "locked ")
			case field == "prunable":
				entry.Prunable = true
			case strings.HasPrefix(field, "prunable "):
				entry.Prunable = true
				entry.PrunableReason = strings.TrimPrefix(field, "prunable ")
			}
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func worktreeStatusDirty(ctx context.Context, dir string) (bool, error) {
	keys, err := gitDirRaw(ctx, dir, "config", "--name-only", "--null", "--list")
	if err != nil {
		return false, err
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
	out, err := gitDirRaw(ctx, dir, args...)
	if err != nil {
		return false, err
	}
	return strings.TrimRight(out, "\x00") != "", nil
}

func worktreeHead(ctx context.Context, dir string) (string, error) {
	out, err := gitDirRaw(ctx, dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(out)
	if !shaPattern.MatchString(sha) {
		return "", errors.New("некорректный SHA HEAD")
	}
	return sha, nil
}

func (r Repository) isCommitAncestor(ctx context.Context, ancestor, descendant string) (bool, error) {
	if !shaPattern.MatchString(ancestor) || !shaPattern.MatchString(descendant) {
		return false, errors.New("некорректный SHA коммита")
	}
	return r.isAncestor(ctx, ancestor, descendant)
}

func worktreeLastActivity(ctx context.Context, wt WorktreeEntry) (time.Time, error) {
	var latest time.Time
	consider := func(t time.Time) {
		if t.After(latest) {
			latest = t
		}
	}
	if wt.Head != "" && shaPattern.MatchString(wt.Head) {
		if out, err := gitDirRaw(ctx, wt.Path, "show", "-s", "--format=%ct", wt.Head); err == nil {
			if sec, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64); err == nil && sec > 0 {
				consider(time.Unix(sec, 0).UTC())
			}
		}
	}
	if info, err := os.Stat(wt.Path); err == nil {
		consider(info.ModTime().UTC())
	}
	if info, err := os.Stat(filepath.Join(wt.Path, ".git")); err == nil {
		consider(info.ModTime().UTC())
	}
	if gitDirOut, err := gitDirRaw(ctx, wt.Path, "rev-parse", "--path-format=absolute", "--git-dir"); err == nil {
		gitDir := strings.TrimSpace(gitDirOut)
		for _, name := range []string{"HEAD", "index"} {
			if info, err := os.Stat(filepath.Join(gitDir, name)); err == nil {
				consider(info.ModTime().UTC())
			}
		}
	}
	if latest.IsZero() {
		return time.Time{}, errors.New("не удалось определить время последней активности worktree")
	}
	return latest, nil
}

func canonicalPath(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err == nil {
		p = abs
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(p)
}

func isSameOrSubpath(path, dir string) bool {
	if path == "" || dir == "" {
		return false
	}
	if path == dir {
		return true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(dir, sep) {
		dir += sep
	}
	return strings.HasPrefix(path, dir)
}

func normalizeProtectedPaths(sets ...map[string]bool) map[string]bool {
	var out map[string]bool
	for _, set := range sets {
		for p, active := range set {
			if !active || strings.TrimSpace(p) == "" {
				continue
			}
			if out == nil {
				out = make(map[string]bool)
			}
			out[canonicalPath(p)] = true
		}
	}
	return out
}

func isProtectedWorktreePath(wtCanon string, protected map[string]bool) bool {
	if wtCanon == "" || len(protected) == 0 {
		return false
	}
	for p := range protected {
		if isSameOrSubpath(p, wtCanon) {
			return true
		}
	}
	return false
}

// ClassifyStaleWorktrees inspects linked worktrees and splits them into SafeToPrune and NeedsAttention.
// It is strictly read-only and fail-closed: any Git inspection error places a worktree in NeedsAttention,
// and any path in protected (canonical active work_run paths) is never placed in SafeToPrune.
func (r Repository) ClassifyStaleWorktrees(ctx context.Context, staleAfter time.Duration, protected ...map[string]bool) (WorktreeAuditResult, error) {
	cwd, _ := os.Getwd()
	res, err := r.classifyStaleWorktrees(ctx, staleAfter, time.Now(), cwd, normalizeProtectedPaths(protected...))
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

func (wt *WorktreeEntry) inspectMerge(ctx context.Context, repo Repository, targetHead string) error {
	merged, err := repo.isCommitAncestor(ctx, wt.Head, targetHead)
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

func (r Repository) classifyStaleWorktrees(ctx context.Context, staleAfter time.Duration, now time.Time, cwd string, protected map[string]bool) (WorktreeAuditResult, error) {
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

	entries, err := r.ListWorktrees(ctx)
	if err != nil {
		return res, err
	}

	if len(entries) > 0 {
		res.MainRoot = entries[0].Path
	}
	cwdCanon := canonicalPath(cwd)

	for _, wt := range entries {
		// Never include main worktree, bare worktree, or the target branch checkout.
		if wt.Main || wt.Bare || wt.Branch == r.Branch {
			continue
		}

		wt = r.classifyWorktree(ctx, wt, targetHead, cwdCanon, staleAfter, now, protected)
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

func (r Repository) classifyWorktree(ctx context.Context, wt WorktreeEntry, targetHead, cwd string, staleAfter time.Duration, now time.Time, protected map[string]bool) WorktreeEntry {
	wt.MergeStatus = "unknown"
	wtCanon := canonicalPath(wt.Path)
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
func (r Repository) PruneSafeWorktrees(ctx context.Context, staleAfter time.Duration, protected ...map[string]bool) (WorktreePruneResult, error) {
	cwd, _ := os.Getwd()
	return r.pruneSafeWorktrees(ctx, staleAfter, time.Now(), cwd, normalizeProtectedPaths(protected...))
}

func (r Repository) pruneSafeWorktrees(ctx context.Context, staleAfter time.Duration, now time.Time, cwd string, protected map[string]bool) (WorktreePruneResult, error) {
	audit, err := r.classifyStaleWorktrees(ctx, staleAfter, now, cwd, protected)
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

	cwdCanon := canonicalPath(cwd)
	ranWorktreePrune := false
	var worktreePruneErr error

	for _, wt := range audit.SafeToPrune {
		wtCanon := canonicalPath(wt.Path)
		if isProtectedWorktreePath(wtCanon, protected) {
			res.Errors = append(res.Errors, WorktreePruneError{
				Path:  wt.Path,
				Error: "отказ от удаления защищённого worktree активного запуска",
			})
			continue
		}
		if wt.Prunable || wt.Reason == "missing_dir" {
			if !ranWorktreePrune {
				_, worktreePruneErr = gitDirRaw(ctx, r.Path, "worktree", "prune")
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
				_, _ = gitDirRaw(ctx, r.Path, "branch", "-d", "--", wt.Branch)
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
		merged, err := r.isCommitAncestor(ctx, curHead, audit.TargetHead)
		if err != nil || !merged {
			res.Errors = append(res.Errors, WorktreePruneError{
				Path:  wt.Path,
				Error: "коммит HEAD не входит в целевую ветку",
			})
			continue
		}

		// Strictly without --force.
		if _, err := gitDirRaw(ctx, r.Path, "worktree", "remove", "--", wt.Path); err != nil {
			res.Errors = append(res.Errors, WorktreePruneError{
				Path:  wt.Path,
				Error: fmt.Sprintf("не удалось удалить worktree: %v", err),
			})
			continue
		}
		res.Pruned = append(res.Pruned, wt)

		// Optionally delete the merged branch safely with -d (never -D).
		if wt.Branch != "" && wt.Branch != r.Branch && !wt.Detached {
			_, _ = gitDirRaw(ctx, r.Path, "branch", "-d", "--", wt.Branch)
		}
	}

	return res, nil
}
