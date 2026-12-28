package merge

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"vernier/internal/desk/mergediag"
	"vernier/internal/eval"
	"vernier/internal/gitcheck"
)

// parseDirectDiffCheckTarget recognizes the canonical read-only git diff --check
// command produced by resolveDiffCommand and resolves its object-store endpoints
// for commit without checking out a working tree.
func parseDirectDiffCheckTarget(cmd, commit string) (baseRef, headRef string, ok bool) {
	commit = strings.TrimSpace(commit)
	if !validSHA(commit) {
		return "", "", false
	}
	fields := strings.Fields(strings.TrimSpace(cmd))
	// Canonical shape:
	// git -c core.hooksPath=/dev/null diff --no-ext-diff --no-textconv --check <base> HEAD --
	if len(fields) != 10 {
		return "", "", false
	}
	if fields[0] != "git" ||
		fields[1] != "-c" ||
		fields[2] != "core.hooksPath=/dev/null" ||
		fields[3] != "diff" ||
		fields[4] != "--no-ext-diff" ||
		fields[5] != "--no-textconv" ||
		fields[6] != "--check" ||
		fields[8] != "HEAD" ||
		fields[9] != "--" {
		return "", "", false
	}
	base := fields[7]
	if base == "HEAD^1" {
		return commit + "^1", commit, true
	}
	if validSHA(base) {
		return base, commit, true
	}
	return "", "", false
}

type directDiffCheck struct {
	command  string
	scenario string
	baseRef  string
	headRef  string
}

func splitDirectDiffChecks(commands, scenarios []string, commit string) (direct []directDiffCheck, evalCmds, evalScenarios []string) {
	for i, cmd := range commands {
		sc := ""
		if i < len(scenarios) {
			sc = scenarios[i]
		}
		if baseRef, headRef, ok := parseDirectDiffCheckTarget(cmd, commit); ok {
			direct = append(direct, directDiffCheck{
				command:  cmd,
				scenario: sc,
				baseRef:  baseRef,
				headRef:  headRef,
			})
			continue
		}
		evalCmds = append(evalCmds, cmd)
		if len(scenarios) > 0 {
			evalScenarios = append(evalScenarios, sc)
		}
	}
	return direct, evalCmds, evalScenarios
}

func runDirectDiffCheck(ctx context.Context, repo gitcheck.Repository, commit, tree string, check directDiffCheck, timeout time.Duration) error {
	start := time.Now()
	diffCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	out, err := runReadOnlyGitCombined(diffCtx, repo.Path, "diff", "--no-ext-diff", "--no-textconv", "--check", check.baseRef, check.headRef, "--")
	if err == nil {
		return nil
	}

	exitCode := -1
	failureKind := eval.FailureInfra
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		exitCode = exitErr.ExitCode()
		if exitCode > 0 && exitCode != 126 && exitCode != 127 {
			failureKind = eval.FailureAssertion
		}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(diffCtx.Err(), context.DeadlineExceeded) {
		failureKind = eval.FailureTimeout
	}
	output := out
	if output == "" {
		output = err.Error()
	}
	if len(output) > eval.MaxOutputBytes {
		output = output[len(output)-eval.MaxOutputBytes:]
	}
	report := eval.Report{
		Ref:       commit,
		CommitSHA: commit,
		TreeSHA:   tree,
		Passed:    false,
		Checks: []eval.CheckResult{{
			Command:     check.command,
			ExitCode:    exitCode,
			FailureKind: failureKind,
			Passed:      false,
			DurationMS:  time.Since(start).Milliseconds(),
			Output:      output,
		}},
	}
	diagSuite := mergediag.Suite{
		Commands:  []string{check.command},
		Scenarios: []string{check.scenario},
		Timeout:   timeout,
	}
	if diag := diagSuite.Diagnose(commit, tree, report, nil, ctx.Err()); diag != nil {
		return &CheckError{Diagnostic: *diag}
	}
	return err
}

func runReadOnlyGitCombined(ctx context.Context, dir string, args ...string) (string, error) {
	base := []string{"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...)
	env := []string{
		"LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
	}
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "PATH=") {
			env = append(env, entry)
			break
		}
	}
	cmd.Env = env
	cmd.WaitDelay = 250 * time.Millisecond
	out, err := cmd.CombinedOutput()
	return string(out), err
}
