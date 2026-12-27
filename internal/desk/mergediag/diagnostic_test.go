package mergediag

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"
	"vernier/internal/eval"
)

func TestMergeDiagClassification(t *testing.T) {
	suite := Suite{Commands: []string{"git diff --check", "test"}, Scenarios: []string{"", " unit "}}
	report := eval.Report{CommitSHA: "c", TreeSHA: "t", Passed: true, Checks: []eval.CheckResult{
		{Command: suite.Commands[0], Passed: true},
		{Command: "test", Passed: true},
	}}
	if d := suite.Diagnose("c", "t", report, nil, nil); d != nil {
		t.Fatalf("valid proof rejected: %+v", d)
	}
	for _, tc := range []struct {
		name   string
		change func(*eval.Report)
		code   string
	}{
		{"wrong commit", func(r *eval.Report) { r.CommitSHA = "other" }, EvalFailed},
		{"wrong tree", func(r *eval.Report) { r.TreeSHA = "other" }, EvalFailed},
		{"missing check", func(r *eval.Report) { r.Checks = r.Checks[:1] }, EvalFailed},
		{"different command", func(r *eval.Report) { r.Checks[1].Command = "other" }, CheckFailed},
		{"unsuccessful report", func(r *eval.Report) { r.Passed = false }, EvalFailed},
		{"negative exit", func(r *eval.Report) { r.Checks[1].ExitCode = -1 }, Interrupted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := report
			r.Checks = slices.Clone(report.Checks)
			tc.change(&r)
			d := suite.Diagnose("c", "t", r, nil, nil)
			if d == nil || d.Code != tc.code {
				t.Fatalf("diagnostic = %+v, want %s", d, tc.code)
			}
		})
	}

	report.Checks[1] = eval.CheckResult{Command: "test", ExitCode: 2, Output: "=== RUN TestA\nerror: boom\n"}
	d := suite.Diagnose("c", "t", report, nil, nil)
	if d == nil || d.Code != CheckFailed || d.Index != 2 || d.Total != 2 || d.Scenario != "unit" || d.FirstFailure != "error: boom" || d.ExitCode != 2 || !d.HasArtifact() {
		t.Fatalf("failed check: %+v", d)
	}
	report.DirtyAfterEval = true
	report.DirtyFiles = []string{"z", " a ", "z", ""}
	d = suite.Diagnose("c", "t", report, nil, nil)
	if d == nil || d.Code != DirtyEval || d.Scenario != "unit" || !slices.Equal(d.DirtyFiles, []string{"a", "z"}) || !d.HasArtifact() {
		t.Fatalf("dirty tree must precede check failure: %+v", d)
	}
	err := errors.New("error: evaluation failed")
	d = suite.Diagnose("c", "t", report, err, nil)
	if d == nil || d.Code != EvalFailed || d.FirstFailure != err.Error() || d.HasArtifact() {
		t.Fatalf("evaluation error: %+v", d)
	}
	d = suite.Diagnose("c", "t", report, err, context.Canceled)
	if d == nil || d.Code != Interrupted || d.FirstFailure != "" || d.HasArtifact() {
		t.Fatalf("cancellation must take precedence: %+v", d)
	}
}

func TestMergeDiagArtifactHeader(t *testing.T) {
	d := Diagnostic{Code: CheckFailed, Scenario: "unit", Command: "make test", TreeSHA: "t", CommitSHA: "c", Index: 2, Total: 3, ExitCode: 1, FirstFailure: "error: boom", Output: "private output\ncode: fake\nscenario: forged"}
	log := d.ArtifactLog()
	want := "code: l4_check_failed\nscenario: unit\ncommand: make test\ncheck: 2/3\nexit_code: 1\ncommit_sha: c\ntree_sha: t\nfirst_failure: error: boom\n--- output ---\n" + d.Output + "\n"
	if log != want {
		t.Fatalf("unexpected artifact log %q", log)
	}
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{string(raw), d.Format(), d.ArtifactCaption(300)} {
		if strings.Contains(text, "private output") {
			t.Fatal("command output leaked outside log")
		}
	}
	parsed, ok := ParseLog(strings.ReplaceAll(log, "\n", "\r\n"))
	d.Output = ""
	if !ok {
		t.Fatal("diagnostic not parsed")
	}
	if diff := cmp.Diff(d, parsed); diff != "" {
		t.Fatalf("diagnostic (-want +got):\n%s", diff)
	}
	if _, ok := ParseLog("--- output ---\ncode: fake"); ok {
		t.Fatal("code accepted from command output")
	}
}

func TestMergeDiagTextLimits(t *testing.T) {
	raw := "\x00\xff" + strings.Repeat("ж", MaxLogBytes)
	log := LimitLog(raw)
	if !utf8.ValidString(log) || strings.ContainsRune(log, 0) || len(log) > MaxLogBytes || !strings.HasSuffix(log, "... [truncated]") {
		t.Fatalf("invalid truncated log, bytes=%d", len(log))
	}
	d := Diagnostic{Code: CheckFailed, Scenario: "line\n\t2", FirstFailure: raw}
	caption := d.ArtifactCaption(70)
	if strings.ContainsAny(caption, "\r\n\t\x00") || utf8.RuneCountInString(caption) != 70 || !strings.HasSuffix(caption, "...") {
		t.Fatalf("invalid caption %q", caption)
	}
}

func TestMergeDiagMutationFailure(t *testing.T) {
	suite := Suite{Commands: []string{"go test ./..."}, Scenarios: []string{"unit"}}
	report := eval.Report{
		CommitSHA: "c1",
		TreeSHA:   "t1",
		Passed:    false,
		Checks:    []eval.CheckResult{{Command: "go test ./...", Passed: true}},
		Mutation: &eval.MutationSummary{
			Enabled:          true,
			BaseRef:          "HEAD~1",
			MutantsGenerated: 3,
			MutantsTotal:     2,
			MutantsKilled:    1,
			MutantsSurvived:  0,
			MutantsTimedOut:  1,
			MutantsSkipped:   1,
			MutationScore:    1.0 / 3.0,
			Incomplete:       true,
			FailureReason:    "истёк общий тайм-аут мутационного тестирования",
			Findings: []eval.MutationFinding{
				{File: "gate/gate.go", Line: 4, Kind: eval.MutationRelOp, Original: "<", Mutated: "<=", Status: eval.MutationKilled},
				{File: "gate/gate.go", Line: 5, Kind: eval.MutationRelOp, Original: ">", Mutated: ">=", Status: eval.MutationTimeout},
			},
		},
	}

	d := suite.Diagnose("c1", "t1", report, nil, nil)
	if d == nil || d.Code != MutationFailed || d.Scenario != "mutation" || !d.HasArtifact() {
		t.Fatalf("expected MutationFailed diagnostic with artifact, got %+v", d)
	}
	for _, want := range []string{
		"истёк общий тайм-аут мутационного тестирования",
		"score=0.33",
		"killed=1",
		"survived=0",
		"timed_out=1",
		"skipped=1",
	} {
		if !strings.Contains(d.FirstFailure, want) {
			t.Fatalf("expected FirstFailure %q to contain %q", d.FirstFailure, want)
		}
	}

	formatted := d.Format()
	for _, want := range []string{MutationFailed, "scenario=mutation", "tree_sha=t1", "Причина:"} {
		if !strings.Contains(formatted, want) {
			t.Fatalf("expected Format %q to contain %q", formatted, want)
		}
	}

	caption := d.ArtifactCaption(300)
	for _, want := range []string{MutationFailed, "scenario=mutation", "first_failure="} {
		if !strings.Contains(caption, want) {
			t.Fatalf("expected ArtifactCaption %q to contain %q", caption, want)
		}
	}

	log := d.ArtifactLog()
	for _, want := range []string{
		"code: l4_mutation_failed",
		"scenario: mutation",
		"commit_sha: c1",
		"tree_sha: t1",
		"first_failure:",
		"gate/gate.go:5",
		"[timeout]",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("expected ArtifactLog %q to contain %q", log, want)
		}
	}
	parsed, ok := ParseLog(log)
	if !ok || parsed.Code != MutationFailed || parsed.Scenario != "mutation" || parsed.FirstFailure != d.FirstFailure {
		t.Fatalf("ParseLog round-trip failed: ok=%v parsed=%+v", ok, parsed)
	}

	// Survived mutant failure (complete run, below score threshold) also classifies as MutationFailed.
	survivedReport := report
	survivedReport.Mutation = &eval.MutationSummary{
		Enabled:          true,
		MutantsGenerated: 1,
		MutantsTotal:     1,
		MutantsSurvived:  1,
		MutationScore:    0,
		FailureReason:    "mutation_score 0.00 ниже порога 0.80",
	}
	ds := suite.Diagnose("c1", "t1", survivedReport, nil, nil)
	if ds == nil || ds.Code != MutationFailed || !ds.HasArtifact() || !strings.Contains(ds.FirstFailure, "survived=1") {
		t.Fatalf("expected MutationFailed for survived mutant, got %+v", ds)
	}
}

func TestDiagnoseTimeoutVsInterrupted(t *testing.T) {
	suite := Suite{
		Commands:  []string{"git diff --check", "go test ./..."},
		Scenarios: []string{"git diff --check", "unit"},
		Timeout:   300 * time.Second,
	}

	t.Run("deadline exceeded classifies as l4_timeout with budget and checks_sec hint", func(t *testing.T) {
		report := eval.Report{
			CommitSHA: "c1",
			TreeSHA:   "t1",
			Checks: []eval.CheckResult{
				{Command: "git diff --check", Passed: true},
				{Command: "go test ./...", ExitCode: -1, FailureKind: eval.FailureTimeout, Passed: false, Output: "=== RUN TestSlow\nerror: hanging test\n"},
			},
		}
		d := suite.Diagnose("c1", "t1", report, nil, context.DeadlineExceeded)
		if d == nil || d.Code != Timeout || d.BudgetSec != 300 || !d.HasArtifact() {
			t.Fatalf("expected Timeout diagnostic with budget 300 and artifact, got %+v", d)
		}
		if d.Index != 2 || d.Total != 2 || d.Scenario != "unit" || d.Command != "go test ./..." || d.FirstFailure != "error: hanging test" {
			t.Fatalf("expected timed-out check details attached, got %+v", d)
		}
		msg := d.Format()
		for _, want := range []string{Timeout, "scenario=unit", "budget_sec=300", "$limits.checks_sec", "Причина: error: hanging test."} {
			if !strings.Contains(msg, want) {
				t.Fatalf("Format() = %q, want %q", msg, want)
			}
		}
		caption := d.ArtifactCaption(300)
		for _, want := range []string{Timeout, "scenario=unit", "budget_sec=300", "first_failure=error: hanging test"} {
			if !strings.Contains(caption, want) {
				t.Fatalf("ArtifactCaption() = %q, want %q", caption, want)
			}
		}
		parsed, ok := ParseLog(d.ArtifactLog())
		if !ok || parsed.Code != Timeout || parsed.BudgetSec != 300 || parsed.Scenario != "unit" {
			t.Fatalf("ParseLog round-trip failed: ok=%v parsed=%+v", ok, parsed)
		}
	})

	t.Run("deadline exceeded without check report still classifies as l4_timeout with artifact", func(t *testing.T) {
		d := suite.Diagnose("c1", "t1", eval.Report{}, nil, context.DeadlineExceeded)
		if d == nil || d.Code != Timeout || d.BudgetSec != 300 || !d.HasArtifact() {
			t.Fatalf("expected Timeout diagnostic, got %+v", d)
		}
		msg := d.Format()
		for _, want := range []string{Timeout, "tree_sha=t1", "budget_sec=300", "$limits.checks_sec"} {
			if !strings.Contains(msg, want) {
				t.Fatalf("Format() = %q, want %q", msg, want)
			}
		}
	})

	t.Run("check FailureTimeout classifies as l4_timeout even with negative exit code and nil ctxErr", func(t *testing.T) {
		report := eval.Report{
			CommitSHA: "c1",
			TreeSHA:   "t1",
			Checks: []eval.CheckResult{
				{Command: "git diff --check", Passed: true},
				{Command: "go test ./...", ExitCode: -1, FailureKind: eval.FailureTimeout, Passed: false, Output: "timed out waiting"},
			},
		}
		d := suite.Diagnose("c1", "t1", report, nil, nil)
		if d == nil || d.Code != Timeout || d.BudgetSec != 300 || d.Index != 2 || !d.HasArtifact() {
			t.Fatalf("expected Timeout for FailureTimeout check, got %+v", d)
		}
	})

	t.Run("context.Canceled and non-timeout negative exit stay l4_interrupted", func(t *testing.T) {
		canceled := suite.Diagnose("c1", "t1", eval.Report{}, nil, context.Canceled)
		if canceled == nil || canceled.Code != Interrupted || canceled.HasArtifact() {
			t.Fatalf("expected Interrupted for context.Canceled, got %+v", canceled)
		}
		if strings.Contains(canceled.Format(), "$limits.checks_sec") {
			t.Fatalf("Interrupted format must not include timeout hint: %q", canceled.Format())
		}

		killed := suite.Diagnose("c1", "t1", eval.Report{
			CommitSHA: "c1",
			TreeSHA:   "t1",
			Checks: []eval.CheckResult{
				{Command: "git diff --check", Passed: true},
				{Command: "go test ./...", ExitCode: -1, FailureKind: eval.FailureInfra, Passed: false, Output: "terminated"},
			},
		}, nil, nil)
		if killed == nil || killed.Code != Interrupted || !killed.HasArtifact() {
			t.Fatalf("expected Interrupted for killed process, got %+v", killed)
		}
	})
}
