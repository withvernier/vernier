package desk

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

const projectBranchGitTimeout = 4 * time.Second

func ensureTargetBranch(ctx context.Context, repoPath, branch, baseBranch string, createFromBase bool) (bool, int, string) {
	exists, err := localBranchExists(ctx, repoPath, branch)
	if err != nil {
		return false, http.StatusInternalServerError, "Не удалось проверить локальную ветку Git."
	}
	if createFromBase {
		if exists {
			return false, http.StatusConflict, fmt.Sprintf("Локальная ветка %q уже существует.", branch)
		}
		if baseBranch == "" {
			return false, http.StatusBadRequest, "Базовая ветка проекта не определена."
		}
		baseExists, err := localBranchExists(ctx, repoPath, baseBranch)
		if err != nil {
			return false, http.StatusInternalServerError, "Не удалось проверить базовую ветку Git."
		}
		if !baseExists {
			return false, http.StatusBadRequest, fmt.Sprintf("Базовая локальная ветка %q не найдена.", baseBranch)
		}
		if _, err := runProjectGit(ctx, repoPath, "branch", "--", branch, "refs/heads/"+baseBranch); err != nil {
			return false, http.StatusInternalServerError, "Не удалось создать локальную ветку от базовой."
		}
		return true, 0, ""
	}
	if !exists {
		return false, http.StatusNotFound, fmt.Sprintf("Локальная ветка %q не найдена.", branch)
	}
	return false, 0, ""
}

func inspectRepoCheckout(ctx context.Context, repoPath string) (string, bool) {
	branch, err := runProjectGit(ctx, repoPath, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil {
		branch = ""
	}
	porcelain, err := runProjectGit(ctx, repoPath, "status", "--porcelain")
	dirty := err == nil && porcelain != ""
	return branch, dirty
}

func branchCheckedOutInLinkedWorktree(ctx context.Context, repoPath, branch string) bool {
	out, err := runProjectGit(ctx, repoPath, "worktree", "list", "--porcelain")
	if err != nil || out == "" {
		return false
	}
	mainCanonical := canonicalPath(repoPath)
	wantRef := "refs/heads/" + branch
	var curPath, curBranch string
	checkEntry := func() bool {
		if curPath == "" || curBranch != wantRef {
			return false
		}
		return canonicalPath(curPath) != mainCanonical
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			if checkEntry() {
				return true
			}
			curPath, curBranch = "", ""
			continue
		}
		if p, ok := strings.CutPrefix(line, "worktree "); ok {
			curPath = strings.TrimSpace(p)
		} else if b, ok := strings.CutPrefix(line, "branch "); ok {
			curBranch = strings.TrimSpace(b)
		}
	}
	return checkEntry()
}

func trySyncMainCheckout(ctx context.Context, repoPath, targetBranch string) (bool, string, string) {
	checkoutBranch, dirty := inspectRepoCheckout(ctx, repoPath)
	if dirty {
		return false, "dirty_checkout", checkoutBranch
	}
	if branchCheckedOutInLinkedWorktree(ctx, repoPath, targetBranch) {
		return false, "branch_in_worktree", checkoutBranch
	}
	if checkoutBranch == targetBranch {
		return true, "", targetBranch
	}
	if _, err := runProjectGit(ctx, repoPath, "switch", "--", targetBranch); err != nil {
		actual, _ := inspectRepoCheckout(ctx, repoPath)
		return false, "switch_failed", actual
	}
	return true, "", targetBranch
}

func canonicalPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

func validateProjectBranchName(ctx context.Context, repoPath, branch string) error {
	if branch == "" || strings.TrimSpace(branch) != branch {
		return errors.New("некорректное имя локальной ветки")
	}
	if branch == "@" || branch == "HEAD" || strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "refs/") {
		return errors.New("некорректное имя локальной ветки")
	}
	for _, r := range branch {
		if unicode.IsControl(r) || unicode.IsSpace(r) || r == 0 {
			return errors.New("некорректное имя локальной ветки")
		}
	}
	if _, err := runProjectGit(ctx, repoPath, "check-ref-format", "refs/heads/"+branch); err != nil {
		return errors.New("некорректное имя локальной ветки")
	}
	return nil
}

func localBranchExists(ctx context.Context, repoPath, branch string) (bool, error) {
	_, err := runProjectGit(ctx, repoPath, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

func listLocalGitBranches(ctx context.Context, repoPath, base, active string, taskCounts map[string]int) ([]ProjectBranchItem, error) {
	out, err := runProjectGit(ctx, repoPath, "for-each-ref", "--format=%(refname:short)\t%(objectname)", "refs/heads")
	if err != nil {
		return nil, err
	}
	items := make([]ProjectBranchItem, 0)
	if out == "" {
		return items, nil
	}
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		name, sha, _ := strings.Cut(line, "\t")
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		items = append(items, ProjectBranchItem{
			Name:      name,
			HeadSHA:   strings.TrimSpace(sha),
			IsBase:    name == base,
			IsActive:  name == active,
			TaskCount: taskCounts[name],
		})
	}
	return items, nil
}

func runProjectGit(ctx context.Context, repoPath string, args ...string) (string, error) {
	gitCtx, cancel := context.WithTimeout(ctx, projectBranchGitTimeout)
	defer cancel()
	fullArgs := append([]string{
		"-C", repoPath,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
	}, args...)
	cmd := exec.CommandContext(gitCtx, "git", fullArgs...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
	cmd.WaitDelay = 250 * time.Millisecond
	out, err := cmd.Output()
	if err != nil && gitCtx.Err() != nil {
		return "", gitCtx.Err()
	}
	return strings.TrimSpace(string(out)), err
}
