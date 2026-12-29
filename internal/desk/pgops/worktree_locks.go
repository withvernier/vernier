package pgops

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var GitActiveProcessCheckFn = defaultIsGitProcessActiveOnPath

// WriteFileAtomicDurable atomically writes data to path and fsyncs both file and parent directory.
func WriteFileAtomicDurable(path string, data []byte, perm os.FileMode) error {
	return WriteFileDurable(path, data, perm)
}

// SyncDirBestEffort fsyncs dir while ignoring unsupported directory sync errno values.
func SyncDirBestEffort(dir string) error {
	return SyncDirDurable(dir)
}

// cleanOrphanedWorktreeIndexLocks checks .git/worktrees/*/index.lock for each
// configured repository and safely removes orphaned lock files belonging to
// coordinator worktrees when they are older than startedBefore and no active
// git process is operating on that worktree/lock path.
func CleanOrphanedWorktreeIndexLocks(repoPaths []string, startedBefore time.Time) ([]string, error) {
	var removed []string
	var firstErr error

	seen := make(map[string]struct{}, len(repoPaths))
	for _, repoPath := range repoPaths {
		repoPath = strings.TrimSpace(repoPath)
		if repoPath == "" {
			continue
		}
		absRepo, err := filepath.Abs(repoPath)
		if err == nil {
			repoPath = absRepo
		}
		if _, dup := seen[repoPath]; dup {
			continue
		}
		seen[repoPath] = struct{}{}

		worktreesDir := resolveGitWorktreesAdminDir(repoPath)
		if worktreesDir == "" {
			continue
		}
		entries, err := os.ReadDir(worktreesDir)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) && firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			wtAdminDir := filepath.Join(worktreesDir, entry.Name())
			wtPath := readWorktreePathFromAdminDir(wtAdminDir)
			if !isCoordinatorWorktreeEntry(repoPath, entry.Name(), wtPath) {
				continue
			}
			lockPath := filepath.Join(wtAdminDir, "index.lock")
			info, err := os.Lstat(lockPath)
			if err != nil {
				continue
			}
			if !info.Mode().IsRegular() {
				continue
			}
			if !info.ModTime().Before(startedBefore) {
				continue
			}
			if GitActiveProcessCheckFn(wtPath, lockPath, entry.Name()) {
				slog.Info(fmt.Sprintf("crash recovery: keeping %s because an active git process uses this worktree", lockPath))
				continue
			}
			if err := os.Remove(lockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			slog.Warn(fmt.Sprintf("crash recovery: removed orphaned coordinator worktree lock %s (mtime=%s)", lockPath, info.ModTime().UTC().Format(time.RFC3339)))
			removed = append(removed, lockPath)
		}
	}
	return removed, firstErr
}

func resolveGitWorktreesAdminDir(repoPath string) string {
	dotGit := filepath.Join(repoPath, ".git")
	info, err := os.Lstat(dotGit)
	if err != nil {
		return ""
	}
	if info.IsDir() {
		return filepath.Join(dotGit, "worktrees")
	}
	// If .git is a gitdir pointer file (e.g. repoPath itself is a worktree),
	// resolve commondir to avoid touching unrelated structures.
	raw, err := os.ReadFile(dotGit)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(line, "gitdir:") {
		return ""
	}
	gitDir := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(repoPath, gitDir)
	}
	commonRaw, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return ""
	}
	commonDir := strings.TrimSpace(string(commonRaw))
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(gitDir, commonDir)
	}
	return filepath.Join(filepath.Clean(commonDir), "worktrees")
}

func readWorktreePathFromAdminDir(wtAdminDir string) string {
	raw, err := os.ReadFile(filepath.Join(wtAdminDir, "gitdir"))
	if err != nil {
		return ""
	}
	target := strings.TrimSpace(string(raw))
	if target == "" {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(wtAdminDir, target)
	}
	target = filepath.Clean(target)
	if filepath.Base(target) == ".git" {
		return filepath.Dir(target)
	}
	return target
}

func isCoordinatorWorktreeEntry(repoPath, entryName, wtPath string) bool {
	if wtPath != "" {
		if !strings.HasPrefix(filepath.Base(wtPath), "coord-") {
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
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") || strings.Contains(rel, string(filepath.Separator)) {
			return false
		}
		return strings.HasPrefix(rel, "coord-")
	}
	return strings.HasPrefix(entryName, "coord-")
}

func defaultIsGitProcessActiveOnPath(wtPath, lockPath, entryName string) bool {
	if isPathOpenByGit(lockPath) {
		return true
	}
	return isGitCommandActiveInPS(wtPath, lockPath, entryName)
}

func isPathOpenByGit(lockPath string) bool {
	if strings.TrimSpace(lockPath) == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lsof", "-c", "git", "--", lockPath).Output()
	if err != nil {
		// lsof exits with status 1 when no process has the file open.
		return false
	}
	return len(strings.TrimSpace(string(out))) > 0
}

func isGitCommandActiveInPS(wtPath, lockPath, entryName string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-ax", "-o", "comm=,args=").Output()
	if err != nil {
		// If ps fails unexpectedly, fail closed so we do not remove a lock under a live git process.
		return true
	}
	var needles []string
	if wtPath != "" {
		needles = append(needles, wtPath)
		if resolved, err := filepath.EvalSymlinks(wtPath); err == nil && resolved != wtPath {
			needles = append(needles, resolved)
		}
	}
	if lockPath != "" {
		needles = append(needles, lockPath)
	}
	if entryName != "" {
		needles = append(needles, filepath.Join(".worktrees", entryName))
		needles = append(needles, filepath.Join("worktrees", entryName))
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		commBase := strings.ToLower(filepath.Base(fields[0]))
		if commBase != "git" && !strings.HasPrefix(commBase, "git-") {
			continue
		}
		for _, needle := range needles {
			if needle != "" && strings.Contains(line, needle) {
				return true
			}
		}
	}
	return false
}
