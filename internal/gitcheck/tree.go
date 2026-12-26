package gitcheck

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

func runTreeGit(ctx context.Context, root string, extraEnv []string, args ...string) (string, error) {
	return runTreeGitWithInput(ctx, root, extraEnv, nil, args...)
}

func runTreeGitWithInput(ctx context.Context, root string, extraEnv []string, stdin io.Reader, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	fullArgs := append([]string{
		"-C", root,
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "core.fsmonitor=false",
	}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Stdin = stdin
	cmd.WaitDelay = 250 * time.Millisecond
	cmd.Env = append([]string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"HOME=" + os.Getenv("HOME"),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}, extraEnv...)
	out, err := cmd.Output()
	if err != nil && ctx.Err() != nil {
		return strings.TrimSpace(string(out)), ctx.Err()
	}
	return strings.TrimSpace(string(out)), err
}

// WorktreeTreeSHA computes the exact git write-tree SHA of the working tree at root
// using an isolated temporary GIT_INDEX_FILE so the checkout's real .git/index is untouched.
func WorktreeTreeSHA(ctx context.Context, root string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", errors.New("не указан каталог рабочего дерева")
	}
	top, err := runTreeGit(ctx, root, nil, "rev-parse", "--show-toplevel")
	if err != nil || top == "" {
		return "", errors.New("рабочий каталог не является Git-репозиторием")
	}

	tmpDir, err := os.MkdirTemp("", "ctx-tree-index-*")
	if err != nil {
		return "", fmt.Errorf("не удалось создать временный каталог индекса: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	indexEnv := []string{"GIT_INDEX_FILE=" + filepath.Join(tmpDir, "index")}

	// Seed the temporary index from HEAD when present (skip on unborn branch).
	if _, err := runTreeGit(ctx, top, nil, "rev-parse", "--verify", "HEAD^{tree}"); err == nil {
		if _, err := runTreeGit(ctx, top, indexEnv, "read-tree", "HEAD"); err != nil {
			return "", fmt.Errorf("не удалось прочитать дерево HEAD во временный индекс: %w", err)
		}
	}
	if _, err := runTreeGit(ctx, top, indexEnv, "add", "-A"); err != nil {
		return "", fmt.Errorf("не удалось проиндексировать рабочее дерево во временный индекс: %w", err)
	}
	treeSHA, err := runTreeGit(ctx, top, indexEnv, "write-tree")
	if err != nil || !shaPattern.MatchString(treeSHA) {
		return "", errors.New("не удалось вычислить tree_sha рабочего дерева")
	}
	return treeSHA, nil
}

// CommitTreeSHA returns the exact tree object SHA (commit^{tree}) for sha in dir.
func CommitTreeSHA(ctx context.Context, dir, sha string) (string, error) {
	dir = strings.TrimSpace(dir)
	sha = strings.TrimSpace(sha)
	if dir == "" {
		return "", errors.New("не указан каталог репозитория")
	}
	if !shaPattern.MatchString(sha) {
		return "", errors.New("нужен полный SHA коммита")
	}
	treeSHA, err := runTreeGit(ctx, dir, nil, "rev-parse", "--verify", sha+"^{tree}")
	if err != nil || !shaPattern.MatchString(treeSHA) {
		return "", errors.New("не удалось получить tree_sha коммита")
	}
	return treeSHA, nil
}

// CommitTreeSHA returns the exact tree object SHA (commit^{tree}) for sha in this repository.
func (r Repository) CommitTreeSHA(ctx context.Context, sha string) (string, error) {
	sha = strings.TrimSpace(sha)
	if !shaPattern.MatchString(sha) {
		return "", errors.New("нужен полный SHA коммита")
	}
	treeSHA, err := r.git(ctx, "rev-parse", "--verify", sha+"^{tree}")
	if err != nil || !shaPattern.MatchString(treeSHA) {
		return "", errors.New("не удалось получить tree_sha коммита")
	}
	return treeSHA, nil
}

// resolveDiffObject resolves a short or full Git SHA to a full commit or tree OID.
// It returns (oid, isCommit, err). Blobs and unknown objects are rejected.
func (r Repository) resolveDiffObject(ctx context.Context, sha string) (string, bool, error) {
	if oid, err := r.git(ctx, "rev-parse", "--verify", sha+"^{commit}"); err == nil && shaPattern.MatchString(oid) {
		return oid, true, nil
	}
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	if oid, err := r.git(ctx, "rev-parse", "--verify", sha+"^{tree}"); err == nil && shaPattern.MatchString(oid) {
		return oid, false, nil
	}
	return "", false, errors.New("объект не найден в репозитории")
}

// DiffFileBlobs returns a map of changed repository-relative paths to their full Git blob OIDs
// at head (or the all-zero null OID for deleted paths) for base..head, supporting both commits
// and tree objects. When base is empty, head must be a commit and its single-commit diff is used.
// When base and head resolve to the same object, an empty map is returned.
func (r Repository) DiffFileBlobs(ctx context.Context, base, head string) (map[string]string, error) {
	head = strings.TrimSpace(head)
	base = strings.TrimSpace(base)
	if !shortOrFullSHAPattern.MatchString(head) {
		return nil, errors.New("некорректный SHA объекта head")
	}
	if base != "" && !shortOrFullSHAPattern.MatchString(base) {
		return nil, errors.New("некорректный SHA объекта base")
	}

	resolvedHead, headIsCommit, err := r.resolveDiffObject(ctx, head)
	if err != nil {
		return nil, errors.New("объект head не найден в репозитории")
	}
	resolvedBase := ""
	if base != "" {
		rb, _, err := r.resolveDiffObject(ctx, base)
		if err != nil {
			return nil, errors.New("базовый объект не найден в репозитории")
		}
		resolvedBase = rb
		if resolvedBase == resolvedHead {
			return map[string]string{}, nil
		}
	} else if !headIsCommit {
		return nil, errors.New("для сравнения дерева требуется указать базовый объект base")
	}

	var args []string
	if resolvedBase != "" {
		args = []string{
			"diff", "--raw", "--no-abbrev", "--full-index", "--no-renames", "-z",
			"--no-ext-diff", "--no-textconv", "--no-relative", "--no-color", "--ignore-submodules=none",
			resolvedBase, resolvedHead, "--",
		}
	} else {
		args = []string{
			"diff-tree", "--root", "-m", "--first-parent", "--no-commit-id", "-r",
			"--raw", "--no-abbrev", "--full-index", "--no-renames", "-z",
			"--no-ext-diff", "--no-textconv", "--no-relative", "--no-color", "--ignore-submodules=none",
			resolvedHead, "--",
		}
	}
	raw, err := r.gitRaw(ctx, args...)
	if err != nil {
		return nil, errors.New("не удалось прочитать список blob OID в Git")
	}
	return parseRawDiffFileBlobs(raw)
}

func parseRawDiffFileBlobs(raw []byte) (map[string]string, error) {
	blobs := map[string]string{}
	for rest := string(raw); rest != ""; {
		header, tail, okHeader := strings.Cut(rest, "\x00")
		name, next, okPath := strings.Cut(tail, "\x00")
		fields := strings.Fields(header)
		if !okHeader || !okPath || len(fields) != 5 || !strings.HasPrefix(header, ":") ||
			!shaPattern.MatchString(fields[2]) || !shaPattern.MatchString(fields[3]) ||
			name == "" || !utf8.ValidString(name) {
			return nil, errors.New("не удалось разобрать список blob OID из Git")
		}
		blobs[name] = fields[3]
		rest = next
	}
	return blobs, nil
}
