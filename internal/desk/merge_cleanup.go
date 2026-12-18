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
)

type gitWorktreeEntry struct {
	path     string
	head     string
	branch   string
	locked   bool
	prunable bool
	detached bool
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

// cleanupMergedWorktree checks active work_runs in PostgreSQL (fail-closed),
// refuses to remove any worktree or branch owned by an active work_run, and safely
// cleans the merged sourceBranch plus any clean inactive merged worktrees in the chain.
func (a *App) cleanupMergedWorktree(ctx context.Context, repoPath, sourceBranch, targetBranch string) (cleanedWorktree, cleanedBranch, warning string) {
	paths, branches, err := a.activeWorkRunProtections(ctx)
	if err != nil {
		return "", "", fmt.Sprintf("не удалось проверить активные запуски перед очисткой worktree: %v", err)
	}
	return cleanupMergedWorktreesWithProtected(ctx, repoPath, sourceBranch, targetBranch, paths, branches, true)
}

// cleanupMergedWorktree safely removes a clean linked worktree checked out on sourceBranch
// and deletes sourceBranch with `git branch -d`. It never touches the main repository checkout,
// never force-removes dirty worktrees, never force-deletes unmerged branches, and surfaces
// any non-fatal issue via warning so an already-succeeded merge never fails.
func cleanupMergedWorktree(ctx context.Context, repoPath, sourceBranch, targetBranch string) (cleanedWorktree, cleanedBranch, warning string) {
	return cleanupMergedWorktreesWithProtected(ctx, repoPath, sourceBranch, targetBranch, nil, nil, false)
}

func cleanupMergedWorktreesWithProtected(
	ctx context.Context,
	repoPath, sourceBranch, targetBranch string,
	protectedPaths, protectedBranches map[string]bool,
	sweepMergedChain bool,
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

	raw, err := runCleanupGit(ctx, repoPath, "worktree", "list", "--porcelain")
	if err != nil {
		return "", "", fmt.Sprintf("не удалось получить список worktree: %s", formatCleanupErr(raw, err))
	}

	mainCanon := canonicalCleanupPath(repoPath)
	wantRef := "refs/heads/" + sourceBranch
	entries := parseWorktreePorcelain(raw)

	for i, entry := range entries {
		if i == 0 || entry.path == "" || entry.branch != wantRef {
			continue
		}
		if canonicalCleanupPath(entry.path) == mainCanon {
			continue
		}
		if isCleanupPathProtected(entry.path, normPaths) {
			return "", "", fmt.Sprintf("worktree %s занят активным запуском и не был удалён", entry.path)
		}
		if entry.locked {
			return "", "", fmt.Sprintf("worktree %s заблокирован и не был удалён", entry.path)
		}
		statusOut, statusErr := runCleanupGit(ctx, entry.path, "status", "--porcelain")
		if statusErr != nil {
			return "", "", fmt.Sprintf("не удалось проверить чистоту worktree %s: %s", entry.path, formatCleanupErr(statusOut, statusErr))
		}
		if strings.TrimSpace(statusOut) != "" {
			return "", "", fmt.Sprintf("worktree %s содержит несохранённые изменения и не был удалён", entry.path)
		}
		rmOut, rmErr := runCleanupGit(ctx, repoPath, "worktree", "remove", "--", entry.path)
		if rmErr != nil {
			return "", "", fmt.Sprintf("не удалось удалить worktree %s: %s", entry.path, formatCleanupErr(rmOut, rmErr))
		}
		cleanedWorktree = entry.path
		break
	}

	brOut, brErr := runCleanupGit(ctx, repoPath, "branch", "-d", "--", sourceBranch)
	if brErr != nil {
		return cleanedWorktree, "", fmt.Sprintf("не удалось удалить ветку %s: %s", sourceBranch, formatCleanupErr(brOut, brErr))
	}

	if sweepMergedChain {
		sweepCleanMergedChainWorktrees(ctx, repoPath, mainCanon, sourceBranch, targetBranch, cleanedWorktree, entries, normPaths, normBranches)
	}
	return cleanedWorktree, sourceBranch, ""
}

func sweepCleanMergedChainWorktrees(
	ctx context.Context,
	repoPath, mainCanon, sourceBranch, targetBranch, skipPath string,
	entries []gitWorktreeEntry,
	protectedPaths, protectedBranches map[string]bool,
) {
	if targetBranch == "" || strings.HasPrefix(targetBranch, "-") {
		return
	}
	targetHeadOut, err := runCleanupGit(ctx, repoPath, "rev-parse", "--verify", "refs/heads/"+targetBranch+"^{commit}")
	if err != nil {
		return
	}
	targetHead := strings.TrimSpace(targetHeadOut)
	if targetHead == "" {
		return
	}
	skipCanon := canonicalCleanupPath(skipPath)
	for i, entry := range entries {
		if i == 0 || entry.path == "" || entry.locked || entry.prunable || entry.detached {
			continue
		}
		entryCanon := canonicalCleanupPath(entry.path)
		if entryCanon == mainCanon || (skipPath != "" && entryCanon == skipCanon) {
			continue
		}
		br, ok := strings.CutPrefix(entry.branch, "refs/heads/")
		if !ok || br == "" || br == sourceBranch || br == targetBranch ||
			br == "main" || br == "master" || strings.HasPrefix(br, "-") {
			continue
		}
		if protectedBranches[br] || isCleanupPathProtected(entry.path, protectedPaths) {
			continue
		}
		if entry.head == "" {
			continue
		}
		if _, ancErr := runCleanupGit(ctx, repoPath, "merge-base", "--is-ancestor", entry.head, targetHead); ancErr != nil {
			continue
		}
		statusOut, statusErr := runCleanupGit(ctx, entry.path, "status", "--porcelain")
		if statusErr != nil || strings.TrimSpace(statusOut) != "" {
			continue
		}
		if _, rmErr := runCleanupGit(ctx, repoPath, "worktree", "remove", "--", entry.path); rmErr != nil {
			continue
		}
		_, _ = runCleanupGit(ctx, repoPath, "branch", "-d", "--", br)
	}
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

func parseWorktreePorcelain(raw string) []gitWorktreeEntry {
	var entries []gitWorktreeEntry
	var cur gitWorktreeEntry
	flush := func() {
		if cur.path != "" {
			entries = append(entries, cur)
			cur = gitWorktreeEntry{}
		}
	}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			flush()
			continue
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			cur.path = strings.TrimPrefix(line, "worktree ")
		case strings.HasPrefix(line, "HEAD "):
			cur.head = strings.TrimPrefix(line, "HEAD ")
		case strings.HasPrefix(line, "branch "):
			cur.branch = strings.TrimPrefix(line, "branch ")
		case line == "locked" || strings.HasPrefix(line, "locked "):
			cur.locked = true
		case line == "prunable" || strings.HasPrefix(line, "prunable "):
			cur.prunable = true
		case line == "detached":
			cur.detached = true
		}
	}
	flush()
	return entries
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
