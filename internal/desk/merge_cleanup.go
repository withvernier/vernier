package desk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"vernier/internal/desk/dbgen"
	"vernier/internal/gitcheck"
)

// Remember which directory, if any, belonged to each source before the
// merge. A moving or newly attached worktree is never a cleanup target.
type cleanupPins map[string]gitcheck.WorktreeEntry

func captureCleanupPins(ctx context.Context, repoPath string) cleanupPins {
	entries, err := (gitcheck.Repository{Path: repoPath}).ListWorktrees(ctx)
	if err != nil || len(entries) == 0 {
		return nil
	}
	pins := make(cleanupPins)
	for _, entry := range entries {
		if entry.Branch == "" {
			continue
		}
		if _, duplicate := pins[entry.Branch]; duplicate {
			entry.Locked = true
		}
		pins[entry.Branch] = entry
	}
	return pins
}

func (pins cleanupPins) forSource(branch, sha, syncHead string) gitcheck.WorktreeEntry {
	if pins == nil {
		return gitcheck.WorktreeEntry{}
	}
	if syncHead != "" {
		sha = syncHead
	}
	entry, ok := pins[branch]
	if !ok {
		return gitcheck.WorktreeEntry{Branch: branch, Head: sha}
	}
	if entry.Head != sha {
		return gitcheck.WorktreeEntry{}
	}
	return entry
}

// activeWorkRunProtections queries Desk's active work_runs via sqlc-generated dbgen
// and returns canonical protected paths and branch names. Fails closed on DB error.
func (a *App) activeWorkRunProtections(ctx context.Context) (map[string]bool, map[string]bool, error) {
	if a == nil || a.db == nil {
		return nil, nil, errors.New("база данных недоступна для проверки активных запусков")
	}
	rows, err := dbgen.New(a.db).HookListActiveBindings(ctx, dbgen.HookListActiveBindingsParams{})
	if err != nil {
		return nil, nil, err
	}
	paths := make(map[string]bool, len(rows))
	branches := make(map[string]bool, len(rows))
	for _, r := range rows {
		if root := strings.TrimSpace(r.Root); root != "" {
			paths[canonicalCleanupPath(root)] = true
		}
		if br := normalizeCleanupBranch(r.Branch); br != "" {
			branches[br] = true
		}
	}
	return paths, branches, nil
}

// The only allowed target is the reviewed source at its exact tip and
// original path. Ancestry alone never authorizes cleaning a sibling branch.
func (a *App) cleanupMergedWorktree(ctx context.Context, repoPath, sourceBranch, targetBranch string, pin gitcheck.WorktreeEntry) (cleanedWorktree, cleanedBranch, warning string) {
	paths, branches, err := a.activeWorkRunProtections(ctx)
	if err != nil {
		return "", "", fmt.Sprintf("не удалось проверить активные запуски перед очисткой worktree: %v", err)
	}
	return cleanupMergedWorktreesWithProtected(ctx, repoPath, sourceBranch, targetBranch, paths, branches, pin)
}

func cleanupMergedWorktreesWithProtected(
	ctx context.Context,
	repoPath, sourceBranch, targetBranch string,
	protectedPaths, protectedBranches map[string]bool,
	pin gitcheck.WorktreeEntry,
) (cleanedWorktree, cleanedBranch, warning string) {
	repoPath = strings.TrimSpace(repoPath)
	sourceBranch = strings.TrimSpace(sourceBranch)
	targetBranch = strings.TrimSpace(targetBranch)
	if repoPath == "" || sourceBranch == "" || sourceBranch == targetBranch ||
		sourceBranch == "main" || sourceBranch == "master" || strings.HasPrefix(sourceBranch, "-") {
		return "", "", ""
	}

	normPaths := normalizeCleanupPathSet(protectedPaths)
	normBranches := normalizeCleanupBranchSet(protectedBranches)
	if normBranches[sourceBranch] {
		return "", "", fmt.Sprintf("ветка %s занята активным запуском и не была удалена", sourceBranch)
	}

	repo := gitcheck.Repository{Path: repoPath, Branch: targetBranch}
	if pin.Branch != sourceBranch || pin.Head == "" || pin.Main || pin.Locked || pin.Prunable || pin.Bare || pin.Detached {
		return "", "", fmt.Sprintf("не подтверждена безопасная очистка рабочей копии %s", sourceBranch)
	}
	if _, err := repo.Verify(ctx, pin.Head); err != nil {
		return "", "", fmt.Sprintf("не подтверждено включение %s в %s", sourceBranch, targetBranch)
	}
	live := captureCleanupPins(ctx, repoPath).forSource(sourceBranch, pin.Head, "")
	if live != pin {
		return "", "", fmt.Sprintf("рабочая копия %s изменилась после подтверждения", sourceBranch)
	}
	if pin.Path != "" {
		if canonicalCleanupPath(pin.Path) == canonicalCleanupPath(repoPath) || isCleanupPathProtected(pin.Path, normPaths) {
			return "", "", fmt.Sprintf("worktree %s защищён от удаления", pin.Path)
		}
		statusOut, statusErr := runCleanupGit(ctx, pin.Path, "status", "--porcelain", "--ignored", "--untracked-files=normal", "--ignore-submodules=none")
		if statusErr != nil || statusOut != "" {
			return "", "", fmt.Sprintf("worktree %s содержит локальные файлы или его чистота не подтверждена", pin.Path)
		}
		if head, err := repo.WorktreeHead(ctx, pin.Path, sourceBranch); err != nil || head != pin.Head {
			return "", "", fmt.Sprintf("ветка или каталог %s изменились перед очисткой", sourceBranch)
		}
		rmOut, rmErr := runCleanupGit(ctx, repoPath, "worktree", "remove", "--", pin.Path)
		if rmErr != nil {
			return "", "", fmt.Sprintf("не удалось удалить worktree %s: %s", pin.Path, formatCleanupErr(rmOut, rmErr))
		}
		cleanedWorktree = pin.Path
	}
	if head, err := repo.Head(ctx, sourceBranch); err != nil || head != pin.Head {
		return cleanedWorktree, "", fmt.Sprintf("ветка %s изменилась перед удалением", sourceBranch)
	}
	brOut, brErr := runCleanupGit(ctx, repoPath, "branch", "-d", "--", sourceBranch)
	if brErr != nil {
		return cleanedWorktree, "", fmt.Sprintf("не удалось удалить ветку %s: %s", sourceBranch, formatCleanupErr(brOut, brErr))
	}

	return cleanedWorktree, sourceBranch, ""
}

func normalizeCleanupBranch(raw string) string {
	br := strings.TrimSpace(raw)
	return strings.TrimPrefix(br, "refs/heads/")
}

func normalizeCleanupPathSet(paths map[string]bool) map[string]bool {
	out := make(map[string]bool, len(paths))
	for p, active := range paths {
		if active && strings.TrimSpace(p) != "" {
			out[canonicalCleanupPath(p)] = true
		}
	}
	return out
}

func normalizeCleanupBranchSet(branches map[string]bool) map[string]bool {
	out := make(map[string]bool, len(branches))
	for br, active := range branches {
		if norm := normalizeCleanupBranch(br); active && norm != "" {
			out[norm] = true
		}
	}
	return out
}

func isCleanupPathProtected(entryPath string, protected map[string]bool) bool {
	if len(protected) == 0 || strings.TrimSpace(entryPath) == "" {
		return false
	}
	entryCanon := canonicalCleanupPath(entryPath)
	sep := string(filepath.Separator)
	for p := range protected {
		if p == entryCanon || strings.HasPrefix(p, entryCanon+sep) {
			return true
		}
	}
	return false
}

func canonicalCleanupPath(p string) string {
	clean := filepath.Clean(p)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	if parent, err := filepath.EvalSymlinks(filepath.Dir(clean)); err == nil {
		return filepath.Join(filepath.Clean(parent), filepath.Base(clean))
	}
	return clean
}

func runCleanupGit(ctx context.Context, dir string, args ...string) (string, error) {
	fullArgs := append([]string{"-C", dir}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0",
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func formatCleanupErr(out string, err error) string {
	trimmed := strings.TrimSpace(out)
	if trimmed != "" {
		return trimmed
	}
	if err != nil {
		return err.Error()
	}
	return "неизвестная ошибка"
}
