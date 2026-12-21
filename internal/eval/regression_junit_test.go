package eval

import (
	"strings"
	"testing"
)

func TestParseJUnitRegressionBun(t *testing.T) {
	const begin = `<testsuites name="bun test"><testsuite name="f.test.ts"><testsuite name="a"><testsuite name="b">`
	const end = `</testsuite></testsuite></testsuite></testsuites>`
	const target = `<testcase file="f.test.ts" name="check" classname="b &gt; a" assertions="1">`
	const pass = target + `</testcase>`
	const fail = target + `<failure type="AssertionError"/></testcase>`
	const skip = `<testcase name="other" file="f.test.ts"><skipped/></testcase>`
	for _, tc := range []struct {
		tag, body string
		exit      int
		want      RegressionOutcome
	}{
		{"pass", skip + pass, 0, OutcomePassed},
		{"assertion", fail + skip, 1, OutcomeAssertionFailed},
		{"skip", target + `<skipped/></testcase>`, 0, OutcomeTestSkipped},
		{"missing", skip, 1, OutcomeTestNotFound},
		{"panic", strings.Replace(fail, "AssertionError", "TypeError", 1), 1, OutcomePanic},
		{"timeout", strings.Replace(fail, "AssertionError", "TimeoutError", 1), 1, OutcomeTimeout},
		{"duplicate", pass + pass, 0, OutcomeSetupFailed},
		{"extra", pass + strings.Replace(pass, "check", "other", 1), 0, OutcomeSetupFailed},
		{"different file", strings.Replace(pass, "f.test.ts", "z.test.ts", 1), 0, OutcomeSetupFailed},
		{"empty", strings.Replace(pass, `assertions="1"`, `assertions="0"`, 1), 0, OutcomeSetupFailed},
		{"bad exit", fail, 0, OutcomeSetupFailed},
		{"bad xml", pass + "<testcase>", 0, OutcomeSetupFailed},
		{"contradiction", target + `<skipped/><failure type="AssertionError"/></testcase>`, 1, OutcomeSetupFailed},
	} {
		t.Run(tc.tag, func(t *testing.T) {
			r := parseJUnitRegression([]byte(begin+tc.body+end), "bun", "f.test.ts", "a b check", tc.exit)
			if r.Outcome != tc.want || r.Passed != (tc.want == OutcomePassed) || r.TestSkipped != (tc.want == OutcomeTestSkipped) || r.ExitCode != tc.exit {
				t.Fatalf("got %+v, want %s", r, tc.want)
			}
		})
	}
}

func TestParseJUnitRegressionJava(t *testing.T) {
	const prefix = `<testsuite><testcase classname="a.Foo" name="verify"`
	const suffix = `</testcase></testsuite>`
	for _, tc := range []struct {
		body string
		exit int
		want RegressionOutcome
	}{
		{`>`, 0, OutcomePassed},
		{` file="Foo.java"><failure type="org.opentest4j.AssertionFailedError"/>`, 1, OutcomeAssertionFailed},
		{`><error type="java.lang.AssertionError"/>`, 1, OutcomeSetupFailed},
		{`><failure message="AssertionError"/>`, 1, OutcomeSetupFailed},
		{` file="Bar.java">`, 0, OutcomeSetupFailed},
		{`>` + suffix + `<testsuite><testcase name="x">`, 0, OutcomeSetupFailed},
	} {
		r := parseJUnitRegression([]byte(prefix+tc.body+suffix), "junit", "Foo.java", "a.Foo#verify", tc.exit)
		if r.Outcome != tc.want {
			t.Errorf("%s: got %+v, want %s", tc.body, r, tc.want)
		}
	}
}

func TestParseJUnitRegressionSuiteErrors(t *testing.T) {
	const skipped = `<testcase classname="a.Foo" name="other"><skipped/></testcase>`
	for _, tc := range []struct {
		tag  string
		xml  string
		exit int
		want RegressionOutcome
	}{
		{
			tag:  "timeout error with suite errors count",
			xml:  `<testsuite tests="2" failures="0" errors="1">` + skipped + `<testcase classname="a.Foo" name="verify"><error type="java.util.concurrent.TimeoutException">timed out</error></testcase></testsuite>`,
			exit: 1,
			want: OutcomeTimeout,
		},
		{
			tag:  "runtime error with nested testsuites errors count",
			xml:  `<testsuites tests="2" failures="0" errors="1"><testsuite name="a.Foo" tests="2" failures="0" errors="1">` + skipped + `<testcase classname="a.Foo" name="verify"><error type="RuntimeException">boom</error></testcase></testsuite></testsuites>`,
			exit: 1,
			want: OutcomePanic,
		},
		{
			tag:  "suite-level error without testcase error",
			xml:  `<testsuite tests="0" failures="0" errors="1"></testsuite>`,
			exit: 1,
			want: OutcomeSetupFailed,
		},
		{
			tag:  "suite-level error with only passing testcase",
			xml:  `<testsuite tests="1" failures="0" errors="1"><testcase classname="a.Foo" name="verify"/></testsuite>`,
			exit: 0,
			want: OutcomeSetupFailed,
		},
		{
			tag:  "mismatched zero errors attr with testcase error",
			xml:  `<testsuite tests="1" failures="0" errors="0"><testcase classname="a.Foo" name="verify"><error type="RuntimeException">boom</error></testcase></testsuite>`,
			exit: 1,
			want: OutcomeSetupFailed,
		},
	} {
		t.Run(tc.tag, func(t *testing.T) {
			r := parseJUnitRegression([]byte(tc.xml), "junit", "Foo.java", "a.Foo#verify", tc.exit)
			if r.Outcome != tc.want || r.ExitCode != tc.exit {
				t.Fatalf("got %+v, want %s", r, tc.want)
			}
		})
	}
}

func TestParseJUnitRegressionEmptyAndSkippedAttr(t *testing.T) {
	for _, tc := range []struct {
		name string
		xml  string
		exit int
		want RegressionOutcome
	}{
		{
			name: "empty testsuites with exit 0",
			xml:  `<testsuites/>`,
			exit: 0,
			want: OutcomeSetupFailed,
		},
		{
			name: "empty testsuite with exit 0",
			xml:  `<testsuite tests="0" failures="0" errors="0"/>`,
			exit: 0,
			want: OutcomeSetupFailed,
		},
		{
			name: "mismatched skipped attribute",
			xml:  `<testsuite tests="1" skipped="1"><testcase classname="a.Foo" name="verify"/></testsuite>`,
			exit: 0,
			want: OutcomeSetupFailed,
		},
		{
			name: "truncated xml stream",
			xml:  `<testsuites><testsuite name="a.Foo"><testcase classname="a.Foo" name="verify"/>`,
			exit: 0,
			want: OutcomeSetupFailed,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := parseJUnitRegression([]byte(tc.xml), "junit", "Foo.java", "a.Foo#verify", tc.exit)
			if r.Outcome != tc.want || r.Passed {
				t.Fatalf("got %+v, want %s (Passed=false)", r, tc.want)
			}
		})
	}
}

func TestParseJUnitFactsAndValidation(t *testing.T) {
	t.Run("normal passing suite with one skipped test", func(t *testing.T) {
		raw := `<testsuites tests="3" failures="0" errors="0" skipped="1"><testsuite name="s" tests="3" failures="0" errors="0" skipped="1"><testcase name="a"/><testcase name="b"/><testcase name="c"><skipped/></testcase></testsuite></testsuites>`
		facts, ok := parseJUnitFacts([]byte(raw))
		if !ok || !facts.RunnerCompleted || facts.TestsRun != 2 || facts.TestsPassed != 2 || facts.TestsFailed != 0 || facts.TestsSkipped != 1 {
			t.Fatalf("unexpected facts: ok=%v facts=%+v", ok, facts)
		}
		if reason := validateJUnitFacts(facts, ok); reason != "" {
			t.Fatalf("expected valid JUnit facts, got: %s", reason)
		}
	})

	t.Run("rejects empty all-skipped failed and truncated reports", func(t *testing.T) {
		for _, tc := range []struct {
			name          string
			xml           string
			wantCompleted bool
			wantRun       int
			wantSkipped   int
		}{
			{"empty testsuites", `<testsuites/>`, true, 0, 0},
			{"empty testsuite", `<testsuite tests="0"/>`, true, 0, 0},
			{"all skipped", `<testsuite tests="2" skipped="2"><testcase name="a"><skipped/></testcase><testcase name="b"><skipped/></testcase></testsuite>`, true, 0, 2},
			{"failed test on exit 0", `<testsuite tests="1" failures="1"><testcase name="a"><failure type="AssertionError"/></testcase></testsuite>`, true, 1, 0},
			{"truncated xml", `<testsuites><testsuite><testcase name="a"/>`, false, 0, 0},
			{"mismatched skipped attr", `<testsuite tests="1" skipped="1"><testcase name="a"/></testsuite>`, false, 0, 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				facts, ok := parseJUnitFacts([]byte(tc.xml))
				if facts.RunnerCompleted != tc.wantCompleted || facts.TestsRun != tc.wantRun || facts.TestsSkipped != tc.wantSkipped {
					t.Fatalf("facts=%+v ok=%v, want completed=%v run=%d skipped=%d", facts, ok, tc.wantCompleted, tc.wantRun, tc.wantSkipped)
				}
				if reason := validateJUnitFacts(facts, ok); reason == "" {
					t.Fatalf("expected validation failure for %s", tc.name)
				}
			})
		}
	})
}

func TestEvaluateJUnitStdoutCommands(t *testing.T) {
	repo := newGoFixtureRepo(t)
	ref, _ := repo.commitAll("junit stdout fixture")

	for _, tc := range []struct {
		name      string
		cmd       string
		wantPass  bool
		wantRun   int
		wantCompl bool
	}{
		{
			name:      "valid junit report passes with facts_v1",
			cmd:       `printf '<testsuites><testsuite name="s" tests="2" skipped="1"><testcase name="ok"/><testcase name="sk"><skipped/></testcase></testsuite></testsuites>\n'`,
			wantPass:  true,
			wantRun:   1,
			wantCompl: true,
		},
		{
			name:      "empty testsuites fails even on exit 0",
			cmd:       `printf '<testsuites/>\n'`,
			wantPass:  false,
			wantRun:   0,
			wantCompl: true,
		},
		{
			name:      "all skipped fails even on exit 0",
			cmd:       `printf '<testsuite tests="1" skipped="1"><testcase name="sk"><skipped/></testcase></testsuite>\n'`,
			wantPass:  false,
			wantRun:   0,
			wantCompl: true,
		},
		{
			name:      "truncated junit fails even on exit 0",
			cmd:       `printf '<testsuites><testsuite><testcase name="ok"/>'`,
			wantPass:  false,
			wantRun:   0,
			wantCompl: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := Evaluate(t.Context(), Request{RepoDir: repo.dir, Ref: ref, Commands: []string{tc.cmd}})
			if err != nil {
				t.Fatal(err)
			}
			if rep.Passed != tc.wantPass || rep.Checks[0].ExitCode != 0 || rep.FactsV1 == nil {
				t.Fatalf("passed=%v exit=%d facts=%+v out=%q", rep.Passed, rep.Checks[0].ExitCode, rep.FactsV1, rep.Checks[0].Output)
			}
			if rep.FactsV1.TestsRun != tc.wantRun || rep.FactsV1.RunnerCompleted != tc.wantCompl {
				t.Fatalf("unexpected facts_v1: %+v", rep.FactsV1)
			}
			if tc.wantPass {
				if err := ValidateReportEvidence(rep); err != nil {
					t.Fatalf("ValidateReportEvidence failed: %v", err)
				}
			}
		})
	}
}
