// Package gitcheck verifies local commits and their inclusion in a branch.
package gitcheck

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Repository identifies one checkout and target branch.
type Repository struct{ Key, Path, Branch string }

var gitCommandTimeout = 4 * time.Second

func (r Repository) git(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitCommandTimeout)
	defer cancel()
	cmd := r.gitCommand(ctx, append([]string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "core.fsmonitor=false",
		"-c", "user.name=CTX Demo",
		"-c", "user.email=demo@example.invalid",
	}, args...)...)
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := gitCommandOutput(ctx, cmd)
	return strings.TrimSpace(string(out)), err
}

func gitCommandOutput(ctx context.Context, cmd *exec.Cmd) ([]byte, error) {
	cmd.WaitDelay = 250 * time.Millisecond
	out, err := cmd.Output()
	if err != nil && ctx.Err() != nil {
		return out, ctx.Err()
	}
	return out, err
}

// gitOperationError keeps the process error available to callers and uses
// stable, user-facing diagnostics without including stderr.
type gitOperationError struct {
	operation string
	cause     error
}

func (e gitOperationError) Unwrap() error { return e.cause }

func (e gitOperationError) Error() string {
	var exitErr *exec.ExitError
	var startErr *os.PathError
	switch {
	case errors.Is(e.cause, context.DeadlineExceeded):
		return e.operation + ": таймаут Git"
	case errors.Is(e.cause, context.Canceled):
		return e.operation + ": запуск Git отменён"
	case errors.Is(e.cause, exec.ErrNotFound):
		return e.operation + ": исполняемый файл Git недоступен"
	case errors.Is(e.cause, errInvalidLocalBranch):
		return e.operation + ": " + errInvalidLocalBranch.Error()
	case errors.Is(e.cause, errMissingLocalBranch):
		return e.operation + ": " + errMissingLocalBranch.Error()
	case errors.As(e.cause, &exitErr), errors.As(e.cause, &startErr), errors.Is(e.cause, exec.ErrWaitDelay):
		return e.operation + ": сбой процесса Git"
	default:
		return e.operation
	}
}

func (r Repository) gitCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", r.Path}, args...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C",
		"HOME=" + os.Getenv("HOME"), "GIT_TERMINAL_PROMPT=0",
		"GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_OPTIONAL_LOCKS=0",
	}
	return cmd
}

// Open binds a local checkout to one target branch.
// When branch is empty, Open auto-detects the local target branch from
// origin/HEAD, well-known local branches (main, master, develop), or HEAD.
func Open(ctx context.Context, path, branch string) (Repository, error) {
	branch = strings.TrimSpace(branch)
	r := Repository{Path: path, Branch: branch}
	root, e := r.git(ctx, "rev-parse", "--show-toplevel")
	if e != nil {
		return r, errors.New("репозиторий не найден")
	}
	r.Path = root
	if branch == "" {
		detected, err := r.detectTargetBranch(ctx)
		if err != nil {
			return r, err
		}
		branch = detected
		r.Branch = branch
	} else {
		if _, e = r.git(ctx, "check-ref-format", "--branch", branch); e != nil {
			return r, errors.New("некорректная ветка")
		}
		if _, e = r.Head(ctx, r.Branch); e != nil {
			// Git records the name of the initial branch before its first commit.
			ref, err := r.git(ctx, "symbolic-ref", "-q", "HEAD")
			if err != nil || ref != "refs/heads/"+branch {
				return r, e
			}
		}
	}
	r.Key = fmt.Sprintf("local-%x", sha256.Sum256([]byte(root+"\x00"+r.Branch)))
	return r, nil
}

func (r Repository) detectTargetBranch(ctx context.Context) (string, error) {
	if ref, err := r.git(ctx, "symbolic-ref", "-q", "refs/remotes/origin/HEAD"); err == nil {
		if candidate, ok := strings.CutPrefix(ref, "refs/remotes/origin/"); ok && candidate != "" {
			if r.validateLocalBranch(ctx, candidate) == nil {
				if _, err := r.Head(ctx, candidate); err == nil {
					return candidate, nil
				}
			}
		}
	}
	for _, candidate := range []string{"main", "master", "develop"} {
		if _, err := r.Head(ctx, candidate); err == nil {
			return candidate, nil
		}
	}
	if candidate, err := r.git(ctx, "symbolic-ref", "--short", "-q", "HEAD"); err == nil && candidate != "" {
		if r.validateLocalBranch(ctx, candidate) == nil {
			return candidate, nil
		}
	}
	return "", errors.New("локальная целевая ветка не определена")
}

// Demo creates the isolated sample repository on its first use.
func Demo(ctx context.Context, path string) (Repository, error) {
	r := Repository{"demo", path, "main"}
	if _, err := os.Stat(path); err == nil {
		root, e := r.git(ctx, "rev-parse", "--show-toplevel")
		physical, _ := filepath.EvalSymlinks(path)
		if e != nil || root != physical {
			return r, errors.New("каталог учебного Git занят")
		}
		return r, nil
	}
	if e := os.Mkdir(path, 0700); e != nil {
		return r, e
	}
	for _, args := range [][]string{{"init", "-b", "main", "--template="}, {"commit", "--allow-empty", "-m", "init: create example"}, {"switch", "-c", "export-csv"}} {
		if _, e := r.git(ctx, args...); e != nil {
			return r, e
		}
	}
	if e := os.WriteFile(filepath.Join(path, "export.csv"), []byte("period,orders,total\n2026-10,32,14400\n2026-11,41,18700\n"), 0600); e != nil {
		return r, e
	}
	for _, args := range [][]string{{"add", "--", "export.csv"}, {"commit", "-m", "feat: add monthly CSV example"}, {"switch", "main"}} {
		if _, e := r.git(ctx, args...); e != nil {
			return r, e
		}
	}
	return r, nil
}

// Head resolves the tip of a local branch.
func (r Repository) Head(ctx context.Context, branch string) (string, error) {
	h, e := r.git(ctx, "rev-parse", "--verify", "refs/heads/"+branch+"^{commit}")
	if e != nil {
		return "", gitOperationError{"локальная целевая ветка недоступна", e}
	}
	return h, nil
}

var shaPattern = regexp.MustCompile("^[0-9a-f]{40}([0-9a-f]{24})?$")

// CheckCommit accepts only full object IDs for commits in this repository.
func (r Repository) CheckCommit(ctx context.Context, sha string) error {
	if !shaPattern.MatchString(sha) {
		return errors.New("нужен полный SHA коммита")
	}
	h, e := r.git(ctx, "rev-parse", "--verify", sha+"^{commit}")
	if e != nil || h != sha {
		return gitOperationError{"не удалось подтвердить коммит в подключённом репозитории", e}
	}
	return nil
}

// Verify returns the observed target head if it includes the reviewed commit.
func (r Repository) Verify(ctx context.Context, sha string) (string, error) {
	if e := r.CheckCommit(ctx, sha); e != nil {
		return "", e
	}
	head, e := r.Head(ctx, r.Branch)
	if e != nil {
		return "", e
	}
	if _, e = r.git(ctx, "merge-base", "--is-ancestor", sha, head); e != nil {
		return "", errors.New("включение принятого коммита в " + r.Branch + " пока не подтверждено")
	}
	return head, nil
}
