package eval

import (
	"reflect"
	"strings"
	"testing"
)

func TestJUnitLibraryRejectsAmbiguousReports(t *testing.T) {
	const target = `<testcase classname="a.Foo" name="verify"/>`
	for _, tc := range []struct {
		name, xml   string
		wantSkipped int
	}{
		{"second root", `<testsuite>` + target + `</testsuite><testsuite/>`, 0},
		{"trailing text", `<testsuite>` + target + `</testsuite>unexpected`, 0},
		{"duplicate suite attribute", `<testsuite tests="0" tests="1">` + target + `</testsuite>`, 0},
		{"duplicate testcase attribute", `<testsuite><testcase classname="a.Foo" name="other" name="verify"/></testsuite>`, 0},
		{"namespaced duplicate attribute", `<testsuite xmlns:x="urn:example"><testcase classname="a.Foo" x:name="other" name="verify"/></testsuite>`, 0},
		{"contradictory status", `<testsuite><testcase classname="a.Foo" name="verify"><failure/><skipped/></testcase></testsuite>`, 0},
		{"namespaced status", `<testsuite xmlns:x="urn:example"><testcase classname="a.Foo" name="verify"><x:failure/></testcase></testsuite>`, 0},
		{"duplicate status attribute", `<testsuite><testcase classname="a.Foo" name="verify"><failure type="Error" type="AssertionError"/></testcase></testsuite>`, 0},
		{"unknown testcase child", `<testsuite><testcase classname="a.Foo" name="verify"><pending/></testcase></testsuite>`, 0},
		{"unknown suite child", `<testsuite><wrapper>` + target + `</wrapper></testsuite>`, 0},
		{"nested suite count mismatch", `<testsuites tests="1"><testsuite tests="2">` + target + `</testsuite></testsuites>`, 0},
		{"wrapper count mismatch", `<testsuites tests="2"><testsuite tests="1">` + target + `</testsuite></testsuites>`, 0},
		{"unnormalized count", `<testsuite tests="01">` + target + `</testsuite>`, 0},
		{"truncated after skipped testcase", `<testsuite><testcase name="other"><skipped/></testcase>` + target, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			facts, parsed, detected := feedJUnitStream([]byte(tc.xml), maxJUnitCaptureBytes, 3)
			if !detected || parsed || !reflect.DeepEqual(facts, TestRunFacts{TestsSkipped: tc.wantSkipped}) {
				t.Fatalf("stream got detected=%v parsed=%v facts=%+v", detected, parsed, facts)
			}
			for _, exit := range []int{0, 1} {
				got := parseJUnitRegression([]byte(tc.xml), "junit", "Foo.java", "a.Foo#verify", exit)
				if want := (RegressionRunResult{ExitCode: exit, Outcome: OutcomeSetupFailed}); !reflect.DeepEqual(got, want) {
					t.Fatalf("regression got %+v, want %+v", got, want)
				}
			}
		})
	}
}

func TestJUnitLibraryCountsNestedCasesAndIgnoresOpaqueContent(t *testing.T) {
	raw := []byte("\xef\xbb\xbf<?xml version=\"1.0\"?><!-- runner -->" +
		`<testsuites tests="4" failures="1" errors="1" skipped="1">
			<testsuite tests="4" failures="1" errors="1" skipped="1">
				<system-out><!-- unmatched ]]> for content extraction --><testcase name="ignored"/></system-out>
				<testcase name="pass"><properties><property name="mode" value="fast"/></properties></testcase>
				<testsuite tests="3" failures="1" errors="1" skipped="1">
					<testcase name="fail"><failure><!-- unmatched <![CDATA[ --></failure></testcase>
					<testcase name="error"><error><![CDATA[<testcase name="ignored"/>]]></error></testcase>
					<testcase name="skip"><skipped/></testcase>
				</testsuite>
			</testsuite>
		</testsuites>`)
	facts, parsed, detected := feedJUnitStream(raw, maxJUnitCaptureBytes, 1)
	want := TestRunFacts{TestsRun: 3, TestsPassed: 1, TestsFailed: 2, TestsSkipped: 1, RunnerCompleted: true}
	if !detected || !parsed || !reflect.DeepEqual(facts, want) || validateJUnitFacts(facts, parsed) == "" {
		t.Fatalf("stream got detected=%v parsed=%v facts=%+v, want %+v and rejection at exit 0", detected, parsed, facts, want)
	}
}

func TestJUnitLibraryBunPreservesSuitePathAndType(t *testing.T) {
	const report = `<testsuite name="f&amp;b.test.ts" tests="2" failures="1" skipped="1">
		<testsuite name="outer &gt; block" tests="2" failures="1" skipped="1">
			<testcase file="f&amp;b.test.ts" name="other"><skipped/></testcase>
			<testsuite name="inner" tests="1" failures="1">
				<testcase file="f&amp;b.test.ts" classname="inner &gt; outer" name="check &quot;x&quot;" assertions="1">
					<failure type="&#65;ssertionError">failed</failure>
				</testcase>
			</testsuite>
		</testsuite>
	</testsuite>`
	const file, target = "f&b.test.ts", `outer > block inner check "x"`
	got := parseJUnitRegression([]byte(report), "bun", file, target, 1)
	if got.Outcome != OutcomeAssertionFailed || !got.TestExecuted || !got.TestFailed {
		t.Fatalf("asserted failure got %+v", got)
	}
	noAssertions := strings.Replace(report, `assertions="1"`, `assertions="0"`, 1)
	got = parseJUnitRegression([]byte(noAssertions), "bun", file, target, 1)
	if got.Outcome != OutcomeSetupFailed || !got.TestExecuted || !got.TestFailed {
		t.Fatalf("failure without assertions got %+v", got)
	}
}

func TestJUnitLibraryPreservesRootWrapperPolicy(t *testing.T) {
	raw := []byte(`<testsuites tests="1"><testcase classname="a.Foo" name="verify"/></testsuites>`)
	facts, parsed, detected := feedJUnitStream(raw, maxJUnitCaptureBytes, 2)
	want := TestRunFacts{TestsRun: 1, TestsPassed: 1, RunnerCompleted: true}
	if !detected || !parsed || !reflect.DeepEqual(facts, want) {
		t.Fatalf("stream got detected=%v parsed=%v facts=%+v, want %+v", detected, parsed, facts, want)
	}
	got := parseJUnitRegression(raw, "junit", "Foo.java", "a.Foo#verify", 0)
	if got.Outcome != OutcomeSetupFailed {
		t.Fatalf("direct testcase in testsuites got %+v", got)
	}
}
