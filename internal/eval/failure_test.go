package eval

import (
	"strings"
	"testing"
	"time"
)

func TestEvaluateFailureKinds(t *testing.T) {
	for _, tc := range []struct {
		name, command, output string
		kind                  FailureKind
		timeout               time.Duration
		exitCode              int
	}{
		{"assertion", "printf failed; exit 7", "failed", FailureAssertion, DefaultTimeout, 7},
		{"timeout", "printf started; sleep 60", "started", FailureTimeout, time.Second, -1},
		{"infra", "PATH=/dev/null vrn-missing-test-command", "vrn-missing-test-command", FailureInfra, DefaultTimeout, 127},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repoDir, commitSHA, treeSHA := initEvalTestRepo(t)
			report, err := Evaluate(t.Context(), Request{
				RepoDir: repoDir, Ref: commitSHA, Commands: []string{tc.command}, Timeout: tc.timeout,
			})
			if err != nil {
				t.Fatal(err)
			}
			if report.Passed || report.DirtyAfterEval || len(report.Checks) != 1 {
				t.Fatalf("unexpected report: %+v", report)
			}
			check := report.Checks[0]
			if check.Passed || check.FailureKind != tc.kind || check.ExitCode != tc.exitCode ||
				check.Command != tc.command || !strings.Contains(check.Output, tc.output) {
				t.Fatalf("unexpected check: %+v", check)
			}
			if report.CommitSHA != commitSHA || report.TreeSHA != treeSHA ||
				report.EvidenceSHA256 != ComputeEvidenceSHA256(report) {
				t.Fatalf("unexpected evidence: %+v", report)
			}
			report.Checks[0].FailureKind = ""
			if report.EvidenceSHA256 == ComputeEvidenceSHA256(report) {
				t.Fatal("failure kind was not bound into the evidence digest")
			}
		})
	}
}
