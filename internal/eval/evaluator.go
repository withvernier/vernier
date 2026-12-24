// Package eval runs read-only verification commands inside an isolated detached
// Git worktree pinned to an exact commit/tree SHA and verifies the read-only invariant.
package eval

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// DefaultTimeout is the default execution timeout for an evaluation run.
	DefaultTimeout = 2 * time.Minute
	// MaxOutputBytes bounds captured combined command output to the last 8 KiB.
	MaxOutputBytes = 8 * 1024
)

// Request configures one isolated read-only evaluation run.
type Request struct {
	PolicyCommit     string        `json:"-"`
	RepoDir          string        `json:"repo_dir,omitempty"`
	Ref              string        `json:"ref,omitempty"`
	BaseRef          string        `json:"base_ref,omitempty"`
	CompareBase      bool          `json:"compare_base,omitempty"`
	Mutate           bool          `json:"mutate,omitempty"`
	MutateBaseRef    string        `json:"mutate_base_ref,omitempty"`
	MaxMutants       int           `json:"max_mutants,omitempty"`
	MinMutationScore float64       `json:"min_mutation_score,omitempty"`
	Commands         []string      `json:"commands"`
	Timeout          time.Duration `json:"timeout,omitempty"`
}

// FailureKind describes how a command check failed.
type FailureKind string

const (
	FailureAssertion FailureKind = "assertion"
	FailureTimeout   FailureKind = "timeout"
	FailureInfra     FailureKind = "infra"
)

// CheckResult captures the outcome of a single evaluation command.
type CheckResult struct {
	Command         string                 `json:"command"`
	ExitCode        int                    `json:"exit_code"`
	FailureKind     FailureKind            `json:"failure_kind,omitempty"`
	Passed          bool                   `json:"passed"`
	DurationMS      int64                  `json:"duration_ms"`
	Output          string                 `json:"output,omitempty"`
	FactsV1         *TestRunFacts          `json:"facts_v1,omitempty"`
	BaselineCompare *BaselineCompareResult `json:"baseline_compare,omitempty"`
}

// Report is the structured evidence returned by Evaluate.
type Report struct {
	Bootstrap              string                 `json:"bootstrap,omitempty"`
	Facts                  *RunFacts              `json:"facts,omitempty"`
	FactsV1                *TestRunFacts          `json:"facts_v1,omitempty"`
	Ref                    string                 `json:"ref"`
	CommitSHA              string                 `json:"commit_sha"`
	TreeSHA                string                 `json:"tree_sha"`
	Passed                 bool                   `json:"passed"`
	DirtyAfterEval         bool                   `json:"dirty_after_eval"`
	DirtyFiles             []string               `json:"dirty_files,omitempty"`
	Checks                 []CheckResult          `json:"checks"`
	BaselineCompare        *BaselineCompareResult `json:"baseline_compare,omitempty"`
	BaseExitCode           *int                   `json:"base_exit_code,omitempty"`
	HeadExitCode           *int                   `json:"head_exit_code,omitempty"`
	PreexistingBaseFailure *bool                  `json:"preexisting_base_failure,omitempty"`
	Mutation               *MutationSummary       `json:"mutation,omitempty"`
	EvidenceSHA256         string                 `json:"evidence_sha256"`
}

// Evaluate resolves req.Ref into exact commit_sha and tree_sha, acquires a
// fixed isolated slot pinned to that commit, runs req.Commands sequentially
// inside it, verifies that the slot remained strictly read-only, and computes
// evidence_sha256.
func Evaluate(ctx context.Context, req Request) (Report, error) {
	return evaluateWithOptions(ctx, req, defaultEvalPool, defaultBaselineCache)
}

func evaluateWithPool(ctx context.Context, req Request, pool *slotPool) (Report, error) {
	return evaluateWithOptions(ctx, req, pool, defaultBaselineCache)
}

func normalizeEvalRequest(req Request) (absDir, ref string, commands []string, timeout time.Duration, err error) {
	repoDir := strings.TrimSpace(req.RepoDir)
	if repoDir == "" {
		repoDir = "."
	}
	absDir, err = filepath.Abs(repoDir)
	if err != nil {
		return "", "", nil, 0, fmt.Errorf("eval: resolve repo dir: %w", err)
	}

	ref = strings.TrimSpace(req.Ref)
	if ref == "" {
		ref = "HEAD"
	}
	if strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, "\x00\r\n") {
		return "", "", nil, 0, fmt.Errorf("eval: invalid git ref %q", ref)
	}

	if len(req.Commands) == 0 {
		return "", "", nil, 0, errors.New("eval: at least one command is required")
	}
	commands = make([]string, 0, len(req.Commands))
	for _, rawCmd := range req.Commands {
		trimmed := strings.TrimSpace(rawCmd)
		if trimmed == "" {
			return "", "", nil, 0, errors.New("eval: empty command is not allowed")
		}
		commands = append(commands, trimmed)
	}

	timeout = req.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return absDir, ref, commands, timeout, nil
}

func evaluateWithOptions(ctx context.Context, req Request, pool *slotPool, baseCache *BaselineCache) (Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if pool == nil {
		pool = defaultEvalPool
	}
	absDir, ref, commands, timeout, err := normalizeEvalRequest(req)
	if err != nil {
		return Report{}, err
	}
	if err := validateMutationRequest(req); err != nil {
		return Report{}, err
	}

	repoRoot, err := resolveTopLevel(ctx, absDir)
	if err != nil {
		return Report{}, err
	}

	commitSHA, err := gitOutput(ctx, repoRoot, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return Report{}, fmt.Errorf("eval: resolve commit for %q: %w", ref, err)
	}
	treeSHA, err := gitOutput(ctx, repoRoot, "rev-parse", "--verify", ref+"^{tree}")
	if err != nil {
		return Report{}, fmt.Errorf("eval: resolve tree for %q: %w", ref, err)
	}
	var baseSHA string
	if req.CompareBase {
		baseSHA, err = resolveBaselineBaseSHA(ctx, repoRoot, req.BaseRef, commitSHA)
		if err != nil {
			return Report{}, err
		}
	}

	slot, err := pool.Acquire(ctx, repoRoot, commitSHA, treeSHA)
	if err != nil {
		return Report{}, err
	}
	evalDirty := false
	defer func() {
		slot.Release(evalDirty)
	}()

	plan, err := resolveBootstrap(ctx, repoRoot, req.PolicyCommit)
	if err != nil {
		return Report{}, err
	}

	evalCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	boot, err := plan.prepare(evalCtx, "", slot.Dir)
	if err != nil {
		return Report{}, err
	}
	defer boot.clean()
	checks := make([]CheckResult, 0, len(commands))
	allChecksPassed := true
	cmdEnv, cleanupGoTmpDir, err := prepareEvalCommandEnv(os.Environ())
	if err != nil {
		return Report{}, err
	}
	defer cleanupGoTmpDir()

	for _, cmdStr := range commands {
		res := runSingleCommand(evalCtx, slot.Dir, cmdEnv, cmdStr)
		if !res.Passed {
			allChecksPassed = false
		}
		checks = append(checks, res)
	}

	boot.clean()
	dirtyAfterEval, dirtyFiles := verifyReadOnlyInvariant(slot.Dir, treeSHA)
	evalDirty = dirtyAfterEval

	var mutationSummary *MutationSummary
	if req.Mutate && allChecksPassed && !dirtyAfterEval {
		mutationSummary, err = runDiffScopedMutations(evalCtx, repoRoot, slot.Dir, ref, commitSHA, plan, req, commands, cmdEnv, timeout)
		if err != nil {
			return Report{}, err
		}
		dirtyAfterEval, dirtyFiles = verifyReadOnlyInvariant(slot.Dir, treeSHA)
		evalDirty = dirtyAfterEval
	}

	var baselineSummary *BaselineCompareResult
	if req.CompareBase {
		baselineSummary, err = runBaselineCompare(ctx, repoRoot, baseSHA, timeout, cmdEnv, checks, baseCache)
		if err != nil {
			return Report{}, err
		}
	}

	passed := applyMutationGateOutcome(allChecksPassed && !dirtyAfterEval, mutationSummary, req.MinMutationScore)

	report := Report{
		Bootstrap:      boot.profile,
		Facts:          observeRun(cmdEnv, commands...),
		FactsV1:        aggregateTestRunFacts(checks),
		Ref:            ref,
		CommitSHA:      commitSHA,
		TreeSHA:        treeSHA,
		Passed:         passed,
		DirtyAfterEval: dirtyAfterEval,
		DirtyFiles:     dirtyFiles,
		Checks:         checks,
		Mutation:       mutationSummary,
	}
	report.attachBaselineCompare(baselineSummary)
	report.EvidenceSHA256 = ComputeEvidenceSHA256(report)
	return report, nil
}

type canonicalCheck struct {
	Command     string        `json:"command"`
	ExitCode    int           `json:"exit_code"`
	FailureKind FailureKind   `json:"failure_kind,omitempty"`
	Passed      bool          `json:"passed"`
	Output      string        `json:"output,omitempty"`
	FactsV1     *TestRunFacts `json:"facts_v1,omitempty"`
}

type canonicalEvidence struct {
	Bootstrap      string           `json:"bootstrap,omitempty"`
	CommitSHA      string           `json:"commit_sha"`
	TreeSHA        string           `json:"tree_sha"`
	Passed         bool             `json:"passed"`
	DirtyAfterEval bool             `json:"dirty_after_eval"`
	FactsV1        *TestRunFacts    `json:"facts_v1,omitempty"`
	Checks         []canonicalCheck `json:"checks"`
	Mutation       *MutationSummary `json:"mutation,omitempty"`
}

// ComputeEvidenceSHA256 returns a deterministic lowercase hex SHA-256 digest over
// the canonical JSON payload binding evaluation results to commit_sha and tree_sha.
func ComputeEvidenceSHA256(r Report) string {
	return bindFacts(r.payloadDigest(), r.Facts)
}

func (r Report) payloadDigest() string {
	checks := make([]canonicalCheck, 0, len(r.Checks))
	for _, c := range r.Checks {
		checks = append(checks, canonicalCheck{
			Command:     c.Command,
			ExitCode:    c.ExitCode,
			FailureKind: c.FailureKind,
			Passed:      c.Passed,
			Output:      c.Output,
			FactsV1:     c.FactsV1,
		})
	}
	payload := canonicalEvidence{
		Bootstrap:      r.Bootstrap,
		CommitSHA:      r.CommitSHA,
		TreeSHA:        r.TreeSHA,
		Passed:         r.Passed,
		DirtyAfterEval: r.DirtyAfterEval,
		FactsV1:        r.FactsV1,
		Checks:         checks,
		Mutation:       r.Mutation,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("%x", sum)
}

func runSingleCommand(ctx context.Context, dir string, env []string, command string) CheckResult {
	start := time.Now()
	buf := newTailBuffer(MaxOutputBytes)
	script, events := goTestCommand(command)
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	cmd.Dir = dir
	cmd.Env = env
	var junit *junitStdoutCapture
	if events != nil {
		cmd.Stdout = io.MultiWriter(buf, events)
	} else {
		junit = newJUnitStdoutCapture(maxJUnitCaptureBytes)
		cmd.Stdout = io.MultiWriter(buf, junit)
	}
	cmd.Stderr = buf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	deadlineKilledProcess := false
	cmd.Cancel = func() error {
		if cmd.Process == nil || cmd.Process.Pid <= 0 {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		deadlineKilledProcess = err == nil && errors.Is(ctx.Err(), context.DeadlineExceeded)
		return err
	}
	cmd.WaitDelay = 2 * time.Second

	err := cmd.Run()
	durationMS := time.Since(start).Milliseconds()

	res := CheckResult{
		Command:    command,
		ExitCode:   0,
		Passed:     true,
		DurationMS: durationMS,
		Output:     buf.String(),
	}
	junitParsed := false
	if events != nil {
		events.Finish()
		facts := events.Facts()
		res.FactsV1 = &facts
	} else if junit != nil {
		if facts, ok, detected := junit.Facts(); detected {
			res.FactsV1 = &facts
			junitParsed = ok
		}
	}
	if err != nil {
		res.Passed = false
		res.FailureKind = FailureInfra
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			// POSIX shells use 126 and 127 for commands they cannot execute.
			if res.ExitCode > 0 && res.ExitCode != 126 && res.ExitCode != 127 {
				res.FailureKind = FailureAssertion
			}
		} else {
			res.ExitCode = -1
			if res.Output == "" {
				res.Output = err.Error()
			}
		}
		if deadlineKilledProcess || errors.Is(err, context.DeadlineExceeded) {
			res.FailureKind = FailureTimeout
		}
	} else if zeroReason := checkZeroTestsExecuted(command, res.Output, events, res.FactsV1, junitParsed); zeroReason != "" {
		res.Passed = false
		res.FailureKind = FailureAssertion
		if res.Output != "" {
			res.Output = strings.TrimRight(res.Output, "\n") + "\n" + zeroReason
		} else {
			res.Output = zeroReason
		}
		if len(res.Output) > MaxOutputBytes {
			res.Output = res.Output[len(res.Output)-MaxOutputBytes:]
		}
	}
	return res
}

var (
	pytestCmdRe = regexp.MustCompile(`(?:^|[\s;&|()])(?:python3?\s+-m\s+)?pytest(?:\s|$)`)
	jsTestCmdRe = regexp.MustCompile(`(?:^|[\s;&|()])(?:vitest|jest)(?:\s|$)`)
)

// checkZeroTestsExecuted rejects test-runner commands that exit 0 without executing
// any real tests (e.g. go test -run NoMatch, [no test files], all skipped, or suppressed output).
func checkZeroTestsExecuted(command, output string, events *goTestEvents, facts *TestRunFacts, junitParsed bool) string {
	if events != nil {
		return validateGoTestEvents(events)
	}
	if facts != nil {
		return validateJUnitFacts(*facts, junitParsed)
	}
	if pytestCmdRe.MatchString(command) {
		if strings.Contains(output, "no tests ran") || strings.Contains(output, "collected 0 items") {
			return "eval: pytest завершился с кодом 0, но не выполнил ни одного теста (0 тестов)"
		}
	}
	if jsTestCmdRe.MatchString(command) {
		if strings.Contains(output, "No test files found") {
			return "eval: JS test runner завершился с кодом 0, но не нашёл тестовых файлов (0 тестов)"
		}
	}
	return ""
}

func verifyReadOnlyInvariant(worktreeDir, expectedTreeSHA string) (bool, []string) {
	return verifyReadOnlyTree(worktreeDir, expectedTreeSHA, nil)
}

func verifyReadOnlyTree(worktreeDir, expectedTreeSHA string, overlay *regressionOverlay) (bool, []string) {
	verifyCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	statusRaw, statusErr := gitRaw(verifyCtx, worktreeDir, "status", "--porcelain", "--untracked-files=all")
	var dirtyFiles []string
	if statusErr == nil {
		dirtyFiles = parsePorcelainFiles(statusRaw)
	}
	if overlay != nil {
		dirtyFiles = overlay.unexpectedChanges(worktreeDir, dirtyFiles)
	}
	if statusErr != nil {
		dirtyFiles = append(dirtyFiles, "git-status-error: "+statusErr.Error())
	}

	afterTreeSHA, treeErr := gitOutput(verifyCtx, worktreeDir, "rev-parse", "--verify", "HEAD^{tree}")
	if treeErr != nil {
		dirtyFiles = append(dirtyFiles, "head-tree-error: "+treeErr.Error())
	} else if afterTreeSHA != expectedTreeSHA {
		dirtyFiles = append(dirtyFiles, fmt.Sprintf("HEAD^{tree} modified: %s -> %s", expectedTreeSHA, afterTreeSHA))
	}

	slices.Sort(dirtyFiles)
	return len(dirtyFiles) > 0, slices.Compact(dirtyFiles)
}

func parsePorcelainFiles(raw []byte) []string {
	var files []string
	for _, line := range bytes.Split(raw, []byte("\n")) {
		line = bytes.TrimSuffix(line, []byte("\r"))
		if len(line) == 0 {
			continue
		}
		entry := string(line)
		if len(entry) > 3 {
			entry = entry[3:]
		} else {
			entry = strings.TrimSpace(entry)
		}
		if entry != "" {
			files = append(files, entry)
		}
	}
	return files
}

func resolveTopLevel(ctx context.Context, dir string) (string, error) {
	out, err := gitOutput(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("eval: git repository not found in %q: %w", dir, err)
	}
	if resolved, evalErr := filepath.EvalSymlinks(out); evalErr == nil {
		return resolved, nil
	}
	return out, nil
}

func gitCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	fullArgs := append([]string{
		"-C", dir,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "core.quotePath=false",
	}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
	}
	return cmd
}

func gitRaw(ctx context.Context, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := gitCommand(ctx, dir, args...).Output()
	return out, gitRunError(ctx, err)
}

func gitCombined(ctx context.Context, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := gitCommand(ctx, dir, args...).CombinedOutput()
	return out, gitRunError(ctx, err)
}

// CommandContext may return a process exit error when it kills a running Git
// process. Keep that diagnostic and let callers also match the context cause.
func gitRunError(ctx context.Context, err error) error {
	if cause := ctx.Err(); err != nil && cause != nil && !errors.Is(err, cause) {
		return errors.Join(cause, err)
	}
	return err
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	raw, err := gitRaw(ctx, dir, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(raw)), nil
}

func cleanCommandEnv(base []string) []string {
	out := make([]string, 0, len(base))
	for _, entry := range base {
		k, _, _ := strings.Cut(entry, "=")
		switch k {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY":
			continue
		default:
			out = append(out, entry)
		}
	}
	return ensureEvalGoCacheEnv(out)
}

type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func newTailBuffer(maxBytes int) *tailBuffer {
	return &tailBuffer{max: maxBytes}
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max <= 0 {
		return len(p), nil
	}
	if len(p) >= b.max {
		b.buf = append(b.buf[:0], p[len(p)-b.max:]...)
		return len(p), nil
	}
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		overflow := len(b.buf) - b.max
		copy(b.buf, b.buf[overflow:])
		b.buf = b.buf[:b.max]
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}
