package coord

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"vernier/internal/coordinator"
	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/gitcmd"
	"vernier/internal/schedule"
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

// IsCoordinatorWorktreePath reports whether wtPath and branch belong to a coordinator worktree inside repoPath/.worktrees.
func IsCoordinatorWorktreePath(repoPath, wtPath, branch string) bool {
	return isCoordinatorWorktreePath(repoPath, wtPath, branch)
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
	for _, ref := range []string{d.StackBaseSHA, d.StackBaseBranch, d.BaseRef, fallbackBranch} {
		if trimmed := strings.TrimSpace(ref); trimmed != "" {
			return trimmed
		}
	}
	return "main"
}

func coordinatorWorktreeSlug(taskKey, part, profileID, suffix string) string {
	profSlug := strings.ToLower(strings.TrimSpace(profileID))
	if profSlug == "" {
		profSlug = "agent"
	}
	return fmt.Sprintf("%s-%s-%s-%s", strings.ToLower(taskKey), strings.ToLower(part), profSlug, suffix)
}

func (w Worktrees) Create(ctx context.Context, repo gitcheck.Repository, taskKey, part, profileID, baseRef string) (wtPath, branch, baseSHA string, err error) {
	slug := coordinatorWorktreeSlug(taskKey, part, profileID, w.Runtime.ShortSuffix())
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

// MaterializeStack joins the same ordered tips as the scheduler preview.
// No target ref, index or existing worktree is changed. The primary parent's
// timestamp fixes the join ID across scheduling, launch and native resume.
func MaterializeStack(ctx context.Context, repo gitcheck.Repository, sb *schedule.StackBase) (string, error) {
	return materializeStackForPart(ctx, repo, schedule.Part{}, schedule.Task{}, nil, sb)
}

func materializeStackForPart(
	ctx context.Context,
	repo gitcheck.Repository,
	part schedule.Part,
	task schedule.Task,
	taskByKey map[string]schedule.Task,
	sb *schedule.StackBase,
) (string, error) {
	if sb == nil || !isCommitSHA(sb.SHA) || !slices.IsSorted(sb.ExtraParents) {
		return "", errors.New("неверная основа запуска")
	}
	sanitized, ok := sanitizeStackBaseForPart(ctx, repo, part, task, taskByKey, sb)
	if !ok || sanitized == nil {
		return "", errors.New("база запуска включает незавершённую чужую задачу без явной зависимости")
	}
	if len(sanitized.ExtraParents) == 0 {
		return sanitized.SHA, nil
	}
	plans := make([]gitcheck.Integration, 0, len(sanitized.ExtraParents))
	args := []string{"commit-tree", "", "-p", sanitized.SHA}
	for i, sha := range sanitized.ExtraParents {
		if !isCommitSHA(sha) || sha == sanitized.SHA || i > 0 && sha == sanitized.ExtraParents[i-1] {
			return "", errors.New("неверный дополнительный родитель")
		}
		plans = append(plans, gitcheck.Integration{SHA: sha, CanMerge: true})
		args = append(args, "-p", sha)
	}
	batch := repo.CheckBatchCompatibility(ctx, sanitized.SHA, plans)
	if len(batch.Compatible) != len(plans) || !isCommitSHA(batch.CombinedTreeOID) {
		return "", errors.New("родители не образуют чистую общую базу")
	}
	args[1] = batch.CombinedTreeOID
	git := gitcmd.Repo{Path: repo.Path}
	stamp, err := git.Run(ctx, "show", "-s", "--format=%ct", sanitized.SHA, "--")
	if err != nil {
		return "", err
	}
	cmd := git.IsolatedCommand(ctx, append(args, "-m", "Vernier stack v1")...)
	for _, role := range []string{"AUTHOR", "COMMITTER"} {
		prefix := "GIT_" + role + "_"
		cmd.Env = append(cmd.Env, prefix+"NAME=Vernier Stack", prefix+"EMAIL=stack@vernier.local", prefix+"DATE=@"+stamp+" +0000")
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("создание общей базы: %w: %s", err, strings.TrimSpace(string(out)))
	}
	sha := strings.TrimSpace(string(out))
	if !isCommitSHA(sha) {
		return "", errors.New("неверный SHA общей базы")
	}
	return sha, nil
}

// Manual retry may still supply a primary tip. Reconstruct the join from
// the current approved plan, and reject a pinned join that no longer matches.
func CheckLaunchStack(ctx context.Context, repo gitcheck.Repository, d *coordinator.Dispatch, sb *schedule.StackBase) error {
	return checkLaunchStackForPart(ctx, repo, d, schedule.Part{}, schedule.Task{}, nil, sb)
}

func checkLaunchStackForPart(
	ctx context.Context,
	repo gitcheck.Repository,
	d *coordinator.Dispatch,
	part schedule.Part,
	task schedule.Task,
	taskByKey map[string]schedule.Task,
	sb *schedule.StackBase,
) error {
	if part.Repo == "" {
		part.Repo = firstNonEmpty(d.Repo, repo.Key)
	}
	if part.Task == "" {
		part.Task = d.TaskKey
	}
	if part.Part == "" {
		part.Part = d.PartKey
	}
	if sb == nil || !isCommitSHA(sb.SHA) || !slices.IsSorted(sb.ExtraParents) {
		return errors.New("неверная основа запуска")
	}
	sanitized, ok := sanitizeStackBaseForPart(ctx, repo, part, task, taskByKey, sb)
	if !ok || sanitized == nil {
		return errors.New("база запуска включает незавершённую чужую задачу без явной зависимости")
	}
	sha, err := materializeStackForPart(ctx, repo, part, task, nil, sanitized)
	if err != nil {
		return err
	}
	if d.StackBasePart != sanitized.Part || d.StackBaseSHA != sanitized.SHA && d.StackBaseSHA != sha {
		return errors.New("изменился состав принятой базы запуска")
	}
	d.StackBaseSHA, d.BaseRef = sha, sha
	return nil
}
