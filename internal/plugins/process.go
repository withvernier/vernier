package plugins

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"vernier/pkg/pluginapi"
)

const (
	// DefaultStderrLimit bounds retained plugin stderr bytes (64 KiB).
	DefaultStderrLimit = 64 << 10
	// DefaultShutdownGrace is the SIGTERM grace window before escalating to SIGKILL.
	DefaultShutdownGrace = 3 * time.Second
)

// ErrSandboxRequired indicates RequireOSSandbox was set but no OS sandbox is available.
var ErrSandboxRequired = errors.New("plugins: OS sandbox is required but unavailable")

// SandboxMode reports the OS isolation layer active for a spawned plugin process.
type SandboxMode string

const (
	SandboxModeSeatbelt   SandboxMode = "seatbelt"
	SandboxModeRlimitOnly SandboxMode = "rlimit_only"
	SandboxModeNone       SandboxMode = "none"
)

// SandboxSpec declares the filesystem and network isolation profile for a plugin worker.
type SandboxSpec struct {
	PluginDir     string
	ScratchDir    string
	WorktreeRODir string
	NetworkMode   string
	AllowedHosts  []string
}

var allowedHostEnvKeys = []string{"PATH", "LANG", "LC_ALL", "TZ", "NO_COLOR"}

// BuildPluginEnv constructs a strict zero-trust environment slice for a plugin worker.
// Only PATH, LANG, LC_ALL, TZ, and NO_COLOR are forwarded from the host; all tokens,
// master keys, database credentials, SSH sockets, and cloud keys are excluded.
func BuildPluginEnv(scratchDir, pluginID string, hasSecretsFD3 bool) []string {
	merged := make(map[string]string, len(allowedHostEnvKeys)+5)
	for _, k := range allowedHostEnvKeys {
		if v := os.Getenv(k); v != "" {
			merged[k] = v
		}
	}
	if clean := filepath.Clean(strings.TrimSpace(scratchDir)); clean != "" && clean != "." {
		merged["HOME"] = clean
		merged["TMPDIR"] = clean
	}
	merged["VRN_PLUGIN_ID"] = strings.TrimSpace(pluginID)
	merged["VRN_PLUGIN_PROTOCOL"] = strconv.Itoa(pluginapi.ProtocolVersion)
	if hasSecretsFD3 {
		merged["VRN_SECRETS_FD"] = "3"
	}

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+merged[k])
	}
	return out
}

// SpawnConfig configures spawning one isolated out-of-process plugin worker.
type SpawnConfig struct {
	PluginID         string
	BinaryPath       string
	Args             []string
	ScratchDir       string
	WorkDir          string
	ExpectedSHA256   string
	RequirePin       bool
	Sandbox          *SandboxSpec
	RequireOSSandbox bool
	Secrets          map[string]string
	StderrLimit      int
	ShutdownGrace    time.Duration
}

type scrubbedRingBuffer struct {
	mu       sync.Mutex
	limit    int
	buf      []byte
	scrubber *strings.Replacer
}

func newScrubbedRingBuffer(limit int, scrubber *strings.Replacer) *scrubbedRingBuffer {
	if limit <= 0 {
		limit = DefaultStderrLimit
	}
	return &scrubbedRingBuffer{limit: limit, scrubber: scrubber}
}

func (r *scrubbedRingBuffer) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(p) >= r.limit {
		r.buf = append(r.buf[:0], p[len(p)-r.limit:]...)
	} else {
		if overflow := len(r.buf) + len(p) - r.limit; overflow > 0 {
			copy(r.buf, r.buf[overflow:])
			r.buf = r.buf[:len(r.buf)-overflow]
		}
		r.buf = append(r.buf, p...)
	}
	if r.scrubber != nil && len(r.buf) > 0 {
		scrubbed := r.scrubber.Replace(string(r.buf))
		if len(scrubbed) > r.limit {
			scrubbed = scrubbed[len(scrubbed)-r.limit:]
		}
		r.buf = append(r.buf[:0], scrubbed...)
	}
	return len(p), nil
}

func (r *scrubbedRingBuffer) String() string {
	r.mu.Lock()
	raw, scrubber := string(r.buf), r.scrubber
	r.mu.Unlock()
	return ScrubSecretText(context.Background(), raw, scrubber)
}

// ChildProcess supervises an isolated plugin subprocess in its own process group.
type ChildProcess struct {
	cmd            *exec.Cmd
	pid            int
	pgid           int
	stdin          *os.File
	stdout         *os.File
	stderr         *scrubbedRingBuffer
	sandboxMode    SandboxMode
	sandboxCleanup func()
	secretsCleanup func()
	grace          time.Duration

	done        chan struct{}
	stderrWG    sync.WaitGroup
	watchWG     sync.WaitGroup
	stopOnce    sync.Once
	stdinOnce   sync.Once
	stdoutOnce  sync.Once
	cleanupOnce sync.Once

	mu      sync.Mutex
	waitErr error
}

// SpawnProcess validates pins/sandbox, wires fd:3 secrets and strict allowlist env,
// and launches the plugin in an isolated process group.
func SpawnProcess(ctx context.Context, cfg SpawnConfig) (*ChildProcess, error) {
	binPath := strings.TrimSpace(cfg.BinaryPath)
	if binPath == "" {
		return nil, errors.New("plugins spawn: binary path is required")
	}
	if cfg.RequirePin || strings.TrimSpace(cfg.ExpectedSHA256) != "" {
		if err := VerifyPinnedBinary(binPath, cfg.ExpectedSHA256); err != nil {
			return nil, err
		}
	}
	scratchDir := strings.TrimSpace(cfg.ScratchDir)
	if scratchDir == "" {
		return nil, errors.New("plugins spawn: scratch directory is required")
	}
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		return nil, fmt.Errorf("plugins spawn: mkdir scratch: %w", err)
	}

	cmdPath, cmdArgs, mode, sandboxCleanup, err := prepareSandbox(cfg, scratchDir, binPath)
	if err != nil {
		return nil, err
	}
	secretsRead, secretsCleanup, err := PrepareSecretsFD3(cfg.Secrets)
	if err != nil {
		sandboxCleanup()
		return nil, err
	}
	pipes, err := openStdioPipes()
	if err != nil {
		secretsCleanup()
		sandboxCleanup()
		return nil, err
	}

	cmd := exec.Command(cmdPath, cmdArgs...)
	cmd.Dir = cfg.WorkDir
	if strings.TrimSpace(cmd.Dir) == "" {
		cmd.Dir = scratchDir
	}
	cmd.Env = BuildPluginEnv(scratchDir, cfg.PluginID, secretsRead != nil)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = pipes.stdinR, pipes.stdoutW, pipes.stderrW
	if secretsRead != nil {
		cmd.ExtraFiles = []*os.File{secretsRead}
	}
	configureProcAttr(cmd)

	if err := cmd.Start(); err != nil {
		pipes.closeAll()
		secretsCleanup()
		sandboxCleanup()
		return nil, fmt.Errorf("plugins spawn start %s: %w", binPath, err)
	}

	_ = pipes.stdinR.Close()
	_ = pipes.stdoutW.Close()
	_ = pipes.stderrW.Close()
	if secretsRead != nil {
		_ = secretsRead.Close()
	}

	grace := cfg.ShutdownGrace
	if grace <= 0 {
		grace = DefaultShutdownGrace
	}
	pid := cmd.Process.Pid
	cp := &ChildProcess{
		cmd: cmd, pid: pid, pgid: processGroupID(pid),
		stdin: pipes.stdinW, stdout: pipes.stdoutR,
		stderr:         newScrubbedRingBuffer(cfg.StderrLimit, NewSecretScrubber(cfg.Secrets)),
		sandboxMode:    mode,
		sandboxCleanup: sandboxCleanup,
		secretsCleanup: secretsCleanup,
		grace:          grace,
		done:           make(chan struct{}),
	}
	cp.startBackground(ctx, pipes.stderrR)
	return cp, nil
}

func prepareSandbox(cfg SpawnConfig, scratchDir, binPath string) (string, []string, SandboxMode, func(), error) {
	if cfg.Sandbox == nil {
		if cfg.RequireOSSandbox {
			return "", nil, SandboxModeNone, func() {}, ErrSandboxRequired
		}
		return binPath, cfg.Args, SandboxModeNone, func() {}, nil
	}
	cmdPath, cmdArgs, mode, cleanup, err := WrapCommand(*cfg.Sandbox, scratchDir, binPath, cfg.Args)
	if err != nil {
		return "", nil, SandboxModeNone, func() {}, err
	}
	if cfg.RequireOSSandbox && mode != SandboxModeSeatbelt {
		cleanup()
		return "", nil, mode, func() {}, ErrSandboxRequired
	}
	return cmdPath, cmdArgs, mode, cleanup, nil
}

type stdioPipes struct {
	stdinR, stdinW, stdoutR, stdoutW, stderrR, stderrW *os.File
}

func openStdioPipes() (*stdioPipes, error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("plugins spawn stdin pipe: %w", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		return nil, fmt.Errorf("plugins spawn stdout pipe: %w", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		return nil, fmt.Errorf("plugins spawn stderr pipe: %w", err)
	}
	return &stdioPipes{inR, inW, outR, outW, errR, errW}, nil
}

func (p *stdioPipes) closeAll() {
	for _, f := range []*os.File{p.stdinR, p.stdinW, p.stdoutR, p.stdoutW, p.stderrR, p.stderrW} {
		if f != nil {
			_ = f.Close()
		}
	}
}

func (p *ChildProcess) startBackground(ctx context.Context, stderrR *os.File) {
	p.stderrWG.Add(1)
	go func() {
		defer p.stderrWG.Done()
		defer func() { _ = stderrR.Close() }()
		_, _ = io.Copy(p.stderr, stderrR)
	}()
	go func() {
		err := p.cmd.Wait()
		p.mu.Lock()
		p.waitErr = err
		p.mu.Unlock()
		close(p.done)
	}()
	if ctx != nil && ctx.Done() != nil {
		p.watchWG.Add(1)
		go func() {
			defer p.watchWG.Done()
			select {
			case <-ctx.Done():
				_ = p.terminateSignals(p.grace)
			case <-p.done:
			}
		}()
	}
}

func (p *ChildProcess) PID() int                 { return p.pid }
func (p *ChildProcess) PGID() int                { return p.pgid }
func (p *ChildProcess) SandboxMode() SandboxMode { return p.sandboxMode }
func (p *ChildProcess) Stdin() io.WriteCloser    { return p.stdin }
func (p *ChildProcess) Stdout() io.ReadCloser    { return p.stdout }
func (p *ChildProcess) Done() <-chan struct{}    { return p.done }

func (p *ChildProcess) WaitErr() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waitErr
}

// StderrTail returns the bounded, secret-scrubbed stderr diagnostic tail.
func (p *ChildProcess) StderrTail() string {
	if p == nil || p.stderr == nil {
		return ""
	}
	return p.stderr.String()
}

// CloseStdin closes the plugin's stdin pipe once.
func (p *ChildProcess) CloseStdin() {
	if p != nil {
		p.stdinOnce.Do(func() {
			if p.stdin != nil {
				_ = p.stdin.Close()
			}
		})
	}
}

// CloseStdout closes the parent's stdout read handle once.
func (p *ChildProcess) CloseStdout() {
	if p != nil {
		p.stdoutOnce.Do(func() {
			if p.stdout != nil {
				_ = p.stdout.Close()
			}
		})
	}
}

// Terminate stops the process group (SIGTERM -> grace -> SIGKILL), waits for reap
// and stderr drain, and cleans up fd:3 and sandbox resources.
func (p *ChildProcess) Terminate(grace time.Duration) error {
	if p == nil {
		return nil
	}
	if grace <= 0 {
		grace = p.grace
	}
	err := p.terminateSignals(grace)
	p.stderrWG.Wait()
	p.watchWG.Wait()
	p.cleanupOnce.Do(func() {
		if p.secretsCleanup != nil {
			p.secretsCleanup()
		}
		if p.sandboxCleanup != nil {
			p.sandboxCleanup()
		}
	})
	return err
}

// Close terminates the process group and closes stdout.
func (p *ChildProcess) Close() error {
	if p == nil {
		return nil
	}
	err := p.Terminate(0)
	p.CloseStdout()
	return err
}

func (p *ChildProcess) terminateSignals(grace time.Duration) error {
	var stopErr error
	p.stopOnce.Do(func() {
		p.CloseStdin()
		select {
		case <-p.done:
			return
		default:
		}
		_ = signalTerminate(p.cmd.Process, p.pgid)
		timer := time.NewTimer(grace)
		select {
		case <-p.done:
			timer.Stop()
			return
		case <-timer.C:
		}
		_ = signalKill(p.cmd.Process, p.pgid)
		killTimer := time.NewTimer(5 * time.Second)
		defer killTimer.Stop()
		select {
		case <-p.done:
		case <-killTimer.C:
			stopErr = fmt.Errorf("plugins: process group %d did not exit after SIGKILL", p.pgid)
		}
	})
	return stopErr
}
