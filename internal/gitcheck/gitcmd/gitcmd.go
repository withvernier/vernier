// Package gitcmd provides low-level, isolated Git command execution and
// commit/branch verification primitives shared by gitcheck subpackages.
package gitcmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// DefaultTimeout is the default deadline applied to local Git commands.
const DefaultTimeout = 4 * time.Second

// SHAPattern matches full SHA-1 (40 hex) and SHA-256 (64 hex) Git object IDs.
var SHAPattern = regexp.MustCompile("^[0-9a-f]{40}([0-9a-f]{24})?$")

var (
	ErrMissingLocalBranch = errors.New("не указана локальная ветка")
	ErrInvalidLocalBranch = errors.New("некорректное имя локальной ветки")
	ErrNoMergeBase        = errors.New("no merge base")
)

// Repo holds the minimal local checkout coordinates used by gitcheck subpackages.
type Repo struct {
	Key     string
	Path    string
	Branch  string
	Timeout time.Duration
}

// EffectiveTimeout returns the configured command timeout or DefaultTimeout.
func (r Repo) EffectiveTimeout() time.Duration {
	if r.Timeout > 0 {
		return r.Timeout
	}
	return DefaultTimeout
}

func (r Repo) timeout() time.Duration {
	return r.EffectiveTimeout()
}

// OpError keeps the process error available to callers and uses
// stable, user-facing diagnostics without including stderr.
type OpError struct {
	Operation string
	Cause     error
}

func (e OpError) Unwrap() error { return e.Cause }

func (e OpError) Error() string {
	var exitErr *exec.ExitError
	var startErr *os.PathError
	switch {
	case errors.Is(e.Cause, context.DeadlineExceeded):
		return e.Operation + ": таймаут Git"
	case errors.Is(e.Cause, context.Canceled):
		return e.Operation + ": запуск Git отменён"
	case errors.Is(e.Cause, exec.ErrNotFound):
		return e.Operation + ": исполняемый файл Git недоступен"
	case errors.Is(e.Cause, ErrInvalidLocalBranch):
		return e.Operation + ": " + ErrInvalidLocalBranch.Error()
	case errors.Is(e.Cause, ErrMissingLocalBranch):
		return e.Operation + ": " + ErrMissingLocalBranch.Error()
	case errors.As(e.Cause, &exitErr), errors.As(e.Cause, &startErr), errors.Is(e.Cause, exec.ErrWaitDelay):
		return e.Operation + ": сбой процесса Git"
	default:
		return e.Operation
	}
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

// CommandOutput runs cmd with bounded WaitDelay and propagates context cancellation cleanly.
func CommandOutput(ctx context.Context, cmd *exec.Cmd) ([]byte, error) {
	cmd.WaitDelay = 250 * time.Millisecond
	out, err := cmd.Output()
	if err != nil && ctx.Err() != nil {
		return out, ctx.Err()
	}
	return out, err
}

// Run executes an isolated Git command with the configured timeout and trims stdout.
func (r Repo) Run(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout())
	defer cancel()
	cmd := r.Command(ctx, append([]string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "core.fsmonitor=false",
		"-c", "user.name=Vernier Demo",
		"-c", "user.email=demo@example.invalid",
	}, args...)...)
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := CommandOutput(ctx, cmd)
	return strings.TrimSpace(string(out)), err
}

// Raw executes an isolated Git command with a 10-second timeout and returns raw stdout bytes.
func (r Repo) Raw(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := r.IsolatedCommand(ctx, args...)
	return cmd.Output()
}

// Blob reads one file blob from a Git revision.
func (r Repo) Blob(ctx context.Context, rev, path string) ([]byte, error) {
	out, err := r.Raw(ctx, "cat-file", "blob", rev+":"+path)
	if err != nil {
		return nil, fmt.Errorf("не удалось прочитать %s из коммита %s", path, rev)
	}
	return out, nil
}

// Pipe streams stdout of the left Git command directly into stdin of the right Git command.
func (r Repo) Pipe(ctx context.Context, leftArgs, rightArgs []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout())
	defer cancel()

	pr, pw, err := os.Pipe()
	if err != nil {
		return "", err
	}

	left := r.IsolatedCommand(ctx, leftArgs...)
	right := r.IsolatedCommand(ctx, rightArgs...)

	var out bytes.Buffer
	left.Stdout = pw
	right.Stdin = pr
	right.Stdout = &out

	if err := left.Start(); err != nil {
		_ = pw.Close()
		_ = pr.Close()
		return "", err
	}
	_ = pw.Close()

	if err := right.Start(); err != nil {
		_ = pr.Close()
		_ = left.Wait()
		return "", err
	}
	_ = pr.Close()

	leftErr := left.Wait()
	rightErr := right.Wait()
	if leftErr != nil {
		return "", leftErr
	}
	if rightErr != nil {
		return "", rightErr
	}
	return strings.TrimSpace(out.String()), nil
}

// DirRaw executes an isolated Git command in an arbitrary directory without trimming stdout.
func DirRaw(ctx context.Context, dir string, args ...string) (string, error) {
	if dir == "" {
		return "", errors.New("не задан каталог Git")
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
	return string(out), err
}

// Head resolves the tip commit SHA of a local branch.
func (r Repo) Head(ctx context.Context, branch string) (string, error) {
	h, e := r.Run(ctx, "rev-parse", "--verify", "refs/heads/"+branch+"^{commit}")
	if e != nil {
		return "", OpError{Operation: "локальная целевая ветка недоступна", Cause: e}
	}
	return h, nil
}

// CheckCommit verifies that sha is a full commit object ID present in this repository.
func (r Repo) CheckCommit(ctx context.Context, sha string) error {
	if !SHAPattern.MatchString(sha) {
		return errors.New("нужен полный SHA коммита")
	}
	h, e := r.Run(ctx, "rev-parse", "--verify", sha+"^{commit}")
	if e != nil || h != sha {
		return OpError{Operation: "не удалось подтвердить коммит в подключённом репозитории", Cause: e}
	}
	return nil
}

// CommitTreeSHA returns the exact tree object SHA (commit^{tree}) for sha.
func (r Repo) CommitTreeSHA(ctx context.Context, sha string) (string, error) {
	sha = strings.TrimSpace(sha)
	if !SHAPattern.MatchString(sha) {
		return "", errors.New("нужен полный SHA коммита")
	}
	treeSHA, err := r.Run(ctx, "rev-parse", "--verify", sha+"^{tree}")
	if err != nil || !SHAPattern.MatchString(treeSHA) {
		return "", errors.New("не удалось получить tree_sha коммита")
	}
	return treeSHA, nil
}

// Contains reports whether base is an ancestor of head.
func (r Repo) Contains(ctx context.Context, base, head string) bool {
	if !SHAPattern.MatchString(base) || !SHAPattern.MatchString(head) {
		return false
	}
	_, err := r.Run(ctx, "merge-base", "--is-ancestor", base, head)
	return err == nil
}

// IsAncestor checks whether ancestorSHA is an ancestor of descendantSHA,
// distinguishing exit code 1 (not ancestor) from Git execution errors.
func (r Repo) IsAncestor(ctx context.Context, ancestorSHA, descendantSHA string) (bool, error) {
	_, err := r.Run(ctx, "merge-base", "--is-ancestor", ancestorSHA, descendantSHA)
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

// IsCommitAncestor validates both full commit SHAs and checks ancestry.
func (r Repo) IsCommitAncestor(ctx context.Context, ancestor, descendant string) (bool, error) {
	if !SHAPattern.MatchString(ancestor) || !SHAPattern.MatchString(descendant) {
		return false, errors.New("некорректный SHA коммита")
	}
	return r.IsAncestor(ctx, ancestor, descendant)
}

// MergeBase returns the common ancestor commit SHA of targetSHA and branchSHA,
// or ErrNoMergeBase when the two histories have no merge base.
func (r Repo) MergeBase(ctx context.Context, targetSHA, branchSHA string) (string, error) {
	mb, err := r.Run(ctx, "merge-base", targetSHA, branchSHA)
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return "", ErrNoMergeBase
		}
		return "", err
	}
	if !SHAPattern.MatchString(mb) {
		return "", errors.New("invalid merge-base sha")
	}
	return mb, nil
}

// ValidateLocalBranch verifies that branch is a valid local branch name.
func (r Repo) ValidateLocalBranch(ctx context.Context, branch string) error {
	if strings.TrimSpace(branch) == "" {
		return ErrMissingLocalBranch
	}
	if branch == "@" || branch == "HEAD" || strings.ContainsRune(branch, 0) || strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "refs/") {
		return ErrInvalidLocalBranch
	}
	if _, err := r.Run(ctx, "check-ref-format", "refs/heads/"+branch); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return ErrInvalidLocalBranch
		}
		return OpError{Operation: "не удалось проверить имя локальной ветки", Cause: err}
	}
	return nil
}

// CommonDir resolves the absolute Git common directory for this repository.
func (r Repo) CommonDir(ctx context.Context) (string, error) {
	common, err := r.Run(ctx, "rev-parse", "--git-common-dir")
	if err != nil || common == "" {
		return "", errors.New("не удалось определить общий каталог Git")
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(r.Path, common)
	}
	return filepath.Clean(common), nil
}
