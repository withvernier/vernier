package coordinator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/gofrs/flock"

	"vernier/internal/processenv"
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
	if processenv.IsForbiddenKey(upper) || alwaysStrippedEnvKeys[upper] || forbiddenEnvKeys[upper] {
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

func resolveStartCommand(opts StartProcessOptions) (binary string, args []string, stdinPrompt string, err error) {
	binary = strings.TrimSpace(opts.Binary)
	if binary == "" {
		binary = strings.TrimSpace(opts.Profile.Binary)
	}
	if binary == "" {
		return "", nil, "", errors.New("runner binary is required")
	}
	if strings.TrimSpace(opts.ResumeSessionID) != "" {
		args, stdinPrompt = BuildResumeCommandArgs(opts.Profile, opts.ResumeSessionID, opts.Prompt)
	} else {
		args, stdinPrompt = BuildCommandArgs(opts.Profile, opts.Prompt)
	}
	if opts.Isolation == nil {
		args = InjectCodexWorktreeAddDir(opts.Profile, args, opts.WorkDir)
	}
	return binary, args, stdinPrompt, nil
}

func newManagedExecCmd(procCtx context.Context, binary string, args, env []string, workDir, stdinPrompt string, grace time.Duration) *exec.Cmd {
	cmd := exec.CommandContext(procCtx, binary, args...)
	cmd.Dir = workDir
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
	return cmd
}

const (
	hostCLIMaxParallelEnvKey = "VRN_HOST_CLI_MAX_PARALLEL"
	hostCLISemDirEnvKey      = "VRN_HOST_CLI_SEM_DIR"
	hostCLISemWaitEnvKey     = "VRN_HOST_CLI_SEM_WAIT_TIMEOUT"

	hostCLISemMinParallel        = 2
	hostCLISemMaxDefault         = 6
	hostCLISemPollPeriod         = 25 * time.Millisecond
	defaultHostCLISemWaitTimeout = 5 * time.Second
)

var (
	hostCLISemNotifyMu sync.Mutex
	hostCLISemNotifies = map[string]chan struct{}{}
)

// HostCLISemaphore coordinates a host-wide concurrency cap across agent CLI spawns
// (agy, claude, codex, and ACP providers) using per-slot advisory file locks.
type HostCLISemaphore struct {
	dir          string
	limit        int
	pollInterval time.Duration
}

// NewHostCLISemaphore creates a host-wide file-lock semaphore rooted at dir with the given slot limit.
func NewHostCLISemaphore(dir string, limit int) *HostCLISemaphore {
	if limit < 1 {
		limit = 1
	}
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if cleanDir == "" || cleanDir == "." {
		cleanDir = resolveHostCLISemDir(nil)
	}
	return &HostCLISemaphore{
		dir:          cleanDir,
		limit:        limit,
		pollInterval: hostCLISemPollPeriod,
	}
}

// Dir returns the directory storing slot lock files for this semaphore.
func (s *HostCLISemaphore) Dir() string { return s.dir }

// Limit returns the maximum concurrent agent CLI processes allowed by this semaphore.
func (s *HostCLISemaphore) Limit() int { return s.limit }

// DefaultHostCLIMaxParallel returns the bounded host-wide agent CLI concurrency default.
func DefaultHostCLIMaxParallel(numCPU int) int {
	return max(hostCLISemMinParallel, min(hostCLISemMaxDefault, numCPU/2))
}

func resolveHostCLIMaxParallel(numCPU int, lookupEnv func(string) (string, bool)) int {
	if lookupEnv == nil {
		if cfg := currentHostCLIConfig(); cfg != nil && cfg.MaxParallel > 0 {
			return cfg.MaxParallel
		}
		lookupEnv = os.LookupEnv
	}
	if raw, ok := lookupEnv(hostCLIMaxParallelEnvKey); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n > 0 {
			return n
		}
	}
	return DefaultHostCLIMaxParallel(numCPU)
}

func resolveHostCLISemDir(lookupEnv func(string) (string, bool)) string {
	if lookupEnv == nil {
		if cfg := currentHostCLIConfig(); cfg != nil && strings.TrimSpace(cfg.Dir) != "" {
			return filepath.Clean(strings.TrimSpace(cfg.Dir))
		}
		lookupEnv = os.LookupEnv
	}
	if raw, ok := lookupEnv(hostCLISemDirEnvKey); ok {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			return filepath.Clean(trimmed)
		}
	}
	if cfgDir, err := DefaultConfigDir(); err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, "locks", "host-cli-sem")
	}
	return filepath.Join(os.TempDir(), "vrn-host-cli-sem")
}

func resolveHostCLISemWaitTimeout(lookupEnv func(string) (string, bool)) time.Duration {
	if lookupEnv == nil {
		if cfg := currentHostCLIConfig(); cfg != nil && cfg.WaitTimeout > 0 {
			return cfg.WaitTimeout
		}
		lookupEnv = os.LookupEnv
	}
	if raw, ok := lookupEnv(hostCLISemWaitEnvKey); ok {
		if d, err := time.ParseDuration(strings.TrimSpace(raw)); err == nil && d > 0 {
			return d
		}
	}
	return defaultHostCLISemWaitTimeout
}

func isHostCLIAgentBinary(raw string) bool {
	bin := strings.TrimSuffix(strings.ToLower(filepath.Base(strings.TrimSpace(raw))), ".exe")
	switch bin {
	case "agy", "claude", "codex", "claude-agent-acp", "codex-acp", "gemini", "opencode":
		return true
	default:
		return false
	}
}

func requiresHostCLISemaphore(opts StartProcessOptions) bool {
	if opts.SkipHostCLISemaphore {
		return false
	}
	if opts.Isolation != nil {
		return isHostCLIAgentBinary(opts.Profile.Binary)
	}
	return isHostCLIAgentBinary(firstNonEmpty(opts.Binary, opts.Profile.Binary)) ||
		isHostCLIAgentBinary(opts.Profile.Binary)
}

func acquireHostCLISlotForProcess(ctx context.Context, opts StartProcessOptions) (func(), error) {
	if !requiresHostCLISemaphore(opts) {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sem := NewHostCLISemaphore(
		resolveHostCLISemDir(nil),
		resolveHostCLIMaxParallel(runtime.NumCPU(), nil),
	)
	waitTimeout := resolveHostCLISemWaitTimeout(nil)
	if waitTimeout <= 0 {
		waitTimeout = defaultHostCLISemWaitTimeout
	}
	waitCtx, cancel := context.WithTimeout(ctx, waitTimeout)
	defer cancel()
	return sem.Acquire(waitCtx)
}

// TryAcquire attempts to lock one free host CLI slot without blocking.
func (s *HostCLISemaphore) TryAcquire() (func(), bool, error) {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, false, fmt.Errorf("create host CLI semaphore dir %s: %w", s.dir, err)
	}
	return s.tryAcquireSlot()
}

// Acquire blocks until a host CLI slot becomes available or ctx is canceled.
func (s *HostCLISemaphore) Acquire(ctx context.Context) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, fmt.Errorf("create host CLI semaphore dir %s: %w", s.dir, err)
	}

	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	for {
		waitCh := hostCLISemWaitCh(s.dir)
		release, acquired, err := s.tryAcquireSlot()
		if err != nil {
			return nil, err
		}
		if acquired {
			return release, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("acquire host CLI semaphore (limit=%d): %w", s.limit, err)
		}
		if timer == nil {
			timer = time.NewTimer(s.pollInterval)
		} else {
			timer.Reset(s.pollInterval)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("acquire host CLI semaphore (limit=%d): %w", s.limit, ctx.Err())
		case <-waitCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
		}
	}
}

func (s *HostCLISemaphore) tryAcquireSlot() (func(), bool, error) {
	for i := range s.limit {
		slotPath := filepath.Join(s.dir, fmt.Sprintf("slot-%d.lock", i))
		fl := flock.New(slotPath, flock.SetPermissions(0o600))
		locked, err := fl.TryLock()
		if err != nil {
			return nil, false, fmt.Errorf("try lock host CLI slot %d (%s): %w", i, slotPath, err)
		}
		if locked {
			var once sync.Once
			release := func() {
				once.Do(func() {
					_ = fl.Unlock()
					notifyHostCLISemReleased(s.dir)
				})
			}
			return release, true, nil
		}
	}
	return nil, false, nil
}

func hostCLISemWaitCh(dir string) <-chan struct{} {
	hostCLISemNotifyMu.Lock()
	defer hostCLISemNotifyMu.Unlock()
	ch := hostCLISemNotifies[dir]
	if ch == nil {
		ch = make(chan struct{})
		hostCLISemNotifies[dir] = ch
	}
	return ch
}

func notifyHostCLISemReleased(dir string) {
	hostCLISemNotifyMu.Lock()
	if ch := hostCLISemNotifies[dir]; ch != nil {
		close(ch)
		delete(hostCLISemNotifies, dir)
	}
	hostCLISemNotifyMu.Unlock()
}
