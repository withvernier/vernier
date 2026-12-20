package coord

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"vernier/internal/coordinator"
	"vernier/internal/gitcheck"
)

// WorktreeRuntime provides the host runner's isolated Git environment, suffix generator and cleanup policy.
type WorktreeRuntime interface {
	GitEnv() []string
	ShortSuffix() string
	Cleanup(repoPath, wtPath, branch string)
}

// Worktrees uses the host runner's isolated Git environment and cleanup policy.
type Worktrees struct {
	Runtime WorktreeRuntime
}

func isCoordinatorWorktreePath(repoPath, wtPath, branch string) bool {
	repoPath = strings.TrimSpace(repoPath)
	wtPath = strings.TrimSpace(wtPath)
	branch = strings.TrimSpace(branch)
	if repoPath == "" || wtPath == "" || branch == "" {
		return false
	}
	if !strings.HasPrefix(branch, "coord/") || !strings.HasPrefix(filepath.Base(wtPath), "coord-") {
		return false
	}
	worktreesRoot := filepath.Join(repoPath, ".worktrees")
	if resolved, err := filepath.EvalSymlinks(worktreesRoot); err == nil {
		worktreesRoot = resolved
	}
	resolvedWT := wtPath
	if resolved, err := filepath.EvalSymlinks(wtPath); err == nil {
		resolvedWT = resolved
	}
	rel, err := filepath.Rel(worktreesRoot, resolvedWT)
	if err != nil || rel == "." || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) ||
		strings.ContainsRune(rel, filepath.Separator) {
		return false
	}
	return strings.HasPrefix(rel, "coord-")
}

func isCoordinatorWorktreeTarget(repoPath, wtPath, branch, baseSHA string) bool {
	if strings.TrimSpace(baseSHA) == "" {
		return false
	}
	return isCoordinatorWorktreePath(repoPath, wtPath, branch)
}

func (w Worktrees) Empty(ctx context.Context, repoPath, wtPath, branch, baseSHA string) bool {
	if !isCoordinatorWorktreeTarget(repoPath, wtPath, branch, baseSHA) {
		return false
	}
	info, err := os.Stat(wtPath)
	if err != nil || !info.IsDir() {
		return false
	}
	curBranch, err := w.GitOutput(ctx, wtPath, "symbolic-ref", "--short", "HEAD")
	if err != nil || curBranch != branch {
		return false
	}
	headSHA, err := w.GitOutput(ctx, wtPath, "rev-parse", "HEAD")
	if err != nil || headSHA != baseSHA {
		return false
	}
	branchSHA, err := w.GitOutput(ctx, repoPath, "rev-parse", "--verify", "refs/heads/"+branch)
	if err != nil || branchSHA != baseSHA {
		return false
	}
	statusOut, err := w.GitOutput(ctx, wtPath, "status", "--porcelain", "--untracked-files=all")
	if err != nil || statusOut != "" {
		return false
	}
	return true
}

func (w Worktrees) GitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmdArgs := append([]string{"-C", dir}, args...)
	cmd := exec.CommandContext(ctx, "git", cmdArgs...)
	cmd.Env = w.Runtime.GitEnv()
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func ResolveDispatchBaseRef(d coordinator.Dispatch, fallbackBranch string) string {
	for _, ref := range []string{d.StackBaseBranch, d.StackBaseSHA, d.BaseRef, fallbackBranch} {
		if trimmed := strings.TrimSpace(ref); trimmed != "" {
			return trimmed
		}
	}
	return "main"
}

func (w Worktrees) Create(ctx context.Context, repo gitcheck.Repository, taskKey, part, profileID, baseRef string) (wtPath, branch, baseSHA string, err error) {
	profSlug := strings.ToLower(strings.TrimSpace(profileID))
	if profSlug == "" {
		profSlug = "agent"
	}
	slug := fmt.Sprintf("%s-%s-%s-%s", strings.ToLower(taskKey), strings.ToLower(part), profSlug, w.Runtime.ShortSuffix())
	branch = "coord/" + slug
	worktreesDir := filepath.Join(repo.Path, ".worktrees")
	if err = os.MkdirAll(worktreesDir, 0o755); err != nil {
		return "", "", "", fmt.Errorf("создание каталога .worktrees: %w", err)
	}
	wtPath = filepath.Join(worktreesDir, "coord-"+slug)
	addCmd := exec.CommandContext(ctx, "git", "-C", repo.Path, "worktree", "add", "-b", branch, wtPath, baseRef)
	addCmd.Env = w.Runtime.GitEnv()
	if out, runErr := addCmd.CombinedOutput(); runErr != nil {
		return "", "", "", fmt.Errorf("не удалось создать worktree координатора: %s", strings.TrimSpace(string(out)))
	}
	if resolved, evalErr := filepath.EvalSymlinks(wtPath); evalErr == nil {
		wtPath = resolved
	}
	baseSHA, err = repo.WorktreeHead(ctx, wtPath, branch)
	if err != nil {
		w.Runtime.Cleanup(repo.Path, wtPath, branch)
		return "", "", "", err
	}
	return wtPath, branch, baseSHA, nil
}

func HasLiveResumeWorktree(worktreePath, branch string) bool {
	if strings.TrimSpace(worktreePath) == "" || strings.TrimSpace(branch) == "" {
		return false
	}
	info, err := os.Stat(worktreePath)
	return err == nil && info.IsDir()
}

func (w Worktrees) ValidateResume(ctx context.Context, repo gitcheck.Repository, wtPath, branch string) (resolvedWT, headSHA, gitStatus string, err error) {
	if !isCoordinatorWorktreePath(repo.Path, wtPath, branch) {
		return "", "", "", errors.New("недопустимый путь сохранённого worktree или ветки для продолжения")
	}
	info, statErr := os.Stat(wtPath)
	if statErr != nil || !info.IsDir() {
		return "", "", "", errors.New("сохранённый worktree не найден на диске")
	}
	resolvedWT = wtPath
	if evalPath, evalErr := filepath.EvalSymlinks(wtPath); evalErr == nil {
		resolvedWT = evalPath
	}
	headSHA, err = repo.WorktreeHead(ctx, resolvedWT, branch)
	if err != nil {
		return "", "", "", fmt.Errorf("не удалось подтвердить ветку %s в worktree: %w", branch, err)
	}
	gitStatus, _ = w.GitOutput(ctx, resolvedWT, "status", "--short")
	return resolvedWT, headSHA, gitStatus, nil
}
