package merge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"vernier/internal/gitcheck/gitcmd"
)

// A synchronization commit can connect two exact heads without changing the reviewed tree.
func (r Engine) sameReviewedTree(ctx context.Context, accepted, target, tip string) bool {
	if !gitcmd.SHAPattern.MatchString(accepted) || !gitcmd.SHAPattern.MatchString(target) || !gitcmd.SHAPattern.MatchString(tip) || accepted == target {
		return false
	}
	parents, err := r.Run(ctx, "rev-list", "--parents", "-1", tip, "--")
	if err != nil || parents != tip+" "+accepted+" "+target {
		return false
	}
	tree, err := r.Run(ctx, "rev-parse", "--verify", accepted+"^{tree}")
	if err != nil || !gitcmd.SHAPattern.MatchString(tree) {
		return false
	}
	actual, err := r.Run(ctx, "rev-parse", "--verify", tip+"^{tree}")
	if err != nil || actual != tree {
		return false
	}
	// A sync must not undo changes made only on the target branch.
	base, err := r.Run(ctx, "merge-base", "--all", accepted, target)
	if err != nil || !gitcmd.SHAPattern.MatchString(base) {
		return false
	}
	paths := func(head string) ([]string, error) {
		data, err := r.Command(ctx, "diff-tree", "--no-commit-id", "--no-renames", "--name-only", "--no-ext-diff", "--no-textconv", "-r", "-z", base, head, "--").Output()
		return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00"), err
	}
	incoming, err := paths(accepted)
	if err != nil {
		return false
	}
	reviewed := make(map[string]bool, len(incoming))
	for _, path := range incoming {
		reviewed[path] = true
	}
	existing, err := paths(target)
	if err != nil {
		return false
	}
	for _, path := range existing {
		if path != "" && !reviewed[path] {
			return false
		}
	}
	return true
}

func (p Integration) sourceTip() string {
	if p.SyncHead != "" {
		return p.SyncHead
	}
	return p.SHA
}

// CheckoutTarget permits a file update only in the registered root of this project.
func (r Engine) CheckoutTarget(ctx context.Context) (bool, error) {
	if _, err := r.directTip(ctx, r.Branch); err != nil {
		return false, err
	}
	listing, err := r.Run(ctx, "worktree", "list", "--porcelain", "-z")
	if err != nil || !strings.HasPrefix(listing, "worktree ") {
		return false, errors.New("не удалось проверить рабочие деревья Git")
	}
	var root string
	occupied := false
	for field := range strings.SplitSeq(listing, "\x00") {
		if strings.HasPrefix(field, "worktree ") {
			root = strings.TrimPrefix(field, "worktree ")
		}
		if field != "branch refs/heads/"+r.Branch {
			continue
		}
		worktree, worktreeErr := os.Stat(root)
		project, projectErr := os.Stat(r.Path)
		if occupied || worktreeErr != nil || projectErr != nil || !os.SameFile(worktree, project) {
			return false, errors.New("целевая ветка открыта в другой рабочей копии")
		}
		occupied = true
	}
	if !occupied {
		return false, nil
	}
	ref, err := r.Run(ctx, "symbolic-ref", "-q", "HEAD")
	if err != nil || ref != "refs/heads/"+r.Branch {
		return false, errors.New("целевая ветка изменилась")
	}
	dir, err := r.Run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil || !filepath.IsAbs(dir) {
		return false, errors.New("не удалось проверить каталог Git")
	}
	for _, name := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer", "BISECT_LOG", "index.lock"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			return false, errors.New("сначала завершите текущую операцию Git")
		}
	}
	status, err := r.gitStatusPorcelain(ctx, "no")
	if err != nil {
		return false, errors.New("в целевой ветке есть изменения файлов или индекса. Сохраните их перед слиянием")
	}
	if status != "" {
		paths, total := parseDirtyPaths(status, maxDirtyPaths)
		return false, errors.New(formatDirtyCheckoutBlocked(paths, total))
	}
	return true, nil
}

func formatDirtyCheckoutBlocked(paths []string, total int) string {
	if len(paths) == 0 {
		return "в целевой ветке есть изменения файлов или индекса. Сохраните их перед слиянием"
	}
	const previewLimit = 5
	shown := paths
	if len(shown) > previewLimit {
		shown = shown[:previewLimit]
	}
	if total < len(shown) {
		total = len(shown)
	}
	list := strings.Join(shown, ", ")
	if extra := total - len(shown); extra > 0 {
		list = fmt.Sprintf("%s и ещё %d", list, extra)
	}
	return fmt.Sprintf("в целевой ветке есть изменения файлов или индекса (%s). Сохраните их перед слиянием", list)
}

const defaultUpdateCheckoutErrMsg = "Git отклонил обновление рабочей копии. Проверьте незакоммиченные файлы и локальные хуки"

func isOverwriteConflictHeader(line string) bool {
	return strings.Contains(line, "would be overwritten by merge:") ||
		strings.Contains(line, "would be overwritten by checkout:") ||
		strings.Contains(line, "local changes to the following files would be overwritten")
}

func parseOverwriteConflictPaths(gitOutput []byte, previewLimit int) ([]string, int) {
	if len(gitOutput) == 0 {
		return nil, 0
	}
	var preview []string
	seen := make(map[string]struct{})
	collecting := false
	total := 0
	for rawLine := range strings.SplitSeq(string(gitOutput), "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if isOverwriteConflictHeader(line) {
			collecting = true
			continue
		}
		if !collecting {
			continue
		}
		if !strings.HasPrefix(line, "\t") {
			collecting = false
			continue
		}
		path := strings.TrimSpace(line)
		if path == "" {
			collecting = false
			continue
		}
		if _, dup := seen[path]; dup {
			continue
		}
		seen[path] = struct{}{}
		total++
		if len(preview) < previewLimit {
			preview = append(preview, path)
		}
	}
	return preview, total
}

// FormatUpdateCheckoutError extracts conflicting file paths from git merge/checkout
// stderr without leaking raw command output, preserving the base error prefix.
func FormatUpdateCheckoutError(gitOutput []byte) error {
	const previewLimit = 5
	paths, total := parseOverwriteConflictPaths(gitOutput, previewLimit)
	if len(paths) == 0 {
		return errors.New(defaultUpdateCheckoutErrMsg)
	}
	list := strings.Join(paths, ", ")
	if extra := total - len(paths); extra > 0 {
		list = fmt.Sprintf("%s и ещё %d", list, extra)
	}
	return fmt.Errorf("Git отклонил обновление рабочей копии: локальные файлы будут перезаписаны (%s). Удалите или перенесите их и повторите слияние", list)
}

func (r Engine) updateCheckout(ctx context.Context, p Integration, newHead string) error {
	if !r.Contains(ctx, p.TargetHead, newHead) {
		return errors.New("целевая ветка изменилась")
	}
	if err := r.checkTips(ctx, p); err != nil {
		return err
	}
	// Git protects untracked paths, including ignored files, and must never stash user changes.
	cmd := r.Command(ctx, "-c", "core.fsmonitor=false", "-c", "submodule.recurse=false", "merge", "--ff-only", "--no-autostash", "--no-overwrite-ignore", "--no-edit", "--no-stat", newHead)
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=")
	if out, err := cmd.CombinedOutput(); err != nil {
		return FormatUpdateCheckoutError(out)
	}
	if tip, err := r.directTip(ctx, p.Target); err != nil || tip != newHead {
		return errors.New("не удалось подтвердить вершину целевой ветки")
	}
	return nil
}

// SameReviewedTree checks whether tip has the exact same tree as accepted.
func (r Engine) SameReviewedTree(ctx context.Context, accepted, target, tip string) bool {
	return r.sameReviewedTree(ctx, accepted, target, tip)
}
