package acp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"vernier/internal/processenv"
)

const (
	// DefaultShutdownGrace is the SIGTERM grace window before escalating to SIGKILL.
	DefaultShutdownGrace = 3 * time.Second
	// DefaultStderrLimit bounds retained stderr bytes for diagnostic reporting.
	DefaultStderrLimit = 64 << 10
)

var alwaysForbiddenEnvKeys = map[string]bool{
	"VRN_OPERATOR_TOKEN":    true,
	"VRN_CONNECTOR_TOKEN":   true,
	"CTX_OPERATOR_TOKEN":    true,
	"CTX_CONNECTOR_TOKEN":   true,
	"VRN_ALLOW_DIRECT_MAIN": true,
	"VRN_HOOK_UNBOUND_MAIN": true,
	"VRN_SESSION_SECRET":    true,
	"CTX_SESSION_SECRET":    true,
}

var safeEnvAllowlist = map[string]bool{
	"PATH":       true,
	"HOME":       true,
	"TMPDIR":     true,
	"TEMP":       true,
	"TMP":        true,
	"TERM":       true,
	"COLORTERM":  true,
	"NO_COLOR":   true,
	"LANG":       true,
	"LC_ALL":     true,
	"LC_CTYPE":   true,
	"USER":       true,
	"LOGNAME":    true,
	"SHELL":      true,
	"PWD":        true,
	"TZ":         true,
	"SYSTEMROOT": true,
	"COMSPEC":    true,
	"WINDIR":     true,
}

var secretEnvSuffixes = []string{
	"_TOKEN",
	"_SECRET",
	"_KEY",
	"_PASSWORD",
	"_PASSWD",
	"_CREDENTIAL",
	"_CREDENTIALS",
	"_AUTH",
	"_COOKIE",
	"_PAT",
}

var secretEnvPrefixes = []string{
	"AWS_",
	"ANTHROPIC_",
	"OPENAI_",
	"GEMINI_",
	"GOOGLE_API_",
	"GOOGLE_APPLICATION_",
	"AZURE_",
	"GCP_",
	"GH_TOKEN",
	"GITHUB_TOKEN",
	"NPM_TOKEN",
	"PGPASSWORD",
	"DATABASE_URL",
	"KUBECONFIG",
}

var secretEnvExact = map[string]bool{
	"TOKEN":    true,
	"SECRET":   true,
	"PASSWORD": true,
	"PASSWD":   true,
	"API_KEY":  true,
	"APIKEY":   true,
}

// SpawnConfig configures spawning an ACP agent subprocess.
type SpawnConfig struct {
	Command       string
	Args          []string
	Dir           string
	Env           map[string]string
	StripSecrets  *bool
	StderrLimit   int
	ShutdownGrace time.Duration
}

// Bool returns a pointer to v for optional boolean configuration fields.
func Bool(v bool) *bool { return &v }

// IsForbiddenEnvKey reports whether key is an operator privilege or hook-bypass
// variable that must never be passed to a child agent process.
func IsForbiddenEnvKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return true
	}
	if alwaysForbiddenEnvKeys[upper] {
		return true
	}
	return strings.Contains(upper, "OPERATOR_TOKEN") ||
		strings.Contains(upper, "CONNECTOR_TOKEN") ||
		strings.Contains(upper, "ALLOW_DIRECT_MAIN") ||
		strings.Contains(upper, "HOOK_UNBOUND_MAIN")
}

// IsSecretEnvKey reports whether key matches secret-bearing host environment
// conventions stripped by default from child ACP processes.
func IsSecretEnvKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return true
	}
	if IsForbiddenEnvKey(upper) || processenv.IsForbiddenKey(upper) {
		return true
	}
	if safeEnvAllowlist[upper] {
		return false
	}
	if secretEnvExact[upper] {
		return true
	}
	for _, prefix := range secretEnvPrefixes {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	for _, suffix := range secretEnvSuffixes {
		if strings.HasSuffix(upper, suffix) {
			return true
		}
	}
	return false
}

// SanitizeEnv builds a deterministic environment slice from host base entries and
// explicit overrides. Forbidden Vernier control keys are always stripped. When
// stripSecrets is true, secret-looking host keys are dropped unless explicitly
// supplied in extra.
func SanitizeEnv(base []string, extra map[string]string, stripSecrets bool) []string {
	merged := make(map[string]string, len(base)+len(extra))
	for _, entry := range base {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if IsForbiddenEnvKey(k) {
			continue
		}
		if stripSecrets && IsSecretEnvKey(k) {
			continue
		}
		merged[k] = v
	}
	for rawKey, v := range extra {
		k := strings.TrimSpace(rawKey)
		if IsForbiddenEnvKey(k) {
			continue
		}
		merged[k] = v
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

type stderrTail struct {
	mu    sync.Mutex
	limit int
	buf   []byte
}

func newStderrTail(limit int) *stderrTail {
	if limit <= 0 {
		limit = DefaultStderrLimit
	}
	return &stderrTail{limit: limit}
}

func (s *stderrTail) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(p) >= s.limit {
		s.buf = append(s.buf[:0], p[len(p)-s.limit:]...)
		return len(p), nil
	}
	if overflow := len(s.buf) + len(p) - s.limit; overflow > 0 {
		copy(s.buf, s.buf[overflow:])
		s.buf = s.buf[:len(s.buf)-overflow]
	}
	s.buf = append(s.buf, p...)
	return len(p), nil
}

func (s *stderrTail) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.buf)
}

type managedProcess struct {
	cmd    *exec.Cmd
	pid    int
	pgid   int
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr *stderrTail
	grace  time.Duration

	stderrWG sync.WaitGroup
	wg       sync.WaitGroup
	done     chan struct{}
	stopOnce sync.Once

	mu      sync.Mutex
	waitErr error
}

func startManagedProcess(cfg SpawnConfig) (*managedProcess, error) {
	command := strings.TrimSpace(cfg.Command)
	if command == "" {
		return nil, errors.New("acp spawn: command is required")
	}

	strip := true
	if cfg.StripSecrets != nil {
		strip = *cfg.StripSecrets
	}
	grace := cfg.ShutdownGrace
	if grace <= 0 {
		grace = DefaultShutdownGrace
	}

	cmd := exec.Command(command, cfg.Args...)
	cmd.Dir = cfg.Dir
	cmd.Env = SanitizeEnv(os.Environ(), cfg.Env, strip)
	configureProcAttr(cmd)

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("acp spawn stdin pipe: %w", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		return nil, fmt.Errorf("acp spawn stdout pipe: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		return nil, fmt.Errorf("acp spawn stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_ = stderrPipe.Close()
		return nil, fmt.Errorf("acp spawn start %s: %w", command, err)
	}

	pid := cmd.Process.Pid
	mp := &managedProcess{
		cmd:    cmd,
		pid:    pid,
		pgid:   processGroupID(pid),
		stdin:  stdinPipe,
		stdout: stdoutPipe,
		stderr: newStderrTail(cfg.StderrLimit),
		grace:  grace,
		done:   make(chan struct{}),
	}

	mp.stderrWG.Add(1)
	go func() {
		defer mp.stderrWG.Done()
		_, _ = io.Copy(mp.stderr, stderrPipe)
	}()

	return mp, nil
}

func (p *managedProcess) startAwait(ctx context.Context, stdoutDone <-chan struct{}) {
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		if stdoutDone != nil {
			<-stdoutDone
		}
		p.stderrWG.Wait()
		err := p.cmd.Wait()
		p.mu.Lock()
		p.waitErr = err
		p.mu.Unlock()
		close(p.done)
	}()

	if ctx != nil && ctx.Done() != nil {
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			select {
			case <-ctx.Done():
				_ = p.terminate()
			case <-p.done:
			}
		}()
	}
}

func (p *managedProcess) terminate() error {
	var stopErr error
	p.stopOnce.Do(func() {
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
		select {
		case <-p.done:
			return
		default:
		}

		_ = terminateProcess(p.cmd.Process, p.pgid)
		timer := time.NewTimer(p.grace)
		select {
		case <-p.done:
			timer.Stop()
			return
		case <-timer.C:
		}

		_ = killProcess(p.cmd.Process, p.pgid)
		killTimer := time.NewTimer(5 * time.Second)
		defer killTimer.Stop()
		select {
		case <-p.done:
		case <-killTimer.C:
			stopErr = fmt.Errorf("acp process group %d did not exit after SIGKILL", p.pgid)
		}
	})
	return stopErr
}

func (p *managedProcess) stop() error {
	err := p.terminate()
	if err == nil {
		p.wg.Wait()
	}
	return err
}

func (p *managedProcess) stderrTail() string {
	if p == nil || p.stderr == nil {
		return ""
	}
	return p.stderr.String()
}
