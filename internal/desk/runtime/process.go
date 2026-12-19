package runtime

import (
	"context"
	"errors"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"vernier/internal/desk/deskkit"
)

const (
	StatusRunning = "running"
	StatusExited  = "exited"
	StatusStopped = "stopped"
	StatusFailed  = "failed"
	defaultGrace  = 2 * time.Second
)

// RunnerSession is a read-only snapshot of a Desk-launched CLI agent process.
type RunnerSession struct {
	ID        string     `json:"id"`
	Preset    string     `json:"preset"`
	TaskID    string     `json:"task_id"`
	TaskKey   string     `json:"task_key"`
	Part      string     `json:"part"`
	RunID     int64      `json:"run_id"`
	Holder    string     `json:"holder"`
	Branch    string     `json:"branch"`
	Worktree  string     `json:"worktree"`
	BaseSHA   string     `json:"base_sha"`
	Status    string     `json:"status"`
	PID       int        `json:"pid,omitempty"`
	ExitCode  *int       `json:"exit_code,omitempty"`
	Error     string     `json:"error,omitempty"`
	LogTail   string     `json:"log_tail,omitempty"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

type runnerProcess struct {
	mu            sync.Mutex
	session       RunnerSession
	logBuf        *LogBuffer
	cmd           *exec.Cmd
	cancel        context.CancelFunc
	pgid          int
	grace         time.Duration
	stopRequested bool
	done          chan struct{}
}

func (rp *runnerProcess) snapshot() RunnerSession {
	rp.mu.Lock()
	defer rp.mu.Unlock()
	snap := rp.session
	if snap.ExitCode != nil {
		v := *snap.ExitCode
		snap.ExitCode = &v
	}
	if snap.EndedAt != nil {
		t := *snap.EndedAt
		snap.EndedAt = &t
	}
	snap.LogTail = rp.logBuf.Tail(DefaultTailLines)
	return snap
}

func (rp *runnerProcess) stop(ctx context.Context) {
	rp.mu.Lock()
	if rp.session.Status != StatusRunning {
		rp.mu.Unlock()
		return
	}
	rp.stopRequested = true
	pgid := rp.pgid
	cancel := rp.cancel
	done := rp.done
	grace := rp.grace
	rp.mu.Unlock()

	if pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-done:
		if cancel != nil {
			cancel()
		}
		return
	case <-timer.C:
	case <-ctx.Done():
	}
	rp.mu.Lock()
	pgid = rp.pgid
	rp.mu.Unlock()
	if pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
	if cancel != nil {
		cancel()
	}
	killWait := time.NewTimer(2 * time.Second)
	defer killWait.Stop()
	select {
	case <-done:
	case <-killWait.C:
	}
}

func (rp *runnerProcess) isFinished() bool {
	rp.mu.Lock()
	finished := rp.session.Status != StatusRunning
	rp.mu.Unlock()
	return finished
}

// StartSpec describes a registered work run in a caller-owned working directory.
type StartSpec struct {
	ID, Preset, TaskID, TaskKey, Part string
	RunID                             int64
	Holder, Branch, Worktree, BaseSHA string
	Host, DefaultPort                 string
	Prompt                            string
	Presets                           Presets
	Grace                             time.Duration
}

func startProcess(spec StartSpec, binary string, args []string) (*runnerProcess, error) {
	grace := spec.Grace
	if grace <= 0 {
		grace = defaultGrace
	}
	procCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(procCtx, binary, args...)
	cmd.Dir = spec.Worktree
	cmd.Env = RunnerEnv(spec.TaskKey, spec.Part, spec.RunID, spec.Holder, spec.Host, spec.DefaultPort)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil && cmd.Process.Pid > 0 {
			if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
				return err
			}
		}
		return nil
	}
	cmd.WaitDelay = grace

	logBuf := NewLogBuffer(DefaultLogBytes)
	cmd.Stdout = logBuf
	cmd.Stderr = logBuf
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, deskkit.Problem("Не удалось запустить процесс CLI-агента: " + err.Error())
	}

	return &runnerProcess{
		session: RunnerSession{
			ID: spec.ID, Preset: spec.Preset, TaskID: spec.TaskID, TaskKey: spec.TaskKey,
			Part: spec.Part, RunID: spec.RunID, Holder: spec.Holder, Branch: spec.Branch,
			Worktree: spec.Worktree, BaseSHA: spec.BaseSHA, Status: StatusRunning,
			PID: cmd.Process.Pid, StartedAt: time.Now().UTC(),
		},
		logBuf: logBuf, cmd: cmd, cancel: cancel, pgid: cmd.Process.Pid, done: make(chan struct{}), grace: grace,
	}, nil
}

func (rp *runnerProcess) wait() bool {
	err := rp.cmd.Wait()
	now := time.Now().UTC()

	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}

	rp.mu.Lock()
	wasStopped := rp.stopRequested
	cancel := rp.cancel
	rp.pgid = 0
	rp.session.ExitCode = &exitCode
	rp.session.EndedAt = &now
	switch {
	case wasStopped:
		rp.session.Status = StatusStopped
	case err == nil:
		rp.session.Status = StatusExited
	default:
		rp.session.Status = StatusFailed
		rp.session.Error = err.Error()
	}
	rp.mu.Unlock()

	close(rp.done)
	if cancel != nil {
		cancel()
	}

	return wasStopped
}

// abort reaps a process that could not be registered with the manager.
func (rp *runnerProcess) abort() {
	_ = syscall.Kill(-rp.pgid, syscall.SIGKILL)
	_ = rp.cmd.Wait()
	rp.cancel()
}
