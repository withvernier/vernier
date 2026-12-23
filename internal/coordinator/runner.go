package coordinator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"vernier/internal/coordinator/acp"
)

const (
	// DefaultStopGrace is the SIGTERM grace window before SIGKILL is sent to -pgid.
	DefaultStopGrace = 3 * time.Second
)

var alwaysStrippedEnvKeys = map[string]bool{
	"VRN_OPERATOR_TOKEN":    true,
	"VRN_CONNECTOR_TOKEN":   true,
	"CTX_OPERATOR_TOKEN":    true,
	"CTX_CONNECTOR_TOKEN":   true,
	"VRN_ALLOW_DIRECT_MAIN": true,
	"VRN_HOOK_UNBOUND_MAIN": true,
	"VRN_SESSION_SECRET":    true,
	"CTX_SESSION_SECRET":    true,
}

// IsForbiddenAgentEnvKey reports whether an environment variable must never be passed to child agents.
func IsForbiddenAgentEnvKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return true
	}
	if alwaysStrippedEnvKeys[upper] || forbiddenEnvKeys[upper] {
		return true
	}
	return strings.Contains(upper, "OPERATOR_TOKEN") ||
		strings.Contains(upper, "CONNECTOR_TOKEN") ||
		strings.Contains(upper, "ALLOW_DIRECT_MAIN") ||
		strings.Contains(upper, "HOOK_UNBOUND_MAIN")
}

// BuildAgentEnv constructs a minimal allowlisted environment for a child CLI agent.
// Operator/connector tokens and hook-bypass flags are unconditionally stripped.
func BuildAgentEnv(profile RunnerProfile, extra map[string]string, lookupEnv func(string) (string, bool)) []string {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	allow := profile.EnvAllow
	if len(allow) == 0 {
		allow = DefaultEnvAllow()
	}

	merged := make(map[string]string, len(allow)+len(profile.Env)+len(extra))
	for _, rawKey := range allow {
		k := strings.TrimSpace(rawKey)
		if IsForbiddenAgentEnvKey(k) {
			continue
		}
		if val, ok := lookupEnv(k); ok {
			merged[k] = val
		}
	}
	for rawKey, val := range profile.Env {
		k := strings.TrimSpace(rawKey)
		if IsForbiddenAgentEnvKey(k) {
			continue
		}
		merged[k] = val
	}
	for rawKey, val := range extra {
		k := strings.TrimSpace(rawKey)
		if IsForbiddenAgentEnvKey(k) {
			continue
		}
		merged[k] = val
	}

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	env := make([]string, 0, len(keys))
	for _, k := range keys {
		env = append(env, k+"="+merged[k])
	}
	return env
}

// BuildCommandArgs resolves CLI arguments and stdin payload from a RunnerProfile and prompt.
func BuildCommandArgs(profile RunnerProfile, prompt string) (args []string, stdinPrompt string) {
	mode := strings.ToLower(strings.TrimSpace(profile.PromptMode))
	if mode == "" {
		mode = PromptModeStdin
	}
	baseArgs := slices.Clone(profile.Args)
	if mode == PromptModeArg {
		replaced := false
		for i, a := range baseArgs {
			if strings.Contains(a, "{{prompt}}") {
				baseArgs[i] = strings.ReplaceAll(a, "{{prompt}}", prompt)
				replaced = true
			}
		}
		if !replaced && prompt != "" {
			baseArgs = append(baseArgs, prompt)
		}
		return baseArgs, ""
	}
	return baseArgs, prompt
}

// SupportsNativeResume reports whether profile corresponds to a CLI provider with native session resume.
func SupportsNativeResume(profile RunnerProfile) bool {
	return detectResumeProvider(profile) != ""
}

func detectResumeProvider(profile RunnerProfile) string {
	bin := strings.TrimSuffix(strings.ToLower(filepath.Base(strings.TrimSpace(profile.Binary))), ".exe")
	switch bin {
	case "agy", "claude", "codex":
		return bin
	default:
		return ""
	}
}

func sanitizeSessionID(raw string) string {
	id := strings.TrimSpace(raw)
	if id == "" || strings.HasPrefix(id, "-") {
		return ""
	}
	for _, r := range id {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return ""
		}
	}
	return id
}

// BuildResumeCommandArgs resolves CLI arguments and stdin payload to resume an existing provider session.
// It uses --conversation for agy, --resume for claude, and exec resume for codex.
// When sessionID is empty/invalid or the provider lacks native resume, it falls back to BuildCommandArgs.
func BuildResumeCommandArgs(profile RunnerProfile, sessionID, prompt string) (args []string, stdinPrompt string) {
	args, stdinPrompt = BuildCommandArgs(profile, prompt)
	cleanID := sanitizeSessionID(sessionID)
	if cleanID == "" {
		return args, stdinPrompt
	}
	switch detectResumeProvider(profile) {
	case "agy":
		return injectFlagBeforePrompt(args, "--conversation", cleanID, []string{"--conversation", "--resume", "-r"}), stdinPrompt
	case "claude":
		return injectFlagBeforePrompt(args, "--resume", cleanID, []string{"--resume", "-r"}), stdinPrompt
	case "codex":
		return buildCodexResumeArgs(profile, args, cleanID, prompt), stdinPrompt
	default:
		return args, stdinPrompt
	}
}

func injectFlagBeforePrompt(args []string, flag, value string, existingFlags []string) []string {
	for _, a := range args {
		for _, ef := range existingFlags {
			if a == ef || strings.HasPrefix(a, ef+"=") {
				return args
			}
		}
	}
	insertIdx := len(args)
	for i, a := range args {
		if a == "-p" || a == "--print" || a == "--prompt" || strings.HasPrefix(a, "-p=") || strings.HasPrefix(a, "--prompt=") {
			insertIdx = i
			break
		}
	}
	out := make([]string, 0, len(args)+2)
	out = append(out, args[:insertIdx]...)
	out = append(out, flag, value)
	out = append(out, args[insertIdx:]...)
	return out
}

func buildCodexResumeArgs(profile RunnerProfile, args []string, sessionID, prompt string) []string {
	out := slices.Clone(args)
	i := slices.Index(profile.Args, "exec")
	switch {
	case i < 0:
		out = slices.Insert(out, 0, "exec", "resume")
	case i+1 == len(profile.Args) || profile.Args[i+1] != "resume":
		out = slices.Insert(out, i+1, "resume")
	}
	if slices.Contains(out, sessionID) {
		return out
	}
	insertIdx := len(out)
	if n := len(out); n > 0 {
		if out[n-1] == "-" {
			insertIdx = n - 1
		} else if strings.EqualFold(strings.TrimSpace(profile.PromptMode), PromptModeArg) && prompt != "" && out[n-1] == prompt {
			insertIdx = n - 1
		}
	}
	return slices.Insert(out, insertIdx, sessionID)
}

// InjectCodexWorktreeAddDir adds --add-dir <git-common-dir> for non-read-only Codex runs
// in linked Git worktrees so workspace-write sandboxes can write index.lock and commits.
func InjectCodexWorktreeAddDir(profile RunnerProfile, args []string, workDir string) []string {
	if detectResumeProvider(profile) != "codex" || isCodexReadOnlySandbox(args) {
		return args
	}
	commonDir := resolveLinkedWorktreeCommonGitDir(workDir)
	if commonDir == "" {
		return args
	}
	for i, raw := range args {
		a := strings.TrimSpace(raw)
		if (a == "--add-dir" && i+1 < len(args) && canonicalPath(args[i+1]) == commonDir) ||
			(strings.HasPrefix(a, "--add-dir=") && canonicalPath(a[len("--add-dir="):]) == commonDir) {
			return args
		}
	}
	out := slices.Clone(args)
	if idx := slices.Index(out, "exec"); idx >= 0 {
		return slices.Insert(out, idx, "--add-dir", commonDir)
	}
	if n := len(out); n > 0 && out[n-1] == "-" {
		return slices.Insert(out, n-1, "--add-dir", commonDir)
	}
	return append(out, "--add-dir", commonDir)
}
func isCodexReadOnlySandbox(args []string) bool {
	strip := strings.NewReplacer(" ", "", "\t", "", "\"", "", "'", "")
	for i, raw := range args {
		a, val, ok := strings.Cut(strings.TrimSpace(raw), "=")
		if !ok && i+1 < len(args) {
			val, ok = args[i+1], true
		}
		if val = strings.TrimSpace(val); ok && (((a == "--sandbox" || a == "-s") && strings.EqualFold(val, "read-only")) ||
			((a == "-c" || a == "--config") && strings.ToLower(strip.Replace(val)) == "sandbox_mode=read-only")) {
			return true
		}
	}
	return false
}
func resolveLinkedWorktreeCommonGitDir(workDir string) string {
	absWork, err := filepath.Abs(strings.TrimSpace(workDir))
	dotGit := filepath.Join(absWork, ".git")
	info, statErr := os.Stat(dotGit)
	raw, readErr := os.ReadFile(dotGit)
	if strings.TrimSpace(workDir) == "" || err != nil || statErr != nil || info.IsDir() || readErr != nil {
		return ""
	}
	gitDir := ""
	for _, line := range strings.Split(string(raw), "\n") {
		if t := strings.TrimSpace(line); len(t) >= 7 && strings.EqualFold(t[:7], "gitdir:") {
			gitDir = strings.TrimSpace(t[7:])
			break
		}
	}
	if gitDir == "" {
		return ""
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(absWork, gitDir)
	}
	gitDir, commonDir := filepath.Clean(gitDir), filepath.Clean(gitDir)
	if b, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil && strings.TrimSpace(string(b)) != "" {
		commonDir = filepath.Clean(filepath.Join(gitDir, strings.TrimSpace(string(b))))
		if filepath.IsAbs(strings.TrimSpace(string(b))) {
			commonDir = filepath.Clean(strings.TrimSpace(string(b)))
		}
	} else if filepath.Base(filepath.Dir(gitDir)) == "worktrees" {
		commonDir = filepath.Dir(filepath.Dir(gitDir))
	}
	commonCanon := canonicalPath(commonDir)
	if rel, err := filepath.Rel(canonicalPath(absWork), commonCanon); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return commonCanon
}

func canonicalPath(p string) string {
	clean := filepath.Clean(strings.TrimSpace(p))
	if abs, err := filepath.Abs(clean); clean != "" && clean != "." && err == nil {
		clean = abs
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	return clean
}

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
	MaxLineBytes    int
	StopGrace       time.Duration
	OnEvent         func(ParsedEvent)
	OnRawLine       func(StreamKind, string)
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
	binary := strings.TrimSpace(opts.Binary)
	if binary == "" {
		binary = strings.TrimSpace(opts.Profile.Binary)
	}
	if binary == "" {
		return nil, errors.New("runner binary is required")
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	grace := opts.StopGrace
	if grace <= 0 {
		grace = DefaultStopGrace
	}

	var args []string
	var stdinPrompt string
	if strings.TrimSpace(opts.ResumeSessionID) != "" {
		args, stdinPrompt = BuildResumeCommandArgs(opts.Profile, opts.ResumeSessionID, opts.Prompt)
	} else {
		args, stdinPrompt = BuildCommandArgs(opts.Profile, opts.Prompt)
	}
	if opts.Isolation == nil {
		args = InjectCodexWorktreeAddDir(opts.Profile, args, opts.WorkDir)
	}
	env := BuildAgentEnv(opts.Profile, opts.ExtraEnv, opts.LookupEnv)
	var cleanup func()
	if opts.Isolation != nil {
		if !filepath.IsAbs(opts.Binary) || filepath.Base(opts.Binary) != "docker" {
			return nil, errors.New("isolation: Docker CLI required")
		}
		var err error
		args, cleanup, err = isolatedCommand(opts, args)
		if err != nil {
			return nil, err
		}
		env = dockerClientEnv()
	}
	procCtx, cancel := context.WithCancel(parentCtx)
	cmd := exec.CommandContext(procCtx, binary, args...)
	cmd.Dir = opts.WorkDir
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if stdinPrompt != "" {
		cmd.Stdin = strings.NewReader(stdinPrompt)
	}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return signalProcessGroup(cmd.Process.Pid, syscall.SIGTERM)
		}
		return nil
	}
	cmd.WaitDelay = grace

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
		cleanupContainer: cleanup,
		cmd:              cmd,
		cancel:           cancel,
		pid:              pid,
		pgid:             pgid,
		startedAt:        startedAt,
		grace:            grace,
		done:             make(chan struct{}),
	}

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
