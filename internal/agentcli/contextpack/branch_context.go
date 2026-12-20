package contextpack

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"vernier/internal/agentcli/deskclient"
)

const localGitInspectTimeout = 3 * time.Second

// LocalGitWorkdir resolves the working directory for local git inspection (injectable in tests).
var LocalGitWorkdir = os.Getwd

func AttachBranchContext(out deskclient.Object, s deskclient.State) {
	base, active, status := resolveStateBranches(s)
	if base != "" {
		out["base_branch"] = base
	} else {
		out["base_branch"] = nil
	}
	if active != "" {
		out["active_branch"] = active
		out["target_branch"] = active
	} else {
		out["active_branch"] = nil
		out["target_branch"] = nil
	}
	out["target_branch_status"] = status
	out["local_git"] = inspectLocalGitFromCwd()
}

func resolveStateBranches(s deskclient.State) (base, active, status string) {
	base = strings.TrimSpace(s.BaseBranch)
	if base == "" && s.Project != "" {
		base = strings.TrimSpace(s.Repos[s.Project].Branch)
	}
	if base == "" && s.Project == "" && len(s.Repos) == 1 {
		for _, repo := range s.Repos {
			base = strings.TrimSpace(repo.Branch)
		}
	}
	active = strings.TrimSpace(s.ActiveBranch)
	if active == "" {
		active = base
	}
	if active != "" {
		return base, active, "observed"
	}
	return base, "", "unknown"
}

func inspectLocalGitFromCwd() deskclient.Object {
	dir, err := LocalGitWorkdir()
	if err != nil || strings.TrimSpace(dir) == "" {
		return deskclient.Object{"status": "unknown"}
	}
	return InspectLocalGit(dir)
}

func InspectLocalGit(dir string) deskclient.Object {
	ctx, cancel := context.WithTimeout(context.Background(), localGitInspectTimeout)
	defer cancel()

	dirsOut, err := runBranchInspectGit(ctx, dir, "rev-parse", "--git-dir", "--git-common-dir")
	if err != nil {
		return deskclient.Object{"status": "unknown"}
	}
	lines := strings.Split(dirsOut, "\n")
	if len(lines) < 2 {
		return deskclient.Object{"status": "unknown"}
	}
	gitDir := resolveGitPath(dir, strings.TrimSpace(lines[0]))
	commonDir := resolveGitPath(dir, strings.TrimSpace(lines[1]))
	isWorktree := gitDir != commonDir

	head, _ := runBranchInspectGit(ctx, dir, "rev-parse", "--verify", "-q", "HEAD")

	var branch string
	var detached bool
	if ref, err := runBranchInspectGit(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		if ref == "HEAD" {
			detached = true
		} else {
			branch = ref
		}
	} else if unborn, err := runBranchInspectGit(ctx, dir, "symbolic-ref", "--short", "-q", "HEAD"); err == nil {
		branch = unborn
	}

	return deskclient.Object{
		"status":      "observed",
		"branch":      branch,
		"head":        head,
		"detached":    detached,
		"is_worktree": isWorktree,
	}
}

func resolveGitPath(baseDir, raw string) string {
	p := raw
	if !filepath.IsAbs(p) {
		p = filepath.Join(baseDir, p)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

func runBranchInspectGit(ctx context.Context, dir string, args ...string) (string, error) {
	fullArgs := append([]string{"-C", dir, "-c", "core.fsmonitor=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
	}
	cmd.WaitDelay = 250 * time.Millisecond
	out, err := cmd.Output()
	if err != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	return strings.TrimSpace(string(out)), err
}
