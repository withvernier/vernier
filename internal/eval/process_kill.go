package eval

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	// defaultProcessKillGrace is the total grace window (within 3-5s) before
	// escalating from SIGINT/SIGTERM to SIGKILL for an eval process group.
	// This gives PostgreSQL 17 test clusters time to complete Fast Shutdown
	// and release their SysV shared memory segment via IPC_RMID.
	defaultProcessKillGrace = 4 * time.Second
	processKillPollInterval = 20 * time.Millisecond
	processKillWaitDelay    = 2 * time.Second
)

type processGroupKiller struct {
	grace        time.Duration
	pollInterval time.Duration
	kill         func(pgid int, sig syscall.Signal) error
	now          func() time.Time
	sleep        func(time.Duration)
}

func newProcessGroupKiller(grace time.Duration) processGroupKiller {
	if grace <= 0 {
		grace = defaultProcessKillGrace
	}
	return processGroupKiller{
		grace:        grace,
		pollInterval: processKillPollInterval,
		kill:         killProcessGroup,
		now:          time.Now,
		sleep:        time.Sleep,
	}
}

func killProcessGroup(pgid int, sig syscall.Signal) error {
	return syscall.Kill(-pgid, sig)
}

// configureProcessGroupCancel isolates cmd into its own process group and
// installs graceful process-group cancellation (SIGINT -> SIGTERM -> SIGKILL).
// The returned function reports whether cancellation interrupted a live process
// group due to context.DeadlineExceeded.
func configureProcessGroupCancel(ctx context.Context, cmd *exec.Cmd) func() bool {
	return configureProcessGroupCancelWithGrace(ctx, cmd, defaultProcessKillGrace)
}

func configureProcessGroupCancelWithGrace(ctx context.Context, cmd *exec.Cmd, grace time.Duration) func() bool {
	var deadlineInterrupted atomic.Bool
	killer := newProcessGroupKiller(grace)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil || cmd.Process.Pid <= 0 {
			return nil
		}
		err := killer.terminate(cmd.Process.Pid)
		if err == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			deadlineInterrupted.Store(true)
		}
		return err
	}
	cmd.WaitDelay = processKillWaitDelay
	return deadlineInterrupted.Load
}

// terminate sends SIGINT, then SIGTERM after a fraction of grace, and finally
// SIGKILL to -pgid if any member of the process group survives past grace.
// It returns os.ErrProcessDone if the process group was already gone on the
// initial signal.
func (k processGroupKiller) terminate(pgid int) error {
	if pgid <= 0 {
		return nil
	}
	grace := k.grace
	if grace <= 0 {
		grace = defaultProcessKillGrace
	}
	if k.pollInterval <= 0 {
		k.pollInterval = processKillPollInterval
	}
	if k.kill == nil {
		k.kill = killProcessGroup
	}
	if k.now == nil {
		k.now = time.Now
	}
	if k.sleep == nil {
		k.sleep = time.Sleep
	}

	if err := k.kill(pgid, syscall.SIGINT); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}

	start := k.now()
	sigintWait := grace / 4
	if k.waitExit(pgid, sigintWait) {
		return nil
	}

	if err := k.kill(pgid, syscall.SIGTERM); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}

	remaining := grace - k.now().Sub(start)
	if k.waitExit(pgid, remaining) {
		return nil
	}

	if err := k.kill(pgid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

func (k processGroupKiller) waitExit(pgid int, wait time.Duration) bool {
	if errors.Is(k.kill(pgid, 0), syscall.ESRCH) {
		return true
	}
	if wait <= 0 {
		return false
	}
	deadline := k.now().Add(wait)
	for {
		rem := deadline.Sub(k.now())
		if rem <= 0 {
			return errors.Is(k.kill(pgid, 0), syscall.ESRCH)
		}
		k.sleep(min(k.pollInterval, rem))
		if errors.Is(k.kill(pgid, 0), syscall.ESRCH) {
			return true
		}
	}
}
