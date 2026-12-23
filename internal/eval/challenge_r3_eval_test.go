package eval

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestChallengeR3A2JUnitXMLCommentProlog(t *testing.T) {
	t.Run("detects JUnit XML with leading comments and rejects all-skipped report", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			xml  string
		}{
			{
				name: "comment before testsuite without xml decl",
				xml:  `<!-- run --><testsuite tests="1"><testcase name="a"><skipped/></testcase></testsuite>`,
			},
			{
				name: "multiple comments and whitespace before testsuites",
				xml:  "  \n<!-- first -->\n<!-- second -->\n<testsuites tests=\"1\"><testsuite name=\"s\" tests=\"1\"><testcase name=\"a\"><skipped/></testcase></testsuite></testsuites>",
			},
			{
				name: "xml decl and comment before testsuite",
				xml:  "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!-- report -->\n<testsuite tests=\"1\"><testcase name=\"a\"><skipped/></testcase></testsuite>",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if !looksLikeJUnitXML(tc.xml) {
					t.Fatalf("looksLikeJUnitXML(%q) = false, want true", tc.xml)
				}
				facts, ok := parseJUnitFacts([]byte(tc.xml))
				if !ok || !facts.RunnerCompleted || facts.TestsRun != 0 || facts.TestsSkipped != 1 {
					t.Fatalf("unexpected facts: ok=%v facts=%+v", ok, facts)
				}
				if reason := validateJUnitFacts(facts, ok); reason == "" {
					t.Fatalf("expected all-skipped JUnit XML to be rejected")
				}
			})
		}
	})

	t.Run("rejects plain text and non-junit xml with comments", func(t *testing.T) {
		for _, sample := range []string{
			"plain log output",
			"<!-- comment --><html><body>not junit</body></html>",
			"<!-- unclosed comment <testsuite tests=\"1\"/>",
			"<?xml version=\"1.0\"?><note>mentions <testsuite</note>",
			"<testsuitefoo tests=\"1\"/>",
		} {
			if looksLikeJUnitXML(sample) {
				t.Fatalf("looksLikeJUnitXML(%q) = true, want false", sample)
			}
		}
	})
}

func TestChallengeR3A10DuplicateFailureTypeAttribute(t *testing.T) {
	head := parseJUnitRegression(
		[]byte(`<testsuite><testcase classname="C" name="m"/></testsuite>`),
		"junit", "CTest.java", "C#m", 0,
	)
	if head.Outcome != OutcomePassed {
		t.Fatalf("head outcome = %s, want %s", head.Outcome, OutcomePassed)
	}

	for _, tc := range []struct {
		name        string
		attrs       string
		wantBase    RegressionOutcome
		wantVerdict RegressionVerdict
		wantOK      bool
	}{
		{
			name:        "empty first type followed by AssertionError is rejected",
			attrs:       `type="" type="AssertionError"`,
			wantBase:    OutcomeSetupFailed,
			wantVerdict: VerdictBaseSetupFailed,
			wantOK:      false,
		},
		{
			name:        "AssertionError followed by empty type is rejected",
			attrs:       `type="AssertionError" type=""`,
			wantBase:    OutcomeSetupFailed,
			wantVerdict: VerdictBaseSetupFailed,
			wantOK:      false,
		},
		{
			name:        "two non-empty types are rejected",
			attrs:       `type="other" type="AssertionError"`,
			wantBase:    OutcomeSetupFailed,
			wantVerdict: VerdictBaseSetupFailed,
			wantOK:      false,
		},
		{
			name:        "two empty types are rejected",
			attrs:       `type="" type=""`,
			wantBase:    OutcomeSetupFailed,
			wantVerdict: VerdictBaseSetupFailed,
			wantOK:      false,
		},
		{
			name:        "single valid AssertionError confirms regression",
			attrs:       `type="AssertionError"`,
			wantBase:    OutcomeAssertionFailed,
			wantVerdict: VerdictConfirmed,
			wantOK:      true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := `<testsuite><testcase classname="C" name="m"><failure ` + tc.attrs + `/></testcase></testsuite>`
			base := parseJUnitRegression([]byte(raw), "junit", "CTest.java", "C#m", 1)
			ok, verdict, _ := classifyRegressionVerdict(base, head)
			if base.Outcome != tc.wantBase || verdict != tc.wantVerdict || ok != tc.wantOK {
				t.Fatalf("attrs=%s: got base=%s verdict=%s ok=%v, want base=%s verdict=%s ok=%v",
					tc.attrs, base.Outcome, verdict, ok, tc.wantBase, tc.wantVerdict, tc.wantOK)
			}
		})
	}
}

func TestChallengeR3A3GoPackageFailureWithZeroExit(t *testing.T) {
	t.Run("unit stream distinguishes package fail from skip and pass", func(t *testing.T) {
		const pkgP = `{"Action":"start","Package":"example.com/p"}
{"Action":"run","Package":"example.com/p","Test":"TestA"}
{"Action":"pass","Package":"example.com/p","Test":"TestA"}
{"Action":"run","Package":"example.com/p","Test":"TestB"}
{"Action":"pass","Package":"example.com/p","Test":"TestB"}
{"Action":"pass","Package":"example.com/p"}
`
		for _, tc := range []struct {
			name       string
			second     string
			wantReject bool
		}{
			{
				name: "second package fails before running tests",
				second: `{"Action":"start","Package":"example.com/q"}
{"Action":"fail","Package":"example.com/q"}
`,
				wantReject: true,
			},
			{
				name: "second package fails build before running tests",
				second: `{"Action":"build-fail","ImportPath":"example.com/q"}
{"Action":"start","Package":"example.com/q"}
{"Action":"fail","Package":"example.com/q","FailedBuild":"example.com/q"}
`,
				wantReject: true,
			},
			{
				name: "second package passes",
				second: `{"Action":"start","Package":"example.com/q"}
{"Action":"pass","Package":"example.com/q"}
`,
				wantReject: false,
			},
			{
				name: "second package skipped with no test files",
				second: `{"Action":"start","Package":"example.com/q"}
{"Action":"output","Package":"example.com/q","Output":"?   \texample.com/q\t[no test files]\n"}
{"Action":"skip","Package":"example.com/q"}
`,
				wantReject: false,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ev := newGoTestEvents(1)
				_, _ = ev.Write([]byte(pkgP + tc.second))
				ev.Finish()
				facts := ev.Facts()
				if !facts.RunnerCompleted || facts.TestsRun != 2 || facts.TestsPassed != 2 || facts.TestsFailed != 0 {
					t.Fatalf("unexpected facts: %+v", facts)
				}
				reason := validateGoTestEvents(ev)
				if (reason != "") != tc.wantReject {
					t.Fatalf("validateGoTestEvents rejected=%v (reason=%q), want %v", reason != "", reason, tc.wantReject)
				}
			})
		}
	})

	t.Run("end-to-end pipeline exit 0 rejects package fail before tests", func(t *testing.T) {
		repo := newGoFixtureRepo(t)
		repo.write("first/first_test.go", `package first
import "testing"
func TestOne(t *testing.T) {}
func TestTwo(t *testing.T) {}
`)
		repo.write("second/second_test.go", `package second
import (
	"os"
	"testing"
)
func TestMain(m *testing.M) {
	if os.Getenv("FAIL_SECOND") == "1" {
		os.Exit(1)
	}
	os.Exit(m.Run())
}
func TestSecond(t *testing.T) {}
`)
		ref, _ := repo.commitAll("two packages fixture")

		failRep, err := Evaluate(t.Context(), Request{
			RepoDir:  repo.dir,
			Ref:      ref,
			Commands: []string{"FAIL_SECOND=1 go test -count=1 ./... | cat"},
			Timeout:  30 * time.Second,
		})
		if err != nil {
			t.Fatalf("Evaluate(fail pipeline) error: %v", err)
		}
		if failRep.Passed || failRep.Checks[0].ExitCode != 0 {
			t.Fatalf("expected failed check on exit 0 pipeline, got passed=%v exit=%d out=%q",
				failRep.Passed, failRep.Checks[0].ExitCode, failRep.Checks[0].Output)
		}
		if failRep.FactsV1 == nil || failRep.FactsV1.TestsPassed != 2 || failRep.FactsV1.TestsFailed != 0 {
			t.Fatalf("expected 2 passed tests and 0 failed tests with package failure, got %+v", failRep.FactsV1)
		}

		okRep, err := Evaluate(t.Context(), Request{
			RepoDir:  repo.dir,
			Ref:      ref,
			Commands: []string{"go test -count=1 ./... | cat"},
			Timeout:  30 * time.Second,
		})
		if err != nil {
			t.Fatalf("Evaluate(ok pipeline) error: %v", err)
		}
		if !okRep.Passed || okRep.FactsV1 == nil || okRep.FactsV1.TestsPassed != 3 || okRep.FactsV1.TestsFailed != 0 {
			t.Fatalf("expected passing pipeline with 3 passed tests, got passed=%v facts=%+v out=%q",
				okRep.Passed, okRep.FactsV1, okRep.Checks[0].Output)
		}
	})
}

func TestChallengeR3A6EnvOptionsGoTestDetection(t *testing.T) {
	t.Run("goTestCommand handles env exec and command options", func(t *testing.T) {
		for _, tc := range []struct {
			cmd              string
			wantInstrumented bool
		}{
			{cmd: "env -u MODE go test -run NoMatch .", wantInstrumented: true},
			{cmd: "env -C sub go test ./...", wantInstrumented: true},
			{cmd: "env -i -u MODE -C sub FOO=1 go test ./...", wantInstrumented: true},
			{cmd: "env -iu MODE go test ./...", wantInstrumented: true},
			{cmd: "env --unset MODE go test ./...", wantInstrumented: true},
			{cmd: "env --unset=MODE go test ./...", wantInstrumented: true},
			{cmd: "env --chdir sub go test ./...", wantInstrumented: true},
			{cmd: "env -u MODE -- FOO=1 go test ./...", wantInstrumented: true},
			{cmd: "env -u go test ./...", wantInstrumented: false},
			{cmd: "exec -a mygo go test ./...", wantInstrumented: true},
			{cmd: "command -p go test ./...", wantInstrumented: true},
			{cmd: "command -v go test", wantInstrumented: false},
		} {
			script, events := goTestCommand(tc.cmd)
			if (events != nil) != tc.wantInstrumented {
				t.Fatalf("goTestCommand(%q): instrumented=%v (script=%q), want %v",
					tc.cmd, events != nil, script, tc.wantInstrumented)
			}
			if tc.wantInstrumented && !strings.Contains(script, "test -json") {
				t.Fatalf("goTestCommand(%q): missing -json in %q", tc.cmd, script)
			}
		}
	})

	t.Run("end-to-end Evaluate collects facts_v1 and rejects empty run with env -u", func(t *testing.T) {
		repo := newGoFixtureRepo(t)
		repo.write("calc/calc_test.go", `package calc
import "testing"
func TestPass(t *testing.T) {}
`)
		ref, _ := repo.commitAll("env option fixture")

		emptyRep, err := Evaluate(t.Context(), Request{
			RepoDir:  repo.dir,
			Ref:      ref,
			Commands: []string{"env -u SAMPLE_OPT go test -run ^NoSuchTest$ ./calc"},
			Timeout:  30 * time.Second,
		})
		if err != nil {
			t.Fatalf("Evaluate(empty) error: %v", err)
		}
		if emptyRep.Passed || emptyRep.Checks[0].ExitCode != 0 || emptyRep.FactsV1 == nil || emptyRep.FactsV1.TestsRun != 0 {
			t.Fatalf("expected empty env -u go test rejection with facts_v1, got passed=%v exit=%d facts=%+v",
				emptyRep.Passed, emptyRep.Checks[0].ExitCode, emptyRep.FactsV1)
		}

		passRep, err := Evaluate(t.Context(), Request{
			RepoDir:  repo.dir,
			Ref:      ref,
			Commands: []string{"env -u SAMPLE_OPT go test -run ^TestPass$ ./calc"},
			Timeout:  30 * time.Second,
		})
		if err != nil {
			t.Fatalf("Evaluate(pass) error: %v", err)
		}
		if !passRep.Passed || passRep.FactsV1 == nil || passRep.FactsV1.TestsRun != 1 || passRep.FactsV1.TestsPassed != 1 {
			t.Fatalf("expected passing env -u go test with 1 test run, got passed=%v facts=%+v out=%q",
				passRep.Passed, passRep.FactsV1, passRep.Checks[0].Output)
		}
	})
}

func TestChallengeR3A4TimeoutQuoteInTestLog(t *testing.T) {
	t.Run("unit parseGoTestRun ignores timeout text in passing test log", func(t *testing.T) {
		for _, msg := range []string{
			"example",
			"    x_test.go:5: got panic: test timed out after 1s",
			"panic: test timed out after 1s",
		} {
			raw := fmt.Sprintf(`{"Action":"run","Package":"p","Test":"TestQuote"}
{"Action":"output","Package":"p","Test":"TestQuote","Output":%q}
{"Action":"pass","Package":"p","Test":"TestQuote"}
{"Action":"pass","Package":"p"}
`, msg+"\n")
			got := parseGoTestRun([]byte(raw), "", "go test", "TestQuote", 0, 10, false, nil)
			if got.Outcome != OutcomePassed || !got.Passed {
				t.Fatalf("msg=%q: got outcome=%s passed=%v, want passed", msg, got.Outcome, got.Passed)
			}
		}

		failQuote := `{"Action":"run","Package":"p","Test":"TestQuote"}
{"Action":"output","Package":"p","Test":"TestQuote","Output":"    x_test.go:5: got panic: test timed out after 1s\n"}
{"Action":"fail","Package":"p","Test":"TestQuote"}
{"Action":"fail","Package":"p"}
`
		gotFail := parseGoTestRun([]byte(failQuote), "", "go test", "TestQuote", 1, 10, false, nil)
		if gotFail.Outcome != OutcomeAssertionFailed {
			t.Fatalf("failing assertion with timeout log quote: got %s, want %s", gotFail.Outcome, OutcomeAssertionFailed)
		}

		realPanicTimeout := `{"Action":"run","Package":"p","Test":"TestSlow"}
{"Action":"output","Package":"p","Test":"TestSlow","Output":"panic: test timed out after 1s\nrunning tests:\n\tTestSlow (1s)\n"}
{"Action":"fail","Package":"p"}
`
		gotTimeout := parseGoTestRun([]byte(realPanicTimeout), "", "go test", "TestSlow", 2, 1000, false, nil)
		if gotTimeout.Outcome != OutcomeTimeout {
			t.Fatalf("real go test timeout panic: got %s, want %s", gotTimeout.Outcome, OutcomeTimeout)
		}

		gotDeadline := parseGoTestRun([]byte(`{"Action":"run","Package":"p","Test":"TestSlow"}`+"\n"), "", "go test", "TestSlow", -1, 1000, true, nil)
		if gotDeadline.Outcome != OutcomeTimeout {
			t.Fatalf("real evalCtx deadline: got %s, want %s", gotDeadline.Outcome, OutcomeTimeout)
		}
	})

	t.Run("end-to-end EvaluateRegression confirms fix when TestQuote logs timeout phrase", func(t *testing.T) {
		repo := newGoFixtureRepo(t)
		repo.write("calc/calc.go", "package calc\n\nfunc Fixed() bool { return false }\n")
		baseCommit, _ := repo.commitAll("base")

		repo.write("calc/calc.go", "package calc\n\nfunc Fixed() bool { return true }\n")
		repo.write("calc/quote_test.go", `package calc

import "testing"

func TestQuote(t *testing.T) {
	t.Log("got panic: test timed out after 1s")
	if !Fixed() {
		t.Fatal("not fixed")
	}
}
`)
		headCommit, _ := repo.commitAll("head with TestQuote")

		rep, err := EvaluateRegression(t.Context(), RegressionRequest{
			RepoDir: repo.dir,
			BaseRef: baseCommit,
			HeadRef: headCommit,
			Package: "./calc",
			Test:    "TestQuote",
			Timeout: 30 * time.Second,
		})
		if err != nil {
			t.Fatalf("EvaluateRegression error: %v", err)
		}
		if !rep.Passed || rep.Verdict != VerdictConfirmed ||
			rep.BaseRun.Outcome != OutcomeAssertionFailed || rep.HeadRun.Outcome != OutcomePassed {
			t.Fatalf("unexpected regression report: passed=%v verdict=%s base=%s head=%s",
				rep.Passed, rep.Verdict, rep.BaseRun.Outcome, rep.HeadRun.Outcome)
		}
	})
}

func TestChallengeR3A5BuildOutputWarningNotBuildFailed(t *testing.T) {
	t.Run("build-output warning with passing test is passed while build-fail is build_failed", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			stream   string
			exitCode int
			want     RegressionOutcome
		}{
			{
				name: "compiler warning in build-output with passing test",
				stream: `{"Action":"build-output","ImportPath":"p","Output":"warning: unused variable\n"}
{"Action":"run","Package":"p","Test":"TestPass"}
{"Action":"pass","Package":"p","Test":"TestPass"}
{"Action":"pass","Package":"p"}
`,
				exitCode: 0,
				want:     OutcomePassed,
			},
			{
				name: "compiler warning mentioning build error substring with passing test",
				stream: `{"Action":"build-output","ImportPath":"p","Output":"warn.c:2:2: warning: undefined: macro [-W#warnings]\n"}
{"Action":"run","Package":"p","Test":"TestPass"}
{"Action":"pass","Package":"p","Test":"TestPass"}
{"Action":"pass","Package":"p"}
`,
				exitCode: 0,
				want:     OutcomePassed,
			},
			{
				name: "compiler warning in build-output with assertion failure",
				stream: `{"Action":"build-output","ImportPath":"p","Output":"warning: unused variable\n"}
{"Action":"run","Package":"p","Test":"TestPass"}
{"Action":"fail","Package":"p","Test":"TestPass"}
{"Action":"fail","Package":"p"}
`,
				exitCode: 1,
				want:     OutcomeAssertionFailed,
			},
			{
				name: "explicit build-fail event",
				stream: `{"Action":"build-output","ImportPath":"p","Output":"./a.go:3:1: undefined: Missing\n"}
{"Action":"build-fail","ImportPath":"p"}
{"Action":"fail","Package":"p","FailedBuild":"p"}
`,
				exitCode: 1,
				want:     OutcomeBuildFailed,
			},
			{
				name: "failed build field without build-fail line",
				stream: `{"Action":"fail","Package":"p","FailedBuild":"p"}
`,
				exitCode: 1,
				want:     OutcomeBuildFailed,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got := parseGoTestRun([]byte(tc.stream), "", "go test", "TestPass", tc.exitCode, 10, false, nil)
				if got.Outcome != tc.want {
					t.Fatalf("got outcome=%s, want %s", got.Outcome, tc.want)
				}
			})
		}
	})

	t.Run("end-to-end EvaluateRegression passes with C compiler warning via cgo", func(t *testing.T) {
		repo := newGoFixtureRepo(t)
		uniqueTag := "// build-instance: " + repo.dir + "\n"
		repo.write("calc/warn.go", uniqueTag+`package calc

/*
#warning test warning from challenge r3
*/
import "C"

func Ready() bool { return false }
`)
		baseCommit, _ := repo.commitAll("base with cgo warning")

		repo.write("calc/warn.go", uniqueTag+`package calc

/*
#warning test warning from challenge r3
*/
import "C"

func Ready() bool { return true }
`)
		repo.write("calc/warn_test.go", `package calc

import "testing"

func TestPassWithWarning(t *testing.T) {
	if !Ready() {
		t.Fatal("not ready")
	}
}
`)
		headCommit, _ := repo.commitAll("head with cgo warning")

		rep, err := EvaluateRegression(t.Context(), RegressionRequest{
			RepoDir: repo.dir,
			BaseRef: baseCommit,
			HeadRef: headCommit,
			Package: "./calc",
			Test:    "TestPassWithWarning",
			Timeout: 30 * time.Second,
		})
		if err != nil {
			t.Fatalf("EvaluateRegression error: %v", err)
		}
		if !strings.Contains(rep.HeadRun.Output, "test warning from challenge r3") {
			t.Fatalf("expected fresh C compiler warning in head output, got %q", rep.HeadRun.Output)
		}
		if !rep.Passed || rep.Verdict != VerdictConfirmed ||
			rep.BaseRun.Outcome != OutcomeAssertionFailed || rep.HeadRun.Outcome != OutcomePassed {
			t.Fatalf("unexpected regression report with cgo warning: passed=%v verdict=%s base=%s head=%s headOut=%q",
				rep.Passed, rep.Verdict, rep.BaseRun.Outcome, rep.HeadRun.Outcome, rep.HeadRun.Output)
		}
	})
}
