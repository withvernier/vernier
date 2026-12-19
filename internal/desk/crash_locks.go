package desk

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Process inspection hooks for deterministic crash-recovery testing.
var (
	pgProcessAliveFn         = defaultProcessAlive
	pgProcessCommandFn       = defaultInspectProcessCommand
	gitActiveProcessCheckFn  = defaultIsGitProcessActiveOnPath
	pgSocketReachableCheckFn = defaultIsPostgresSocketReachable
)

// writeFileAtomicDurable writes data to a temporary file in the target directory,
// fsyncs the file, atomically renames it into place, and fsyncs the parent directory.
// This prevents zero-length or truncated config files after sudden power loss.
func writeFileAtomicDurable(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-"+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			logNonFatalErr("crash_locks.remove_tmp", os.Remove(tmpPath), os.ErrNotExist)
		}
	}()

	if err := tmp.Chmod(perm); err != nil {
		logNonFatalErr("crash_locks.close_tmp", tmp.Close())
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		logNonFatalErr("crash_locks.close_tmp", tmp.Close())
		return err
	}
	if err := tmp.Sync(); err != nil {
		logNonFatalErr("crash_locks.close_tmp", tmp.Close())
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	if err := syncDirBestEffort(dir); err != nil {
		return err
	}
	return nil
}

func syncDirBestEffort(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open dir %s for sync: %w", dir, err)
	}
	syncErr := d.Sync()
	closeErr := d.Close()
	if syncErr != nil {
		logNonFatalErr("crash_locks.close_dir", closeErr)
		if errors.Is(syncErr, syscall.EINVAL) || errors.Is(syncErr, syscall.ENOTSUP) || errors.Is(syncErr, syscall.EBADF) {
			return nil
		}
		return fmt.Errorf("sync dir %s: %w", dir, syncErr)
	}
	return closeErr
}

func defaultProcessAlive(pid int) error {
	return syscall.Kill(pid, 0)
}

func defaultInspectProcessCommand(pid int) (comm, args string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-p", strconv.Itoa(pid), "-o", "comm=").Output()
	if err != nil {
		return "", "", err
	}
	comm = strings.TrimSpace(string(out))

	argsOut, err := exec.CommandContext(ctx, "ps", "-p", strconv.Itoa(pid), "-o", "args=").Output()
	if err != nil {
		return comm, "", err
	}
	args = strings.TrimSpace(string(argsOut))
	return comm, args, nil
}

func defaultIsPostgresSocketReachable(socketDir string) bool {
	sockPath := filepath.Join(socketDir, ".s.PGSQL."+localPGPort)
	conn, err := net.DialTimeout("unix", sockPath, 1500*time.Millisecond)
	if err != nil {
		return false
	}
	logNonFatalErr("crash_locks.close_pg_socket", conn.Close())
	return true
}

type postmasterPIDInfo struct {
	PID     int
	DataDir string
}

func parsePostmasterPID(raw []byte) (postmasterPIDInfo, error) {
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) == "" {
		return postmasterPIDInfo{}, errors.New("empty postmaster.pid")
	}
	pid, err := strconv.Atoi(strings.TrimSpace(lines[0]))
	if err != nil {
		return postmasterPIDInfo{}, fmt.Errorf("invalid PID in postmaster.pid: %w", err)
	}
	info := postmasterPIDInfo{PID: pid}
	if len(lines) > 1 {
		info.DataDir = strings.TrimSpace(lines[1])
	}
	return info, nil
}

// isLivePostgresProcess reports whether pid is currently running as a PostgreSQL
// server process for pgData. It guards against OS PID recycling after a hard reboot
// while failing closed if the process looks like a live postgres instance for pgData.
func isLivePostgresProcess(pid int, pgData string) (live bool, reason string) {
	if pid <= 0 {
		return false, fmt.Sprintf("invalid pid %d", pid)
	}
	err := pgProcessAliveFn(pid)
	if errors.Is(err, syscall.ESRCH) {
		return false, fmt.Sprintf("pid %d is not running (ESRCH)", pid)
	}
	if errors.Is(err, syscall.EPERM) {
		return false, fmt.Sprintf("pid %d belongs to another user (EPERM)", pid)
	}
	if err != nil {
		// Unexpected error: fail closed so we never delete a live postmaster.pid.
		return true, fmt.Sprintf("unable to verify pid %d: %v", pid, err)
	}

	comm, args, cmdErr := pgProcessCommandFn(pid)
	if cmdErr != nil {
		// Re-check if the process exited between kill(0) and ps.
		if errors.Is(pgProcessAliveFn(pid), syscall.ESRCH) {
			return false, fmt.Sprintf("pid %d exited during inspection", pid)
		}
		return true, fmt.Sprintf("unable to inspect command for pid %d: %v", pid, cmdErr)
	}
	if comm == "" && args == "" {
		if errors.Is(pgProcessAliveFn(pid), syscall.ESRCH) {
			return false, fmt.Sprintf("pid %d exited during inspection", pid)
		}
		return true, fmt.Sprintf("empty process info for pid %d", pid)
	}

	if !isPostgresCommand(comm, args) {
		return false, fmt.Sprintf("pid %d recycled by non-postgres process (%s)", pid, comm)
	}

	if argDataDir, ok := extractPostgresDataDirArg(args); ok {
		if !sameCanonicalPath(argDataDir, pgData) {
			return false, fmt.Sprintf("pid %d is postgres for another data dir (%s != %s)", pid, argDataDir, pgData)
		}
	}
	return true, fmt.Sprintf("pid %d is active postgres for %s", pid, pgData)
}

func isPostgresCommand(comm, args string) bool {
	checkToken := func(tok string) bool {
		tok = strings.TrimSpace(tok)
		tok = strings.TrimLeft(tok, "-")
		if tok == "" {
			return false
		}
		base := strings.ToLower(filepath.Base(tok))
		return base == "postgres" || base == "postmaster"
	}
	if checkToken(comm) {
		return true
	}
	fields := strings.Fields(args)
	if len(fields) > 0 && checkToken(fields[0]) {
		return true
	}
	return false
}

func extractPostgresDataDirArg(args string) (string, bool) {
	fields := strings.Fields(args)
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if f == "-D" && i+1 < len(fields) {
			return fields[i+1], true
		}
		if strings.HasPrefix(f, "-D") && len(f) > 2 {
			return f[2:], true
		}
		if strings.HasPrefix(f, "--data-directory=") {
			return strings.TrimPrefix(f, "--data-directory="), true
		}
		if f == "--data-directory" && i+1 < len(fields) {
			return fields[i+1], true
		}
	}
	return "", false
}

func sameCanonicalPath(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA == nil {
		a = absA
	}
	if errB == nil {
		b = absB
	}
	if evalA, err := filepath.EvalSymlinks(a); err == nil {
		a = evalA
	}
	if evalB, err := filepath.EvalSymlinks(b); err == nil {
		b = evalB
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// cleanupStalePostgresLocks inspects postmaster.pid in pgData and removes stale
// postmaster.pid and .s.PGSQL.* lock/socket files in socketDir when the recorded
// PID is dead or recycled by a non-postgres (or different-cluster) process.
// Removing these stale locks lets PostgreSQL 17 perform automatic WAL crash recovery on start.
func cleanupStalePostgresLocks(pgData, socketDir string) (cleaned bool, err error) {
	pidPath := filepath.Join(pgData, "postmaster.pid")
	raw, readErr := os.ReadFile(pidPath)
	if readErr != nil {
		if errors.Is(readErr, os.ErrNotExist) {
			removedSock, sockErr := removeStalePostgresSocketFiles(socketDir)
			if removedSock > 0 {
				log.Printf("crash recovery: removed %d stale PostgreSQL socket lock file(s) in %s (no postmaster.pid)", removedSock, socketDir)
				return true, sockErr
			}
			return false, sockErr
		}
		return false, readErr
	}

	info, parseErr := parsePostmasterPID(raw)
	if parseErr == nil {
		live, reason := isLivePostgresProcess(info.PID, pgData)
		if live {
			return false, nil
		}
		log.Printf("crash recovery: removing stale %s (%s)", pidPath, reason)
	} else {
		log.Printf("crash recovery: removing malformed %s (%v)", pidPath, parseErr)
	}

	if err := os.Remove(pidPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("remove stale postmaster.pid: %w", err)
	}
	removedSock, sockErr := removeStalePostgresSocketFiles(socketDir)
	if removedSock > 0 {
		log.Printf("crash recovery: removed %d stale PostgreSQL socket/lock file(s) in %s", removedSock, socketDir)
	}
	return true, sockErr
}

func removeStalePostgresSocketFiles(socketDir string) (int, error) {
	if strings.TrimSpace(socketDir) == "" {
		return 0, nil
	}
	entries, err := os.ReadDir(socketDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	removed := 0
	var firstErr error
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, ".s.PGSQL.") {
			continue
		}
		if entry.IsDir() {
			continue
		}
		full := filepath.Join(socketDir, name)
		if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		removed++
	}
	return removed, firstErr
}

// cleanOrphanedWorktreeIndexLocks checks .git/worktrees/*/index.lock for each
// configured repository and safely removes orphaned lock files belonging to
// coordinator worktrees when they are older than startedBefore and no active
// git process is operating on that worktree/lock path.
func cleanOrphanedWorktreeIndexLocks(repoPaths []string, startedBefore time.Time) ([]string, error) {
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
			if gitActiveProcessCheckFn(wtPath, lockPath, entry.Name()) {
				log.Printf("crash recovery: keeping %s because an active git process uses this worktree", lockPath)
				continue
			}
			if err := os.Remove(lockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			log.Printf("crash recovery: removed orphaned coordinator worktree lock %s (mtime=%s)", lockPath, info.ModTime().UTC().Format(time.RFC3339))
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
