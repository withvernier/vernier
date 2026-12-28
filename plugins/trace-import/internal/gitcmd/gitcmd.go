// Package gitcmd executes isolated read-only Git commands for trace-import repository verification.
package gitcmd

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"time"
)

// DefaultTimeout bounds Git subprocess execution.
const DefaultTimeout = 10 * time.Second

// Repo addresses a local Git working directory.
type Repo struct {
	Path string
}

// Command builds a Git command anchored at r.Path with sanitized environment variables.
func (r Repo) Command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", r.Path}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C",
		"HOME=" + os.Getenv("HOME"), "GIT_TERMINAL_PROMPT=0",
		"GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_OPTIONAL_LOCKS=0",
	}
	return cmd
}

// IsolatedCommand builds a Git command with hooks, signing, fsmonitor, and external config disabled.
func (r Repo) IsolatedCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := r.Command(ctx, append([]string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "core.fsmonitor=false",
	}, args...)...)
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	return cmd
}

// DirRaw executes an isolated Git command in an arbitrary directory without trimming stdout.
func DirRaw(ctx context.Context, dir string, args ...string) (string, error) {
	if dir == "" {
		return "", errors.New("git directory is required")
	}
	ctx, cancel := context.WithTimeout(ctx, DefaultTimeout)
	defer cancel()
	fullArgs := append([]string{
		"-C", dir,
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "core.fsmonitor=false",
	}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"HOME=" + os.Getenv("HOME"),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
	}
	cmd.WaitDelay = 250 * time.Millisecond
	out, err := cmd.Output()
	if err != nil && ctx.Err() != nil {
		return string(out), ctx.Err()
	}
	return string(out), err
}
