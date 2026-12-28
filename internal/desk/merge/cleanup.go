package merge

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"vernier/internal/gitcheck"
)

type CleanupPins map[string]gitcheck.WorktreeEntry

func CaptureCleanupPins(ctx context.Context, repoPath string) CleanupPins {
	entries, err := (gitcheck.Repository{Path: repoPath}).ListWorktrees(ctx)
	if err != nil || len(entries) == 0 {
		return nil
	}
	pins := make(CleanupPins)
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
func (pins CleanupPins) ForSource(branch, sha, syncHead string) gitcheck.WorktreeEntry {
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

func CleanupMergedWorktreesWithProtected(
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
	live := CaptureCleanupPins(ctx, repoPath).ForSource(sourceBranch, pin.Head, "")
	if live != pin {
		return "", "", fmt.Sprintf("рабочая копия %s изменилась после подтверждения", sourceBranch)
	}
	if pin.Path != "" {
		if CanonicalCleanupPath(pin.Path) == CanonicalCleanupPath(repoPath) || isCleanupPathProtected(pin.Path, normPaths) {
			return "", "", fmt.Sprintf("worktree %s защищён от удаления", pin.Path)
		}
		statusOut, statusErr := RunCleanupGit(ctx, pin.Path, "status", "--porcelain", "-z", "--ignored=matching", "--untracked-files=normal", "--ignore-submodules=none")
		clean, hasAllowedIgnored := cleanupStatusAllowsRemoval(statusOut)
		if statusErr != nil || !clean {
			return "", "", fmt.Sprintf("worktree %s содержит локальные файлы или его чистота не подтверждена", pin.Path)
		}
		if head, err := repo.WorktreeHead(ctx, pin.Path, sourceBranch); err != nil || head != pin.Head {
			return "", "", fmt.Sprintf("ветка или каталог %s изменились перед очисткой", sourceBranch)
		}
		var rmOut string
		var rmErr error
		if hasAllowedIgnored {
			rmOut, rmErr = RunCleanupGit(ctx, repoPath, "worktree", "remove", "--force", "--", pin.Path)
		} else {
			rmOut, rmErr = RunCleanupGit(ctx, repoPath, "worktree", "remove", "--", pin.Path)
		}
		if rmErr != nil {
			return "", "", fmt.Sprintf("не удалось удалить worktree %s: %s", pin.Path, formatCleanupErr(rmOut, rmErr))
		}
		cleanedWorktree = pin.Path
	}
	if head, err := repo.Head(ctx, sourceBranch); err != nil || head != pin.Head {
		return cleanedWorktree, "", fmt.Sprintf("ветка %s изменилась перед удалением", sourceBranch)
	}
	brOut, brErr := RunCleanupGit(ctx, repoPath, "branch", "-d", "--", sourceBranch)
	if brErr != nil {
		return cleanedWorktree, "", fmt.Sprintf("не удалось удалить ветку %s: %s", sourceBranch, formatCleanupErr(brOut, brErr))
	}

	return cleanedWorktree, sourceBranch, ""
}

func cleanupStatusAllowsRemoval(statusOut string) (allowed bool, hasAllowedIgnored bool) {
	for entry := range strings.SplitSeq(statusOut, "\x00") {
		if entry == "" {
			continue
		}
		if !isAllowedIgnoredCleanupEntry(entry) {
			return false, false
		}
		hasAllowedIgnored = true
	}
	return true, hasAllowedIgnored
}

var allowedIgnoredCleanupPaths = []string{
	"web/node_modules",
	"web/dist",
	"internal/desk/ui/dist",
	"docs-site/node_modules",
	"docs-site/.vitepress/cache",
	"docs-site/.vitepress/dist",
	"docs-site/.vitepress/generated-sidebar.json",
	"node_modules",
	"bin",
	"dist",
	"tmp",
	".vrn",
	".vrn-agent",
	".ctx",
	".cache",
}

func isAllowedIgnoredCleanupEntry(entry string) bool {
	if !strings.HasPrefix(entry, "!! ") {
		return false
	}
	rel := strings.TrimSuffix(strings.TrimPrefix(entry, "!! "), "/")
	if rel == "" {
		return false
	}
	if rel == ".DS_Store" || strings.HasSuffix(rel, "/.DS_Store") {
		return true
	}
	for _, allowed := range allowedIgnoredCleanupPaths {
		if rel == allowed || strings.HasPrefix(rel, allowed+"/") {
			return true
		}
	}
	return false
}

func normalizeCleanupBranch(raw string) string {
	br := strings.TrimSpace(raw)
	return strings.TrimPrefix(br, "refs/heads/")
}

func normalizeCleanupPathSet(paths map[string]bool) map[string]bool {
	out := make(map[string]bool, len(paths))
	for p, active := range paths {
		if active && strings.TrimSpace(p) != "" {
			out[CanonicalCleanupPath(p)] = true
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
	entryCanon := CanonicalCleanupPath(entryPath)
	sep := string(filepath.Separator)
	for p := range protected {
		if p == entryCanon || strings.HasPrefix(p, entryCanon+sep) {
			return true
		}
	}
	return false
}

func CanonicalCleanupPath(p string) string {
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

func RunCleanupGit(ctx context.Context, dir string, args ...string) (string, error) {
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
