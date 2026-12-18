package gitcheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func runTreeGit(ctx context.Context, root string, extraEnv []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	fullArgs := append([]string{
		"-C", root,
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "core.fsmonitor=false",
	}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Env = append([]string{
		"PATH=" + os.Getenv("PATH"),
		"LC_ALL=C",
		"HOME=" + os.Getenv("HOME"),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}, extraEnv...)
	out, err := cmd.Output()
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
