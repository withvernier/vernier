package mergediag

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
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
