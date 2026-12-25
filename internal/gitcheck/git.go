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
	"strings"

	"vernier/internal/gitcheck/gitcmd"
)

// Repository identifies one checkout and target branch.
type Repository struct{ Key, Path, Branch string }

// CmdRepo holds the minimal local checkout coordinates used by low-level Git helpers.
type CmdRepo = gitcmd.Repo

// DefaultGitTimeout is the default deadline applied to local Git commands.
const DefaultGitTimeout = gitcmd.DefaultTimeout

// SHAPattern matches full SHA-1 (40 hex) and SHA-256 (64 hex) Git object IDs.
var SHAPattern = gitcmd.SHAPattern

var gitCommandTimeout = gitcmd.DefaultTimeout

var shaPattern = gitcmd.SHAPattern

var (
	gitDirRaw    = gitcmd.DirRaw
	validPath    = gitcmd.ValidPath
	isGitEntry   = gitcmd.IsGitEntry
	hasNestedGit = gitcmd.HasNestedGit
)

// DirRaw executes an isolated Git command in an arbitrary directory without trimming stdout.
func DirRaw(ctx context.Context, dir string, args ...string) (string, error) {
	return gitcmd.DirRaw(ctx, dir, args...)
}

// ValidPath validates a repository-relative path against traversal, control characters, and .git segments.
func ValidPath(name string) bool {
	return gitcmd.ValidPath(name)
}

func (r Repository) cmd() gitcmd.Repo {
	return gitcmd.Repo{
		Key:     r.Key,
		Path:    r.Path,
		Branch:  r.Branch,
		Timeout: gitCommandTimeout,
	}
}

func (r Repository) git(ctx context.Context, args ...string) (string, error) {
	return r.cmd().Run(ctx, args...)
}

func (r Repository) gitRaw(ctx context.Context, args ...string) ([]byte, error) {
	return r.cmd().Raw(ctx, args...)
}

func (r Repository) gitCommand(ctx context.Context, args ...string) *exec.Cmd {
	return r.cmd().Command(ctx, args...)
}

func (r Repository) validateLocalBranch(ctx context.Context, branch string) error {
	return r.cmd().ValidateLocalBranch(ctx, branch)
}

func (r Repository) isAncestor(ctx context.Context, ancestorSHA, descendantSHA string) (bool, error) {
	return r.cmd().IsAncestor(ctx, ancestorSHA, descendantSHA)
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
	return r.cmd().Head(ctx, branch)
}

// CheckCommit accepts only full object IDs for commits in this repository.
func (r Repository) CheckCommit(ctx context.Context, sha string) error {
	return r.cmd().CheckCommit(ctx, sha)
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
