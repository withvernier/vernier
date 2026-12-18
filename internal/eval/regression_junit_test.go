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
