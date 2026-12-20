package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"vernier/internal/gitcheck/gitcmd"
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

// ListWorktrees parses `git worktree list --porcelain -z` for the repository.
func ListWorktrees(ctx context.Context, r gitcmd.Repo) ([]WorktreeEntry, error) {
	listing, err := gitcmd.DirRaw(ctx, r.Path, "worktree", "list", "--porcelain", "-z")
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
	keys, err := gitcmd.DirRaw(ctx, dir, "config", "--name-only", "--null", "--list")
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
	out, err := gitcmd.DirRaw(ctx, dir, args...)
	if err != nil {
		return false, err
	}
	return strings.TrimRight(out, "\x00") != "", nil
}

func worktreeHead(ctx context.Context, dir string) (string, error) {
	out, err := gitcmd.DirRaw(ctx, dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(out)
	if !gitcmd.SHAPattern.MatchString(sha) {
		return "", errors.New("некорректный SHA HEAD")
	}
	return sha, nil
}

func isCommitAncestor(ctx context.Context, r gitcmd.Repo, ancestor, descendant string) (bool, error) {
	if !gitcmd.SHAPattern.MatchString(ancestor) || !gitcmd.SHAPattern.MatchString(descendant) {
		return false, errors.New("некорректный SHA коммита")
	}
	return r.IsAncestor(ctx, ancestor, descendant)
}

func worktreeLastActivity(ctx context.Context, wt WorktreeEntry) (time.Time, error) {
	var latest time.Time
	consider := func(t time.Time) {
		if t.After(latest) {
			latest = t
		}
	}
	if wt.Head != "" && gitcmd.SHAPattern.MatchString(wt.Head) {
		if out, err := gitcmd.DirRaw(ctx, wt.Path, "show", "-s", "--format=%ct", wt.Head); err == nil {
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
	if gitDirOut, err := gitcmd.DirRaw(ctx, wt.Path, "rev-parse", "--path-format=absolute", "--git-dir"); err == nil {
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

func CanonicalPath(p string) string {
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
			out[CanonicalPath(p)] = true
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
