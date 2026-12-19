package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
)

func RunnerShortSuffix() string {
	var raw [3]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano()%1000000, 16)
	}
	return hex.EncodeToString(raw[:])
}

func RunnerGitEnv() []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
}

func CreateRunnerWorktree(ctx context.Context, repo gitcheck.Repository, taskKey, part, preset string) (wtPath, branch, baseSHA string, err error) {
	slug := fmt.Sprintf("%s-%s-%s-%s", strings.ToLower(taskKey), strings.ToLower(part), preset, RunnerShortSuffix())
	branch = "runner/" + slug
	worktreesDir := filepath.Join(repo.Path, ".worktrees")
	if err = os.MkdirAll(worktreesDir, 0o755); err != nil {
		return "", "", "", fmt.Errorf("создание каталога .worktrees: %w", err)
	}
	wtPath = filepath.Join(worktreesDir, "runner-"+slug)
	addCmd := exec.CommandContext(ctx, "git", "-C", repo.Path, "worktree", "add", "-b", branch, wtPath, repo.Branch)
	addCmd.Env = RunnerGitEnv()
	if out, runErr := addCmd.CombinedOutput(); runErr != nil {
		return "", "", "", deskkit.Problem(fmt.Sprintf("не удалось создать worktree для runner: %s", strings.TrimSpace(string(out))))
	}
	if resolved, evalErr := filepath.EvalSymlinks(wtPath); evalErr == nil {
		wtPath = resolved
	}
	baseSHA, err = repo.WorktreeHead(ctx, wtPath, branch)
	if err != nil {
		CleanupRunnerWorktree(repo.Path, wtPath, branch)
		return "", "", "", deskkit.Problem(err.Error())
	}
	ProvisionWorktreeNodeModules(ctx, repo.Path, wtPath)
	return wtPath, branch, baseSHA, nil
}

func PathsTouchWebUI(paths []string) bool {
	for _, raw := range paths {
		p := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(raw)), "./")
		if p == "web" || strings.HasPrefix(p, "web/") || p == "internal/desk/ui" || strings.HasPrefix(p, "internal/desk/ui/") {
			return true
		}
	}
	return false
}

// ProvisionWorktreeNodeModules clones (APFS CoW on macOS) or symlinks web/node_modules into a worktree.
func ProvisionWorktreeNodeModules(ctx context.Context, repoPath, wtPath string) {
	src := filepath.Join(repoPath, "web", "node_modules")
	if info, err := os.Stat(src); err != nil || !info.IsDir() {
		return
	}
	wtWeb := filepath.Join(wtPath, "web")
	if info, err := os.Stat(wtWeb); err != nil || !info.IsDir() {
		return
	}
	dst := filepath.Join(wtWeb, "node_modules")
	if _, err := os.Lstat(dst); err == nil {
		return
	}
	if runtime.GOOS == "darwin" {
		cloneCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if exec.CommandContext(cloneCtx, "cp", "-cR", src, dst).Run() == nil {
			return
		}
		_ = os.RemoveAll(dst)
	}
	_ = os.Symlink(src, dst)
}

func CleanupRunnerWorktree(repoPath, wtPath, branch string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	env := RunnerGitEnv()
	rmCmd := exec.CommandContext(ctx, "git", "-C", repoPath, "worktree", "remove", "--force", wtPath)
	rmCmd.Env = env
	_ = rmCmd.Run()
	brCmd := exec.CommandContext(ctx, "git", "-C", repoPath, "branch", "-D", branch)
	brCmd.Env = env
	_ = brCmd.Run()
}
