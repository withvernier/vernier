package eval

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A one-nanosecond budget expires before a subprocess can start. Git metadata
// must still resolve, while applying the profile and running commands must not
// get a fresh deadline.
func TestEvaluateBootstrapTimeout(t *testing.T) {
	f := newGoFixtureRepo(t)
	pool := newSlotPool(t.TempDir())
	cache := newBaselineCache(t.TempDir(), time.Hour, 16)
	f.write(bootstrapPolicy, "worktree: {bootstrap_cmd: none}\n")
	none, _ := f.commitAll("disable dependency setup")
	f.write(bootstrapPolicy, "worktree: {bootstrap_cmd: unsupported}\n")
	invalid, _ := f.commitAll("unsupported profile")
	f.write(bootstrapPolicy, "worktree: {bootstrap_cmd: copy-node-modules}\n")
	copySHA, _ := f.commitAll("require dependencies")
	f.write("node_modules/marker", "original")

	req := Request{RepoDir: f.dir, Timeout: time.Nanosecond, Commands: []string{"true", "true"}, PolicyCommit: none}
	report, err := evaluateWithOptions(t.Context(), req, pool, cache)
	if err != nil || report.Passed || report.Bootstrap != "none" || report.DirtyAfterEval || len(report.Checks) != len(req.Commands) {
		t.Fatalf("explicit pinned no-op policy must reach command checks: %+v, %v", report, err)
	}
	for _, check := range report.Checks {
		if check.Passed || check.FailureKind != FailureTimeout || check.ExitCode != -1 {
			t.Fatalf("command exceeded its deadline: %+v", check)
		}
	}

	req.PolicyCommit = invalid
	report, err = evaluateWithOptions(t.Context(), req, pool, cache)
	if err == nil || !strings.Contains(err.Error(), "unsupported worktree.bootstrap_cmd") || report.EvidenceSHA256 != "" || len(report.Checks) != 0 {
		t.Fatalf("invalid policy must fail before command checks: %+v, %v", report, err)
	}

	req.PolicyCommit = none
	req.CompareBase, req.BaseRef = true, invalid
	report, err = evaluateWithOptions(t.Context(), req, pool, cache)
	if err == nil || !strings.Contains(err.Error(), "unsupported worktree.bootstrap_cmd") || report.EvidenceSHA256 != "" {
		t.Fatalf("invalid baseline profile must fail before setup: %+v, %v", report, err)
	}

	req.CompareBase, req.BaseRef = false, ""
	req.PolicyCommit = copySHA
	report, err = evaluateWithOptions(t.Context(), req, pool, cache)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), copyModules) || report.EvidenceSHA256 != "" || len(report.Checks) != 0 {
		t.Fatalf("profile application must respect the command budget: %+v, %v", report, err)
	}
	assertNoLingeringWorktrees(t, f.dir)
}

func TestEvaluateBootstrapAbsentPolicyAndCanceledParent(t *testing.T) {
	dir, _, _ := initEvalTestRepo(t)
	report, err := Evaluate(t.Context(), Request{RepoDir: dir, Commands: []string{"true"}, Timeout: time.Nanosecond})
	if err != nil || report.Passed || report.Bootstrap != "" || len(report.Checks) != 1 || report.Checks[0].FailureKind != FailureTimeout {
		t.Fatalf("empty policy changed the timeout result: %+v, %v", report, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := resolveBootstrap(ctx, dir, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("policy lookup ignored parent cancellation: %v", err)
	}
}

func TestGitRefResolutionCancellation(t *testing.T) {
	for name, run := range map[string]func(context.Context, string, ...string) ([]byte, error){"raw": gitRaw, "combined": gitCombined} {
		t.Run(name, func(t *testing.T) {
			bin := t.TempDir()
			const script = `#!/bin/sh
printf resolving
: > "${0%/*}/started"
exec sleep 30
`
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			marker := filepath.Join(bin, "started")
			go cancelWhenReady(ctx, cancel, marker)
			output, err := run(ctx, bin, "rev-parse", "--verify", "HEAD^{commit}")
			if _, statErr := os.Stat(marker); statErr != nil {
				t.Fatal(statErr)
			}
			var exit *exec.ExitError
			if !errors.Is(err, context.Canceled) || !errors.As(err, &exit) || string(output) != "resolving" {
				t.Fatalf("want cancellation, Git exit and partial output, got %v, %q", err, output)
			}
		})
	}
}

func TestGitRefResolutionOrdinaryFailure(t *testing.T) {
	_, err := gitRaw(t.Context(), t.TempDir(), "rev-parse", "--verify", "refs/heads/not-present")
	if _, ok := err.(*exec.ExitError); !ok {
		t.Fatalf("ordinary Git failure changed: %T %v", err, err)
	}
}

// Validate the policy pinned to BASE even if no time is left to execute
// either command. HEAD must not be able to override the selected profile.
func TestRegressionBootstrapTimeout(t *testing.T) {
	f := newGoFixtureRepo(t)
	f.write(bootstrapPolicy, "worktree: {bootstrap_cmd: none}\n")
	base, _ := f.commitAll("disable dependency setup")
	f.write(bootstrapPolicy, "worktree: {bootstrap_cmd: unsupported}\n")
	invalid, _ := f.commitAll("invalid policy")
	f.write(bootstrapPolicy, "worktree: {bootstrap_cmd: copy-node-modules}\n")
	copyBase, _ := f.commitAll("require dependencies")
	f.write("src/test/ValueTest.java", "class ValueTest {}")
	head, _ := f.commitAll("add JUnit test")
	req := RegressionRequest{
		Runner: "junit", RepoDir: f.dir, BaseRef: base, HeadRef: head,
		Package: "src/test/ValueTest.java", Test: "ValueTest#value",
		Command: "exit 1", Timeout: time.Nanosecond,
	}
	report, err := EvaluateRegression(t.Context(), req)
	if err != nil || report.Passed || report.Bootstrap != "none" || report.Verdict != VerdictHeadTimeout ||
		report.HeadRun.Outcome != OutcomeTimeout || report.BaseRun.Outcome != OutcomeTimeout {
		t.Fatalf("expected a shared deadline and BASE profile: %+v, %v", report, err)
	}
	for ref, want := range map[string]string{invalid: "unsupported worktree.bootstrap_cmd", copyBase: copyModules} {
		req.BaseRef = ref
		report, err = EvaluateRegression(t.Context(), req)
		if err == nil || !strings.Contains(err.Error(), want) || report.EvidenceSHA256 != "" || report.Passed {
			t.Fatalf("expected bootstrap error for %s without evidence: %+v, %v", want, report, err)
		}
		if ref == copyBase && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("copy ignored shared deadline: %v", err)
		}
	}
	assertNoLingeringWorktrees(t, f.dir)
}
