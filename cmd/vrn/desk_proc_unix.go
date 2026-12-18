//go:build !windows

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func configureDetachedDeskCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func signalDeskPID(pid int) error {
	err := syscall.Kill(pid, syscall.SIGTERM)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func findDeskPIDsOnPort(ctx context.Context, port int) ([]int, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	cmd := exec.CommandContext(probeCtx, "lsof", "-nP", fmt.Sprintf("-iTCP:%d", port), "-sTCP:LISTEN", "-t")
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			if !isPortListening(port) {
				return nil, errDeskNotRunning
			}
			return nil, fmt.Errorf("не удалось определить PID процесса на порту %d: утилита lsof не найдена", port)
		}
		if strings.TrimSpace(string(out)) == "" {
			return nil, errDeskNotRunning
		}
	}

	selfPID := os.Getpid()
	var deskPIDs []int
	var otherPIDs []int
	seen := map[int]bool{}
	for line := range strings.SplitSeq(string(out), "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		pid, convErr := strconv.Atoi(s)
		if convErr != nil || pid <= 0 || pid == selfPID || seen[pid] {
			continue
		}
		seen[pid] = true
		if isDeskProcess(probeCtx, pid) {
			deskPIDs = append(deskPIDs, pid)
		} else {
			otherPIDs = append(otherPIDs, pid)
		}
	}
	if len(deskPIDs) > 0 {
		return deskPIDs, nil
	}
	if len(otherPIDs) > 0 {
		return nil, fmt.Errorf("порт %d занят процессом (PID %v), который не является vrn-desk", port, otherPIDs)
	}
	return nil, errDeskNotRunning
}

func isDeskProcess(ctx context.Context, pid int) bool {
	cmd := exec.CommandContext(ctx, "ps", "-p", strconv.Itoa(pid), "-o", "args=")
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	return strings.Contains(strings.TrimSpace(string(out)), "vrn-desk")
}

func isPortListening(port int) bool {
	conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), 150*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
