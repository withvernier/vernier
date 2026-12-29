package pgops

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
	pgProcessAliveFn   = defaultProcessAlive
	pgProcessCommandFn = InspectProcessCommand
)

func defaultProcessAlive(pid int) error {
	return syscall.Kill(pid, 0)
}

// InspectProcessCommand returns ps command and arguments for process ownership checks.
func InspectProcessCommand(pid int) (comm, args string, err error) {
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

func isSocketReachable(socketDir string, logNonFatal func(string, error, ...error)) bool {
	sockPath := filepath.Join(socketDir, ".s.PGSQL."+localPGPort)
	conn, err := net.DialTimeout("unix", sockPath, 1500*time.Millisecond)
	if err != nil {
		return false
	}
	logNonFatal("crash_locks.close_pg_socket", conn.Close())
	return true
}

// PostmasterPIDInfo identifies the server and data directory recorded by PostgreSQL.
type PostmasterPIDInfo struct {
	PID     int
	DataDir string
}

// ParsePostmasterPID reads the first two lines of postmaster.pid.
func ParsePostmasterPID(raw []byte) (PostmasterPIDInfo, error) {
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) == "" {
		return PostmasterPIDInfo{}, errors.New("empty postmaster.pid")
	}
	pid, err := strconv.Atoi(strings.TrimSpace(lines[0]))
	if err != nil {
		return PostmasterPIDInfo{}, fmt.Errorf("invalid PID in postmaster.pid: %w", err)
	}
	info := PostmasterPIDInfo{PID: pid}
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

	if !IsPostgresCommand(comm, args) {
		return false, fmt.Sprintf("pid %d recycled by non-postgres process (%s)", pid, comm)
	}

	if argDataDir, ok := extractPostgresDataDirArg(args); ok {
		if !sameCanonicalPath(argDataDir, pgData) {
			return false, fmt.Sprintf("pid %d is postgres for another data dir (%s != %s)", pid, argDataDir, pgData)
		}
	}
	return true, fmt.Sprintf("pid %d is active postgres for %s", pid, pgData)
}

// IsPostgresCommand detects a PostgreSQL server command before any cleanup.
func IsPostgresCommand(comm, args string) bool {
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
				slog.Info(fmt.Sprintf("crash recovery: removed %d stale PostgreSQL socket lock file(s) in %s (no postmaster.pid)", removedSock, socketDir))
				return true, sockErr
			}
			return false, sockErr
		}
		return false, readErr
	}

	info, parseErr := ParsePostmasterPID(raw)
	if parseErr == nil {
		live, reason := isLivePostgresProcess(info.PID, pgData)
		if live {
			return false, nil
		}
		slog.Warn(fmt.Sprintf("crash recovery: removing stale %s (%s)", pidPath, reason))
	} else {
		slog.Warn(fmt.Sprintf("crash recovery: removing malformed %s (%v)", pidPath, parseErr))
	}

	if err := os.Remove(pidPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("remove stale postmaster.pid: %w", err)
	}
	removedSock, sockErr := removeStalePostgresSocketFiles(socketDir)
	if removedSock > 0 {
		slog.Info(fmt.Sprintf("crash recovery: removed %d stale PostgreSQL socket/lock file(s) in %s", removedSock, socketDir))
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
