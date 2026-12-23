package eval

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func buildTestAllSkippedJUnitXML(count int) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	fmt.Fprintf(&b, `<testsuite name="skipped_suite" tests="%d" failures="0" errors="0" skipped="%d">`+"\n", count, count)
	for i := 1; i <= count; i++ {
		fmt.Fprintf(&b, `  <testcase classname="com.example.Skipped" name="testSkip_%04d"><skipped/></testcase>`+"\n", i)
	}
	b.WriteString("</testsuite>\n")
	return b.String()
}

func buildTestMultiSuitePassingJUnitXML(suite1Count, suite2Count int) string {
	total := suite1Count + suite2Count
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	fmt.Fprintf(&b, `<testsuites name="all" tests="%d" failures="0" errors="0" skipped="0">`+"\n", total)
	fmt.Fprintf(&b, `  <testsuite name="suite_one" tests="%d" failures="0" errors="0" skipped="0">`+"\n", suite1Count)
	for i := 1; i <= suite1Count; i++ {
		fmt.Fprintf(&b, `    <testcase classname="com.example.service.SuiteOneTest" name="testPassingScenarioOne_%04d" time="0.001"/>`+"\n", i)
	}
	b.WriteString("  </testsuite>\n")
	fmt.Fprintf(&b, `  <testsuite name="suite_two" tests="%d" failures="0" errors="0" skipped="0">`+"\n", suite2Count)
	for i := 1; i <= suite2Count; i++ {
		fmt.Fprintf(&b, `    <testcase classname="com.example.service.SuiteTwoTest" name="testPassingScenarioTwo_%04d" time="0.001"/>`+"\n", i)
	}
	b.WriteString("  </testsuite>\n")
	b.WriteString("</testsuites>\n")
	return b.String()
}

func buildTestBoundaryAlignedJUnitXML(t *testing.T) string {
	t.Helper()
	for s2 := 79; s2 >= 1; s2-- {
		s1 := 80 - s2
		cand := buildTestMultiSuitePassingJUnitXML(s1, s2)
		idx := strings.Index(cand, `<testsuite name="suite_two"`)
		rem := len(cand) - idx
		if rem <= MaxOutputBytes && MaxOutputBytes-rem <= 150 {
			extra := MaxOutputBytes - rem
			suiteTwoName := "suite_two" + strings.Repeat("_x", extra/2)
			if extra%2 == 1 {
				suiteTwoName += "z"
			}
			return strings.Replace(cand, `name="suite_two"`, `name="`+suiteTwoName+`"`, 1)
		}
	}
	t.Fatal("failed to construct boundary-aligned multi-suite JUnit XML")
	return ""
}

func TestJUnitStdoutCaptureBehavior(t *testing.T) {
	t.Run("chunked single-byte writes with leading whitespace", func(t *testing.T) {
		raw := "  \n\t " + buildTestMultiSuitePassingJUnitXML(2, 3)
		cap := newJUnitStdoutCapture(maxJUnitCaptureBytes)
		for i := 0; i < len(raw); i++ {
			if _, err := cap.Write([]byte{raw[i]}); err != nil {
				t.Fatalf("Write failed: %v", err)
			}
		}
		facts, parsed, detected := cap.Facts()
		if !detected || !parsed || !facts.RunnerCompleted || facts.TestsRun != 5 || facts.TestsPassed != 5 {
			t.Fatalf("unexpected facts: detected=%v parsed=%v facts=%+v", detected, parsed, facts)
		}
	})

	t.Run("ignores non-xml stdout without buffering", func(t *testing.T) {
		for _, sample := range []string{
			"plain log output " + strings.Repeat("x", 32*1024),
			"<html><body>not junit</body></html>",
			"<testcase name=\"orphan\"/>",
			`<?xml version="1.0"?><svg><rect/></svg>`,
		} {
			cap := newJUnitStdoutCapture(1024)
			if _, err := cap.Write([]byte(sample)); err != nil {
				t.Fatalf("Write failed: %v", err)
			}
			_, _, detected := cap.Facts()
			if detected {
				t.Fatalf("expected detected=false for sample %q", sample[:min(len(sample), 40)])
			}
		}
		cap := newJUnitStdoutCapture(1024)
		_, _ = cap.Write([]byte("plain log line\n"))
		_, _ = cap.Write([]byte(strings.Repeat("y", 4096)))
		if cap.state != junitCaptureIgnored || cap.buf != nil {
			t.Fatalf("expected non-XML capture to drop buffer, state=%v bufLen=%d", cap.state, len(cap.buf))
		}
	})

	t.Run("overflow fails closed with RunnerCompleted=false", func(t *testing.T) {
		raw := buildTestMultiSuitePassingJUnitXML(10, 10)
		cap := newJUnitStdoutCapture(256)
		if _, err := cap.Write([]byte(raw)); err != nil {
			t.Fatalf("Write failed: %v", err)
		}
		facts, parsed, detected := cap.Facts()
		if !detected || parsed || facts.RunnerCompleted {
			t.Fatalf("expected fail-closed overflow, got detected=%v parsed=%v facts=%+v", detected, parsed, facts)
		}
		if reason := validateJUnitFacts(facts, parsed); reason == "" {
			t.Fatal("expected validateJUnitFacts to reject overflowed JUnit XML")
		}
	})

	t.Run("exact capacity limit parses cleanly", func(t *testing.T) {
		raw := `<testsuite tests="1"><testcase name="ok"/></testsuite>`
		cap := newJUnitStdoutCapture(len(raw))
		if _, err := cap.Write([]byte(raw)); err != nil {
			t.Fatalf("Write failed: %v", err)
		}
		facts, parsed, detected := cap.Facts()
		if !detected || !parsed || !facts.RunnerCompleted || facts.TestsRun != 1 || facts.TestsPassed != 1 {
			t.Fatalf("unexpected exact-cap result: detected=%v parsed=%v facts=%+v", detected, parsed, facts)
		}
	})
}

func TestEvaluateJUnitStdoutOver8KiB(t *testing.T) {
	repo := newGoFixtureRepo(t)
	skipLargeXML := buildTestAllSkippedJUnitXML(160)
	passMidCutXML := buildTestMultiSuitePassingJUnitXML(40, 40)
	passBoundaryXML := buildTestBoundaryAlignedJUnitXML(t)

	if len(skipLargeXML) <= MaxOutputBytes || len(passMidCutXML) <= MaxOutputBytes || len(passBoundaryXML) <= MaxOutputBytes {
		t.Fatalf("expected >%d byte fixtures, got skip=%d mid=%d boundary=%d",
			MaxOutputBytes, len(skipLargeXML), len(passMidCutXML), len(passBoundaryXML))
	}

	repo.write("junit_skip_large.xml", skipLargeXML)
	repo.write("junit_pass_mid.xml", passMidCutXML)
	repo.write("junit_pass_boundary.xml", passBoundaryXML)
	ref, _ := repo.commitAll("add large junit xml fixtures")

	t.Run("all-skipped over 8 KiB is rejected fail-closed", func(t *testing.T) {
		rep, err := Evaluate(t.Context(), Request{
			RepoDir:  repo.dir,
			Ref:      ref,
			Commands: []string{"cat junit_skip_large.xml"},
			Timeout:  30 * time.Second,
		})
		if err != nil {
			t.Fatalf("Evaluate error: %v", err)
		}
		if rep.Passed || rep.Checks[0].FailureKind != FailureAssertion {
			t.Fatalf("expected Passed=false assertion failure, got passed=%v kind=%q", rep.Passed, rep.Checks[0].FailureKind)
		}
		if rep.FactsV1 == nil || rep.FactsV1.TestsRun != 0 || rep.FactsV1.TestsSkipped != 160 || !rep.FactsV1.RunnerCompleted {
			t.Fatalf("unexpected FactsV1: %+v", rep.FactsV1)
		}
		if len(rep.Checks[0].Output) > MaxOutputBytes {
			t.Fatalf("expected output bounded to %d, got %d", MaxOutputBytes, len(rep.Checks[0].Output))
		}
	})

	for _, tc := range []struct {
		name string
		cmd  string
	}{
		{"multi-suite passing mid-cut over 8 KiB", "cat junit_pass_mid.xml"},
		{"multi-suite passing boundary-cut over 8 KiB", "cat junit_pass_boundary.xml"},
		{"multi-suite passing over 8 KiB with stderr noise", "echo 'warn: noisy stderr' >&2; cat junit_pass_mid.xml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := Evaluate(t.Context(), Request{
				RepoDir:  repo.dir,
				Ref:      ref,
				Commands: []string{tc.cmd},
				Timeout:  30 * time.Second,
			})
			if err != nil {
				t.Fatalf("Evaluate error: %v", err)
			}
			if !rep.Passed {
				t.Fatalf("expected Passed=true, got false (kind=%q facts=%+v out=%q)", rep.Checks[0].FailureKind, rep.FactsV1, rep.Checks[0].Output)
			}
			if err := ValidateReportEvidence(rep); err != nil {
				t.Fatalf("ValidateReportEvidence failed: %v", err)
			}
			if rep.FactsV1 == nil || rep.FactsV1.TestsRun != 80 || rep.FactsV1.TestsPassed != 80 || !rep.FactsV1.RunnerCompleted {
				t.Fatalf("unexpected FactsV1: %+v", rep.FactsV1)
			}
			if len(rep.Checks[0].Output) > MaxOutputBytes {
				t.Fatalf("expected output bounded to %d, got %d", MaxOutputBytes, len(rep.Checks[0].Output))
			}
		})
	}
}

func TestEvaluateRegressionNonASCIIUTF8Paths(t *testing.T) {
	t.Run("read-only regression test with non-ASCII UTF-8 fixtures passes", func(t *testing.T) {
		repo := newGoFixtureRepo(t)
		repo.write("calc/calc.go", `package calc

func SumPositive(nums []int) int {
	total := 0
	for _, n := range nums {
		total += n
	}
	return total
}
`)
		repo.write("calc/calc_test.go", `package calc

import "testing"

func TestBasic(t *testing.T) {
	if SumPositive([]int{1, 2}) != 3 {
		t.Fatal("bad")
	}
}
`)
		baseCommit, _ := repo.commitAll("base buggy")

		repo.write("calc/calc.go", `package calc

func SumPositive(nums []int) int {
	total := 0
	for _, n := range nums {
		if n > 0 {
			total += n
		}
	}
	return total
}
`)
		repo.write("calc/testdata/данные/ожидаемое.txt", "7\n")
		repo.write("calc/regression_test.go", `package calc

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestRegressionUTF8Fixture(t *testing.T) {
	raw, err := os.ReadFile("testdata/данные/ожидаемое.txt")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	want, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	if got := SumPositive([]int{4, -10, 3}); got != want {
		t.Fatalf("SumPositive = %d, want %d", got, want)
	}
}
`)
		headCommit, _ := repo.commitAll("head fix with utf8 fixture")

		rep, err := EvaluateRegression(t.Context(), RegressionRequest{
			RepoDir: repo.dir,
			BaseRef: baseCommit,
			HeadRef: headCommit,
			Package: "./calc",
			Test:    "TestRegressionUTF8Fixture",
			Timeout: 30 * time.Second,
		})
		if err != nil {
			t.Fatalf("EvaluateRegression error: %v", err)
		}
		if !rep.Passed || rep.Verdict != VerdictConfirmed || rep.BaseRun.DirtyAfterEval || rep.HeadRun.DirtyAfterEval {
			t.Fatalf("expected confirmed clean regression, got passed=%v verdict=%q reason=%q base_dirty=%v(%q) head_dirty=%v(%q)",
				rep.Passed, rep.Verdict, rep.FailureReason,
				rep.BaseRun.DirtyAfterEval, rep.BaseRun.DirtyFiles,
				rep.HeadRun.DirtyAfterEval, rep.HeadRun.DirtyFiles)
		}
		if !slices.Contains(rep.TestFiles, "calc/testdata/данные/ожидаемое.txt") {
			t.Fatalf("missing UTF-8 fixture in TestFiles: %v", rep.TestFiles)
		}
	})

	t.Run("unexpected non-ASCII UTF-8 write is still caught as dirty with unquoted path", func(t *testing.T) {
		repo := newGoFixtureRepo(t)
		ref, _ := repo.commitAll("utf8 dirty check")

		rep, err := Evaluate(t.Context(), Request{
			RepoDir:  repo.dir,
			Ref:      ref,
			Commands: []string{"printf 'dirty' > 'артефакт.txt'"},
			Timeout:  30 * time.Second,
		})
		if err != nil {
			t.Fatalf("Evaluate error: %v", err)
		}
		if rep.Passed || !rep.DirtyAfterEval {
			t.Fatalf("expected dirty failure, got passed=%v dirty=%v files=%q", rep.Passed, rep.DirtyAfterEval, rep.DirtyFiles)
		}
		if !slices.Contains(rep.DirtyFiles, "артефакт.txt") {
			t.Fatalf("expected unquoted UTF-8 path in DirtyFiles, got %q", rep.DirtyFiles)
		}
	})
}
