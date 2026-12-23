package eval

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode"
)

const maxGoTestJSONBytes = 4 * 1024 * 1024

type goTestEvent struct {
	Time        string  `json:"Time"`
	Action      string  `json:"Action"`
	Package     string  `json:"Package"`
	Test        string  `json:"Test"`
	ImportPath  string  `json:"ImportPath"`
	Elapsed     float64 `json:"Elapsed"`
	Output      string  `json:"Output"`
	FailedBuild string  `json:"FailedBuild"`
}

func validateRegressionRequest(req RegressionRequest) (absDir, baseRef, headRef, relPkg, goPkg, testName, runPattern string, timeout time.Duration, err error) {
	repoDir := strings.TrimSpace(req.RepoDir)
	if repoDir == "" {
		repoDir = "."
	}
	absDir, err = filepath.Abs(repoDir)
	if err != nil {
		return "", "", "", "", "", "", "", 0, fmt.Errorf("eval: resolve repo dir: %w", err)
	}

	baseRef = strings.TrimSpace(req.BaseRef)
	if baseRef == "" {
		return "", "", "", "", "", "", "", 0, errors.New("eval: base ref is required for regression mode")
	}
	if strings.HasPrefix(baseRef, "-") || strings.ContainsAny(baseRef, "\x00\r\n") {
		return "", "", "", "", "", "", "", 0, fmt.Errorf("eval: invalid base git ref %q", baseRef)
	}

	headRef = strings.TrimSpace(req.HeadRef)
	if headRef == "" {
		headRef = "HEAD"
	}
	if strings.HasPrefix(headRef, "-") || strings.ContainsAny(headRef, "\x00\r\n") {
		return "", "", "", "", "", "", "", 0, fmt.Errorf("eval: invalid head git ref %q", headRef)
	}

	switch req.Runner {
	case "", "go":
		if req.Command != "" {
			err = errors.New("eval: custom command requires junit runner")
			return
		}
		relPkg, goPkg, err = normalizeGoPackage(req.Package)
		if err == nil {
			testName, runPattern, err = normalizeGoTestName(req.Test)
		}
	default:
		goPkg, testName, err = req.fileTarget()
	}
	if err != nil {
		return
	}
	timeout = req.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return absDir, baseRef, headRef, relPkg, goPkg, testName, runPattern, timeout, nil
}

func normalizeGoPackage(raw string) (relDir, goPkg string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", errors.New("eval: Go package (-pkg) is required")
	}
	if strings.HasPrefix(trimmed, "-") || strings.ContainsAny(trimmed, "\x00\r\n \t") || strings.Contains(trimmed, "...") {
		return "", "", fmt.Errorf("eval: invalid Go package %q (specify one local package path without wildcards)", raw)
	}
	slashed := strings.ReplaceAll(trimmed, "\\", "/")
	if strings.HasPrefix(slashed, "/") {
		return "", "", fmt.Errorf("eval: Go package %q must be relative to repository root", raw)
	}
	cleaned := path.Clean(slashed)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", "", fmt.Errorf("eval: Go package %q escapes repository root", raw)
	}
	if cleaned == "." {
		return ".", ".", nil
	}
	return cleaned, "./" + cleaned, nil
}

func normalizeGoTestName(raw string) (testName, runPattern string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", errors.New("eval: Go test name (-test) is required")
	}
	if strings.HasPrefix(trimmed, "-") || strings.ContainsAny(trimmed, "\x00\r\n") {
		return "", "", fmt.Errorf("eval: invalid Go test name %q", raw)
	}
	parts := strings.Split(trimmed, "/")
	if !isValidGoTestFuncName(parts[0]) {
		return "", "", fmt.Errorf("eval: invalid Go test function name %q (must start with Test)", parts[0])
	}
	anchored := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" {
			return "", "", fmt.Errorf("eval: invalid empty subtest segment in %q", raw)
		}
		anchored = append(anchored, "^"+regexp.QuoteMeta(seg)+"$")
	}
	return trimmed, strings.Join(anchored, "/"), nil
}

func isValidGoTestFuncName(name string) bool {
	if !strings.HasPrefix(name, "Test") {
		return false
	}
	rest := name[len("Test"):]
	if rest != "" {
		r := []rune(rest)[0]
		if unicode.IsLower(r) {
			return false
		}
	}
	for i, r := range name {
		if i == 0 && !unicode.IsLetter(r) && r != '_' {
			return false
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			return false
		}
	}
	return true
}

func runGoRegressionTest(evalCtx, parentCtx context.Context, worktreeDir string, env []string, goPkg, testName, runPattern string) (RegressionRunResult, error) {
	if errors.Is(parentCtx.Err(), context.Canceled) {
		return RegressionRunResult{}, fmt.Errorf("eval: regression evaluation cancelled: %w", parentCtx.Err())
	}

	args := []string{"test", "-json", "-count=1", "-v", "-run", runPattern, goPkg}
	cmdDisplay := "go " + strings.Join(args, " ")

	if errors.Is(evalCtx.Err(), context.DeadlineExceeded) {
		return RegressionRunResult{
			Outcome:  OutcomeTimeout,
			Command:  cmdDisplay,
			ExitCode: -1,
			Output:   context.DeadlineExceeded.Error(),
		}, nil
	}

	start := time.Now()
	cmd := exec.CommandContext(evalCtx, "go", args...)
	cmd.Dir = worktreeDir
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second

	stdoutBuf := &cappedBuffer{max: maxGoTestJSONBytes}
	stderrBuf := newTailBuffer(MaxOutputBytes)
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	runErr := cmd.Run()
	durationMS := time.Since(start).Milliseconds()

	if errors.Is(parentCtx.Err(), context.Canceled) {
		return RegressionRunResult{}, fmt.Errorf("eval: regression evaluation cancelled: %w", parentCtx.Err())
	}

	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}

	timedOut := errors.Is(evalCtx.Err(), context.DeadlineExceeded)
	return parseGoTestRun(stdoutBuf.Bytes(), stderrBuf.String(), cmdDisplay, testName, exitCode, durationMS, timedOut, runErr), nil
}

func parseGoTestRun(stdoutRaw []byte, stderrText, cmdDisplay, targetTest string, exitCode int, durationMS int64, timedOut bool, runErr error) RegressionRunResult {
	outBuf := newTailBuffer(MaxOutputBytes)
	var state goTestParseState

	scanner := bufio.NewScanner(bytes.NewReader(stdoutRaw))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		state.consumeLine(line, targetTest, outBuf)
	}

	if stderrText != "" {
		_, _ = io.WriteString(outBuf, stderrText)
		state.observePanicOutput(stderrText)
		if looksLikeBuildError(stderrText) {
			state.sawBuildErrorText = true
		}
	}

	output := outBuf.String()
	if output == "" && runErr != nil {
		output = runErr.Error()
	}

	runTimedOut := timedOut || (state.sawTimeout && exitCode != 0 && !state.targetPassed)
	buildFailed := state.sawBuildFail || (state.sawBuildErrorText && exitCode != 0 && !state.targetRan)
	outcome := classifyGoTestOutcome(
		runTimedOut,
		buildFailed,
		state.sawPanic,
		state.targetRan,
		state.targetPassed,
		state.targetFailed,
		state.targetSkipped,
		exitCode,
		output,
	)

	return RegressionRunResult{
		Outcome:      outcome,
		Command:      cmdDisplay,
		ExitCode:     exitCode,
		Passed:       outcome == OutcomePassed,
		TestExecuted: state.targetRan,
		TestPassed:   state.targetPassed && outcome == OutcomePassed,
		TestFailed:   state.targetFailed,
		TestSkipped:  state.targetSkipped,
		subtests:     state.subtests,
		DurationMS:   durationMS,
		Output:       output,
	}
}

type goTestParseState struct {
	sawBuildFail      bool
	sawBuildErrorText bool
	sawTimeout        bool
	sawPanic          bool
	panicLine         bool
	failureLine       bool
	targetRan         bool
	targetPassed      bool
	targetFailed      bool
	targetSkipped     bool
	subtests          map[string]string
}

func (s *goTestParseState) consumeLine(line []byte, targetTest string, outBuf io.Writer) {
	var ev goTestEvent
	if err := json.Unmarshal(line, &ev); err != nil {
		_, _ = outBuf.Write(line)
		_, _ = outBuf.Write([]byte("\n"))
		if looksLikeBuildError(string(line)) {
			s.sawBuildErrorText = true
		}
		return
	}

	if ev.Output != "" {
		_, _ = io.WriteString(outBuf, ev.Output)
		s.observePanicOutput(ev.Output)
		if ev.Test == "" && looksLikeBuildError(ev.Output) {
			s.sawBuildErrorText = true
		}
	}

	if ev.Action == "build-fail" || ev.FailedBuild != "" {
		s.sawBuildFail = true
	}

	switch {
	case ev.Test == targetTest:
		switch ev.Action {
		case "run":
			s.targetRan = true
		case "pass":
			s.targetPassed = true
		case "fail":
			s.targetFailed = true
		case "skip":
			s.targetSkipped = true
		}
	case strings.HasPrefix(ev.Test, targetTest+"/"):
		switch ev.Action {
		case "pass", "fail":
			if s.subtests == nil {
				s.subtests = make(map[string]string)
			}
			s.subtests[ev.Test] = ev.Action
		case "skip":
			s.targetSkipped = true
		}
	}
}

func classifyGoTestOutcome(timedOut, sawBuildFail, sawPanic, targetRan, targetPassed, targetFailed, targetSkipped bool, exitCode int, output string) RegressionOutcome {
	if timedOut {
		return OutcomeTimeout
	}
	if sawBuildFail {
		return OutcomeBuildFailed
	}
	if targetRan {
		if sawPanic && !targetPassed {
			return OutcomePanic
		}
		if targetFailed && exitCode == 1 {
			return OutcomeAssertionFailed
		}
		if targetSkipped {
			return OutcomeTestSkipped
		}
		if targetPassed && exitCode == 0 {
			return OutcomePassed
		}
		return OutcomeSetupFailed
	}
	if exitCode == 0 {
		return OutcomeTestNotFound
	}
	if looksLikeBuildError(output) {
		return OutcomeBuildFailed
	}
	return OutcomeSetupFailed
}

// A test can print "panic: ..." as ordinary output. The testing package
// reports a failed test before rethrowing a panic. Panics from a background
// goroutine instead have a traceback, potentially in later JSON events.
func (s *goTestParseState) observePanicOutput(text string) {
	for line := range strings.SplitSeq(text, "\n") {
		switch {
		case strings.HasPrefix(line, "--- FAIL: "):
			s.failureLine = true
		case strings.HasPrefix(line, "panic: test timed out"):
			s.sawTimeout = true
		case strings.HasPrefix(line, "panic: "):
			s.panicLine = true
			if s.failureLine || strings.HasSuffix(line, "[recovered, repanicked]") {
				s.sawPanic = true
			}
		case s.panicLine && strings.HasPrefix(line, "goroutine "):
			s.sawPanic = true
		}
	}
}

func looksLikeBuildError(text string) bool {
	lower := strings.ToLower(text)
	for _, needle := range []string{
		"[build failed]",
		"cannot find package",
		"no required module provides package",
		"no go files in",
		"is not in std",
		"syntax error:",
		"undefined:",
		"imported and not used",
		"go.mod file not found",
		"cannot load ",
		"found packages ",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

type cappedBuffer struct {
	max int
	buf bytes.Buffer
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len() < b.max {
		remaining := b.max - b.buf.Len()
		if len(p) > remaining {
			_, _ = b.buf.Write(p[:remaining])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *cappedBuffer) Bytes() []byte {
	return b.buf.Bytes()
}

// A passing parent can silently lose a failing child. Bind the full names of
// failing descendants on base and the subset explicitly passing on head.
// Keep the two fingerprints in the report, not the entire test event stream.
func bindRegressionSubtests(base, head *RegressionRunResult) (missing string) {
	var failed, passed []string
	for _, name := range sortedMapKeys(base.subtests) {
		if base.subtests[name] != "fail" {
			continue
		}
		failed = append(failed, name)
		if head.subtests[name] == "pass" {
			passed = append(passed, name)
		} else if missing == "" {
			missing = name
		}
	}
	base.subtests, head.subtests = nil, nil
	if len(failed) != 0 {
		digest := func(names []string) string {
			data, _ := json.Marshal(names)
			return fmt.Sprintf("%x", sha256.Sum256(data))
		}
		base.SubtestSHA256, head.SubtestSHA256 = digest(failed), digest(passed)
	}
	return missing
}

func classifyRegressionSubtests(base, head RegressionRunResult) (bool, RegressionVerdict, string) {
	if head.TestSkipped {
		return false, VerdictHeadTestSkipped, "подтест пропущен на проверяемом результате (head)"
	}
	if base.TestSkipped {
		return false, VerdictBaseTestSkipped, "подтест пропущен на базовой версии (base)"
	}
	if base.SubtestSHA256 != head.SubtestSHA256 || base.SubtestSHA256 != "" && !sha256HexPattern.MatchString(base.SubtestSHA256) {
		return false, VerdictHeadTestNotFound, "не все упавшие на базе подтесты прошли на проверяемом результате (head)"
	}
	return true, VerdictConfirmed, ""
}
