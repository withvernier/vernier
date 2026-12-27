package coordinator

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"vernier/internal/coordinator/acp"
)

const (
	// DefaultStopGrace is the SIGTERM grace window before SIGKILL is sent to -pgid.
	DefaultStopGrace = 3 * time.Second
)

// StartProcessOptions configures launching a supervised CLI agent process group.
type StartProcessOptions struct {
	Isolation       *Isolation
	Binary          string
	Profile         RunnerProfile
	WorkDir         string
	Prompt          string
	ResumeSessionID string
	AllowedPaths    []string
	MCPServers      []acp.MCPServerConfig
	ExtraEnv        map[string]string
	LookupEnv       func(string) (string, bool)
	MaxLineBytes         int
	StopGrace            time.Duration
	SkipHostCLISemaphore bool
	OnEvent              func(ParsedEvent)
	OnRawLine            func(StreamKind, string)
}

// RunResult summarizes the exit outcome of a supervised child process.
type RunResult struct {
	ExitCode  int
	Err       error
	StartedAt time.Time
	EndedAt   time.Time
	Duration  time.Duration
	Stopped   bool
	TimedOut  bool
}

// ManagedProcess supervises a child CLI agent running in its own process group.
type ManagedProcess struct {
	cleanupContainer func()
	cleanupEnv       func()
	cmd              *exec.Cmd
	cancel           context.CancelFunc
	pid              int
	pgid             int
	startedAt        time.Time
	grace            time.Duration

	acpClient     *acp.Client
	acpGatekeeper *acp.Gatekeeper

	mu            sync.Mutex
	stopRequested bool
	stopGrace     time.Duration
	acpSessionID  string
	acpClosing    bool

	done   chan struct{}
	result RunResult
}

// StartProcess launches the configured CLI agent with Setpgid=true, stripped env, stdin prompt, and streaming parsers.
func StartProcess(parentCtx context.Context, opts StartProcessOptions) (*ManagedProcess, error) {
	if isACPProfile(opts.Profile) {
		return startACPProcess(parentCtx, opts)
	}
	binary, args, stdinPrompt, err := resolveStartCommand(opts)
	if err != nil {
		return nil, err
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	grace := opts.StopGrace
	if grace <= 0 {
		grace = DefaultStopGrace
	}

	prep, err := prepareProcessEnv(opts, args)
	if err != nil {
		return nil, err
	}
	started := false
	defer func() {
		if !started {
			runCleanup(prep.cleanupEnv)
		}
	}()
	procCtx, cancel := context.WithCancel(parentCtx)
	cmd := newManagedExecCmd(procCtx, binary, prep.args, prep.env, opts.WorkDir, stdinPrompt, grace)

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("stderr pipe: %w", err)
	}

	startedAt := time.Now().UTC()
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("start %s: %w", binary, err)
	}

	pid := cmd.Process.Pid
	pgid := pid
	if resolved, pgErr := syscall.Getpgid(pid); pgErr == nil && resolved > 0 {
		pgid = resolved
	}

	mp := &ManagedProcess{
		cleanupContainer: prep.cleanupContainer,
		cleanupEnv:       prep.cleanupEnv,
		cmd:              cmd,
		cancel:           cancel,
		pid:              pid,
		pgid:             pgid,
		startedAt:        startedAt,
		grace:            grace,
		done:             make(chan struct{}),
	}
	started = true

	parser := NewLineParser(opts.Profile.Parser)
	var readWG sync.WaitGroup
	readWG.Add(2)
	streamFn := func(stream StreamKind, r interface{ Read([]byte) (int, error) }) {
		defer readWG.Done()
		_ = ScanStream(r, stream, parser, opts.MaxLineBytes, func(ev ParsedEvent) {
			if opts.OnRawLine != nil {
				opts.OnRawLine(stream, ev.RawLine)
			}
			if opts.OnEvent != nil {
				opts.OnEvent(ev)
			}
		})
	}
	go streamFn(StreamStdout, stdoutPipe)
	go streamFn(StreamStderr, stderrPipe)

	go mp.await(&readWG)
	return mp, nil
}

func (p *ManagedProcess) await(readWG *sync.WaitGroup) {
	readWG.Wait()
	waitErr := p.cmd.Wait()
	if waitErr != nil && p.cleanupContainer != nil {
		p.cleanupContainer()
	}
	runCleanup(p.cleanupEnv)
	endedAt := time.Now().UTC()
	p.cancel()

	exitCode := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}

	p.mu.Lock()
	stopped := p.stopRequested
	p.result = RunResult{
		ExitCode:  exitCode,
		Err:       waitErr,
		StartedAt: p.startedAt,
		EndedAt:   endedAt,
		Duration:  endedAt.Sub(p.startedAt),
		Stopped:   stopped,
		TimedOut:  errors.Is(waitErr, context.DeadlineExceeded),
	}
	p.mu.Unlock()
	close(p.done)
}

// PID returns the leader child process ID.
func (p *ManagedProcess) PID() int { return p.pid }

// PGID returns the isolated child process group ID.
func (p *ManagedProcess) PGID() int { return p.pgid }

// Gatekeeper returns the write-time ACP Gatekeeper attached to this process, or nil for CLI processes.
func (p *ManagedProcess) Gatekeeper() *acp.Gatekeeper {
	if p == nil {
		return nil
	}
	return p.acpGatekeeper
}

// AuditLog returns a snapshot of recorded ACP permission decisions, or nil for CLI processes.
func (p *ManagedProcess) AuditLog() []acp.AuditEntry {
	if p == nil || p.acpGatekeeper == nil {
		return nil
	}
	return p.acpGatekeeper.AuditLog()
}

// Done returns a channel closed when output draining and process exit complete.
func (p *ManagedProcess) Done() <-chan struct{} { return p.done }

// Wait blocks until the child process and its stream readers finish.
func (p *ManagedProcess) Wait() RunResult {
	<-p.done
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.result
}

// Stop terminates the entire child process group via SIGTERM, escalating to SIGKILL after grace.
func (p *ManagedProcess) Stop(ctx context.Context, grace time.Duration) error {
	if p == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if grace <= 0 {
		grace = p.grace
	}
	if p.acpClient != nil {
		return p.stopACP(ctx, grace)
	}

	p.mu.Lock()
	p.stopRequested = true
	pgid := p.pgid
	p.mu.Unlock()

	select {
	case <-p.done:
		return nil
	default:
	}

	_ = signalProcessGroup(pgid, syscall.SIGTERM)

	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-p.done:
		p.cancel()
		return nil
	case <-timer.C:
	case <-ctx.Done():
	}

	_ = signalProcessGroup(pgid, syscall.SIGKILL)
	p.cancel()

	killWait := time.NewTimer(2 * time.Second)
	defer killWait.Stop()
	select {
	case <-p.done:
		return nil
	case <-killWait.C:
		return fmt.Errorf("process group %d did not exit after SIGKILL", pgid)
	}
}

func signalProcessGroup(pgid int, sig syscall.Signal) error {
	if pgid <= 0 {
		return nil
	}
	err := syscall.Kill(-pgid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
