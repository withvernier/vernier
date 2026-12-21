//go:build !unix

package acp

import (
	"errors"
	"os"
	"os/exec"
)

func configureProcAttr(_ *exec.Cmd) {}

func processGroupID(pid int) int {
	return pid
}

func terminateProcess(proc *os.Process, _ int) error {
	if proc == nil {
		return nil
	}
	err := proc.Signal(os.Interrupt)
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}

func processGroupAlive(_ int) bool {
	return false
}

func killProcess(proc *os.Process, _ int) error {
	if proc == nil {
		return nil
	}
	err := proc.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}
