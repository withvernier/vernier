package agentcli

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/agentcli/codecheck"
	"vernier/internal/eval"
)

func TestAgentCLIEvaluateMutateDefaultBaseFollowsRef(t *testing.T) {
	repoDir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(repoDir); err == nil {
		repoDir = resolved
	}
	git := func(args ...string) string { return runCLITestGit(t, repoDir, args...) }
	write := func(rel, body string) { writeCLITestFile(t, repoDir, rel, body) }

	git("init", "-b", "main", "--template=")
	write("go.mod", "module example.com/mutref\n\ngo 1.24\n")
	write("calc/calc.go", "package calc\n\nfunc CheckA(x int) bool { return false }\n\nfunc CheckB(x int) bool { return false }\n")
	git("add", "-A")
	git("commit", "-m", "c1 base")

	write("calc/calc.go", "package calc\n\nfunc CheckA(x int) bool {\n\treturn x >= 10\n}\n\nfunc CheckB(x int) bool { return false }\n")
	write("calc/calc_test.go", `package calc

import "testing"

func TestCheckA(t *testing.T) {
	if CheckA(9) {
		t.Fatal("9 must be false")
	}
	if !CheckA(10) {
		t.Fatal("10 must be true")
	}
}
`)
	git("add", "-A")
	git("commit", "-m", "c2 implement CheckA")
	c2 := git("rev-parse", "--verify", "HEAD^{commit}")

	write("calc/calc.go", "package calc\n\nfunc CheckA(x int) bool {\n\treturn x >= 10\n}\n\nfunc CheckB(x int) bool {\n\treturn x < 5 && x > 0\n}\n")
	write("calc/calc_test.go", `package calc

import "testing"

func TestCheckA(t *testing.T) {
	if CheckA(9) {
		t.Fatal("9 must be false")
	}
	if !CheckA(10) {
		t.Fatal("10 must be true")
	}
}

func TestCheckBWeak(t *testing.T) {
	if !CheckB(3) {
		t.Fatal("3 must be true")
	}
}
`)
	git("add", "-A")
	git("commit", "-m", "c3 implement CheckB")

	// Evaluating c2 with -mutate and WITHOUT -mutate-base must diff c1..c2 (using <c2>~1),
	// mutating only CheckA rather than HEAD~1..c2.
	var outC2 bytes.Buffer
	err := RunAgent(t.Context(), "vrn", []string{
		"agent", "evaluate",
		"-dir", repoDir,
		"-ref", c2,
		"-timeout", "30s",
		"-mutate",
		"-mutate-min-score", "1",
		"-cmd", "go test ./...",
	}, strings.NewReader(""), &outC2)
	if err != nil {
		t.Fatalf("evaluate -ref c2 -mutate failed: %v\nout=%s", err, outC2.String())
	}
	var repC2 evalCLIReport
	if decErr := json.Unmarshal(outC2.Bytes(), &repC2); decErr != nil {
		t.Fatalf("decode c2 report: %v\nraw=%s", decErr, outC2.String())
	}
	if !repC2.Passed || repC2.CommitSHA != c2 || repC2.Mutation == nil || !repC2.Mutation.Enabled {
		t.Fatalf("unexpected c2 report: %+v", repC2)
	}
	if repC2.Mutation.BaseRef != c2+"~1" {
		t.Fatalf("expected BaseRef=%q, got %q", c2+"~1", repC2.Mutation.BaseRef)
	}
	if repC2.Mutation.MutantsGenerated != 1 || repC2.Mutation.MutantsTotal != 1 || repC2.Mutation.MutantsKilled != 1 {
		t.Fatalf("expected exactly 1 killed mutant from c1..c2, got %+v", repC2.Mutation)
	}
	if len(repC2.Mutation.Findings) != 1 || repC2.Mutation.Findings[0].Original != ">=" || repC2.Mutation.Findings[0].Mutated != ">" {
		t.Fatalf("expected mutant in CheckA (>= -> >), got %+v", repC2.Mutation.Findings)
	}

	// Evaluating HEAD (c3) without -mutate-base defaults to HEAD~1 and mutates c2..c3 (CheckB).
	var outHead bytes.Buffer
	errHead := RunAgent(t.Context(), "vrn", []string{
		"agent", "evaluate",
		"-dir", repoDir,
		"-timeout", "30s",
		"-mutate",
		"-mutate-min-score", "1",
		"-cmd", "go test ./...",
	}, strings.NewReader(""), &outHead)
	if errHead == nil {
		t.Fatalf("expected c3 weak tests to fail min score 1, got nil; out=%s", outHead.String())
	}
	var repHead evalCLIReport
	if decErr := json.Unmarshal(outHead.Bytes(), &repHead); decErr != nil {
		t.Fatalf("decode HEAD report: %v\nraw=%s", decErr, outHead.String())
	}
	if repHead.Mutation == nil || repHead.Mutation.BaseRef != "HEAD~1" || repHead.Mutation.MutantsGenerated != 3 {
		t.Fatalf("expected HEAD~1 base with 3 mutants from c2..c3, got %+v", repHead.Mutation)
	}
}

func TestFormatEvaluateFailureMutationIncomplete(t *testing.T) {
	report := eval.Report{
		TreeSHA:        strings.Repeat("a", 40),
		EvidenceSHA256: strings.Repeat("b", 64),
		Passed:         false,
		Mutation: &eval.MutationSummary{
			Enabled:          true,
			MutantsGenerated: 3,
			MutantsTotal:     2,
			MutantsKilled:    1,
			MutantsSurvived:  0,
			MutantsTimedOut:  1,
			MutantsErrored:   0,
			MutantsSkipped:   1,
			MutationScore:    1.0 / 3.0,
			Incomplete:       true,
			FailureReason:    "истёк общий тайм-аут мутационного тестирования",
		},
	}

	err := codecheck.FormatEvaluateFailure(report, 0)
	if err == nil {
		t.Fatal("expected non-nil error")
	}
	msg := err.Error()
	for _, want := range []string{
		"истёк общий тайм-аут мутационного тестирования",
		"score=0.33",
		"killed=1",
		"survived=0",
		"timed_out=1",
		"skipped=1",
		"errored=0",
		"tree:" + report.TreeSHA,
		"evidence:" + report.EvidenceSHA256,
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("expected FormatEvaluateFailure output %q to contain %q", msg, want)
		}
	}

	// Empty FailureReason on Incomplete still reports fallback reason and counters.
	noReason := report
	mutNoReason := *report.Mutation
	mutNoReason.FailureReason = ""
	mutNoReason.MutantsErrored = 1
	noReason.Mutation = &mutNoReason
	errNoReason := codecheck.FormatEvaluateFailure(noReason, 0)
	if errNoReason == nil || !strings.Contains(errNoReason.Error(), "не завершено") || !strings.Contains(errNoReason.Error(), "errored=1") {
		t.Fatalf("unexpected fallback message: %v", errNoReason)
	}
}
