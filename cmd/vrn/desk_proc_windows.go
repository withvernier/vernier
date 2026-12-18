//go:build windows

package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"time"
)

func configureDetachedDeskCmd(_ *exec.Cmd) {}

func signalDeskPID(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}

func findDeskPIDsOnPort(_ context.Context, port int) ([]int, error) {
	if !isPortListening(port) {
		return nil, errDeskNotRunning
	}
	return nil, fmt.Errorf("автоматическая остановка vrn-desk на порту %d не поддерживается на Windows; остановите процесс вручную", port)
}

func isPortListening(port int) bool {
	conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), 150*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
