package eval

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func buildCommentAllSkippedJUnitXML(prolog string, count int) string {
	var b strings.Builder
	b.WriteString(prolog)
	fmt.Fprintf(&b, `<testsuite name="skipped_suite" tests="%d" failures="0" errors="0" skipped="%d">`+"\n", count, count)
	for i := 1; i <= count; i++ {
		fmt.Fprintf(&b, `  <testcase classname="com.example.Skipped" name="testSkip_%04d"><skipped/></testcase>`+"\n", i)
	}
	b.WriteString("</testsuite>\n")
	return b.String()
}

func TestJUnitStdoutCaptureXMLPrologValid(t *testing.T) {
	for _, tc := range []struct {
		name        string
		raw         string
		wantRun     int
		wantPassed  int
		wantSkipped int
	}{
		{
			name:        "single comment without xml decl",
			raw:         `<!-- run --><testsuite tests="1"><testcase name="a"><skipped/></testcase></testsuite>`,
			wantSkipped: 1,
		},
		{
			name:       "empty comment and dash inside comment",
			raw:        `<!----><!-- a - b --><testsuite tests="1"><testcase name="a"/></testsuite>`,
			wantRun:    1,
			wantPassed: 1,
		},
		{
			name:        "multiline comment, custom PI, and testsuites root",
			raw:         "  \n<!-- line 1\nline 2\n- almost -->\n<?xml-stylesheet type=\"text/xsl\" href=\"junit.xsl\"?>\n<!-- second --><testsuites tests=\"1\"><testsuite name=\"s\" tests=\"1\"><testcase name=\"a\"><skipped/></testcase></testsuite></testsuites>",
			wantSkipped: 1,
		},
		{
			name:        "utf8 BOM followed by comment without xml decl",
			raw:         "\xef\xbb\xbf<!-- bom comment -->\n<testsuite tests=\"1\"><testcase name=\"a\"><skipped/></testcase></testsuite>",
			wantSkipped: 1,
		},
		{
			name:       "utf8 BOM with xml decl and comment",
			raw:        "\xef\xbb\xbf<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!-- report -->\n<testsuite tests=\"1\"><testcase name=\"ok\"/></testsuite>",
			wantRun:    1,
			wantPassed: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cap := newJUnitStdoutCapture(maxJUnitCaptureBytes)
			for i := 0; i < len(tc.raw); i++ {
				if _, err := cap.Write([]byte{tc.raw[i]}); err != nil {
					t.Fatalf("Write failed: %v", err)
				}
			}
			facts, parsed, detected := cap.Facts()
			if !detected || !parsed || !facts.RunnerCompleted ||
				facts.TestsRun != tc.wantRun || facts.TestsPassed != tc.wantPassed || facts.TestsSkipped != tc.wantSkipped {
				t.Fatalf("unexpected facts: detected=%v parsed=%v facts=%+v", detected, parsed, facts)
			}
		})
	}
}

func TestJUnitStdoutCaptureXMLPrologIgnored(t *testing.T) {
	for _, tc := range []struct {
		name        string
		raw         string
		wantIgnored bool
	}{
		{
			name:        "plain text log",
			raw:         "INFO: build succeeded\n" + strings.Repeat("log line\n", 100),
			wantIgnored: true,
		},
		{
			name:        "comment followed by html",
			raw:         "<!-- comment --><html><body>not junit</body></html>",
			wantIgnored: true,
		},
		{
			name:        "xml decl followed by note mentioning testsuite",
			raw:         `<?xml version="1.0"?><note>mentions <testsuite</note>`,
			wantIgnored: true,
		},
		{
			name:        "tag sharing testsuite prefix",
			raw:         `<testsuitefoo tests="1"><testcase name="a"/></testsuitefoo>`,
			wantIgnored: true,
		},
		{
			name:        "comment followed by tag sharing testsuites prefix",
			raw:         `<!-- c --><testsuitesx tests="1"/>`,
			wantIgnored: true,
		},
		{
			name:        "doctype directive rejected",
			raw:         `<!DOCTYPE html><testsuite tests="1"/>`,
			wantIgnored: true,
		},
		{
			name:        "invalid utf8 BOM prefix",
			raw:         "\xef\xbb\x00<testsuite tests=\"1\"/>",
			wantIgnored: true,
		},
		{
			name:        "unclosed comment containing testsuite",
			raw:         `<!-- unclosed comment <testsuite tests="1"/>`,
			wantIgnored: false,
		},
		{
			name:        "only xml decl without root element",
			raw:         `<?xml version="1.0" encoding="UTF-8"?>`,
			wantIgnored: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cap := newJUnitStdoutCapture(1024)
			for i := 0; i < len(tc.raw); i++ {
				if _, err := cap.Write([]byte{tc.raw[i]}); err != nil {
					t.Fatalf("Write failed: %v", err)
				}
			}
			_, _, detected := cap.Facts()
			if detected {
				t.Fatalf("expected detected=false for %q", tc.raw[:min(len(tc.raw), 60)])
			}
			if tc.wantIgnored && (cap.state != junitCaptureIgnored || cap.buf != nil) {
				t.Fatalf("expected ignored state with nil buf, got state=%v bufLen=%d", cap.state, len(cap.buf))
			}
		})
	}
}

func TestJUnitStdoutCaptureXMLPrologFailClosed(t *testing.T) {
	t.Run("prolog comment overflow fails closed for JUnit and drops non-JUnit", func(t *testing.T) {
		longComment := "<!-- " + strings.Repeat("a", 512) + " -->"

		junitCap := newJUnitStdoutCapture(128)
		_, _ = junitCap.Write([]byte(longComment + `<testsuite tests="1"><testcase name="a"><skipped/></testcase></testsuite>`))
		facts, parsed, detected := junitCap.Facts()
		if !detected || parsed || facts.RunnerCompleted {
			t.Fatalf("expected fail-closed overflow for JUnit after large comment, got detected=%v parsed=%v facts=%+v",
				detected, parsed, facts)
		}

		htmlCap := newJUnitStdoutCapture(128)
		_, _ = htmlCap.Write([]byte(longComment + `<html><body>ok</body></html>`))
		_, _, detected = htmlCap.Facts()
		if detected || htmlCap.state != junitCaptureIgnored || htmlCap.buf != nil {
			t.Fatalf("expected non-JUnit after large comment to be ignored, got detected=%v state=%v bufLen=%d",
				detected, htmlCap.state, len(htmlCap.buf))
		}
	})

	t.Run("truncated testsuite root tag after comment fails closed", func(t *testing.T) {
		cap := newJUnitStdoutCapture(1024)
		_, _ = cap.Write([]byte(`<!-- c --><testsuite`))
		facts, parsed, detected := cap.Facts()
		if !detected || parsed || facts.RunnerCompleted {
			t.Fatalf("expected fail-closed on truncated root tag, got detected=%v parsed=%v facts=%+v",
				detected, parsed, facts)
		}
	})

	t.Run("malformed XML comment before testsuite is detected and fails closed", func(t *testing.T) {
		for _, raw := range []string{
			`<!-- a - b ---><testsuite tests="1"><testcase name="a"/></testsuite>`,
			`<!-- invalid -- comment --><testsuite tests="1"><testcase name="a"><skipped/></testcase></testsuite>`,
		} {
			cap := newJUnitStdoutCapture(1024)
			for i := 0; i < len(raw); i++ {
				if _, err := cap.Write([]byte{raw[i]}); err != nil {
					t.Fatalf("Write failed: %v", err)
				}
			}
			facts, parsed, detected := cap.Facts()
			if !detected || parsed || facts.RunnerCompleted {
				t.Fatalf("raw=%q: expected detected=true fail-closed, got detected=%v parsed=%v facts=%+v",
					raw, detected, parsed, facts)
			}
		}
	})
}

func TestEvaluateJUnitCommentPrologAllSkipped(t *testing.T) {
	repo := newGoFixtureRepo(t)

	longSkipXML := buildCommentAllSkippedJUnitXML("<!-- long skipped report -->\n", 160)
	if len(longSkipXML) <= MaxOutputBytes {
		t.Fatalf("expected longSkipXML > %d bytes, got %d", MaxOutputBytes, len(longSkipXML))
	}

	repo.write("short_skip.xml", `<!-- run --><testsuite tests="1"><testcase name="a"><skipped/></testcase></testsuite>`)
	repo.write("long_skip.xml", longSkipXML)
	repo.write("multiline_skip.xml",
		"<!--\n  generated by runner\n  suite: smoke\n-->\n"+
			"<?xml-stylesheet type=\"text/xsl\" href=\"report.xsl\"?>\n"+
			`<testsuite tests="1"><testcase name="a"><skipped/></testcase></testsuite>`+"\n")
	repo.write("bom_skip.xml",
		"\xef\xbb\xbf<!-- utf8 bom report -->\n"+
			`<testsuite tests="1"><testcase name="a"><skipped/></testcase></testsuite>`+"\n")
	ref, _ := repo.commitAll("add all-skipped comment-prolog junit fixtures")

	for _, tc := range []struct {
		name        string
		file        string
		wantSkipped int
	}{
		{name: "short all-skipped with comment without xml decl", file: "short_skip.xml", wantSkipped: 1},
		{name: "long >8KiB all-skipped with comment without xml decl", file: "long_skip.xml", wantSkipped: 160},
		{name: "multiline comment and PI all-skipped", file: "multiline_skip.xml", wantSkipped: 1},
		{name: "utf8 BOM and comment all-skipped", file: "bom_skip.xml", wantSkipped: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := Evaluate(t.Context(), Request{
				RepoDir:  repo.dir,
				Ref:      ref,
				Commands: []string{"cat " + tc.file},
				Timeout:  30 * time.Second,
			})
			if err != nil {
				t.Fatalf("Evaluate error: %v", err)
			}
			if rep.Passed || rep.Checks[0].FailureKind != FailureAssertion {
				t.Fatalf("expected Passed=false assertion failure, got passed=%v kind=%q out=%q",
					rep.Passed, rep.Checks[0].FailureKind, rep.Checks[0].Output)
			}
			if rep.FactsV1 == nil || !rep.FactsV1.RunnerCompleted ||
				rep.FactsV1.TestsRun != 0 || rep.FactsV1.TestsSkipped != tc.wantSkipped {
				t.Fatalf("unexpected FactsV1: %+v (want skipped=%d)", rep.FactsV1, tc.wantSkipped)
			}
		})
	}
}

func TestEvaluateJUnitCommentPrologPassingAndPlainText(t *testing.T) {
	repo := newGoFixtureRepo(t)

	passLongXML := "<!-- passing large run -->\n" +
		strings.TrimPrefix(buildTestMultiSuitePassingJUnitXML(40, 40), `<?xml version="1.0" encoding="UTF-8"?>`+"\n")
	if len(passLongXML) <= MaxOutputBytes {
		t.Fatalf("expected passLongXML > %d bytes, got %d", MaxOutputBytes, len(passLongXML))
	}

	repo.write("pass_short.xml", `<!-- passing run --><testsuite tests="2"><testcase name="a"/><testcase name="b"/></testsuite>`+"\n")
	repo.write("pass_long.xml", passLongXML)
	ref, _ := repo.commitAll("add passing comment-prolog junit fixtures")

	for _, tc := range []struct {
		name       string
		file       string
		wantPassed int
	}{
		{name: "valid short passing JUnit with comment", file: "pass_short.xml", wantPassed: 2},
		{name: "valid >8KiB passing JUnit with comment", file: "pass_long.xml", wantPassed: 80},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := Evaluate(t.Context(), Request{
				RepoDir:  repo.dir,
				Ref:      ref,
				Commands: []string{"cat " + tc.file},
				Timeout:  30 * time.Second,
			})
			if err != nil {
				t.Fatalf("Evaluate error: %v", err)
			}
			if !rep.Passed {
				t.Fatalf("expected Passed=true, got false (kind=%q facts=%+v out=%q)",
					rep.Checks[0].FailureKind, rep.FactsV1, rep.Checks[0].Output)
			}
			if err := ValidateReportEvidence(rep); err != nil {
				t.Fatalf("ValidateReportEvidence failed: %v", err)
			}
			if rep.FactsV1 == nil || !rep.FactsV1.RunnerCompleted ||
				rep.FactsV1.TestsRun != tc.wantPassed || rep.FactsV1.TestsPassed != tc.wantPassed {
				t.Fatalf("unexpected FactsV1: %+v (want passed=%d)", rep.FactsV1, tc.wantPassed)
			}
		})
	}

	for _, tc := range []struct {
		name string
		cmd  string
	}{
		{name: "plain text output stays non-XML", cmd: "printf 'all checks green\\n'"},
		{name: "html with leading comment stays non-XML", cmd: "printf '<!-- header --><html><body>ok</body></html>\\n'"},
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
				t.Fatalf("expected Passed=true, got false (out=%q)", rep.Checks[0].Output)
			}
			if rep.FactsV1 != nil || rep.Checks[0].FactsV1 != nil {
				t.Fatalf("expected FactsV1=nil for non-JUnit stdout, got report=%+v check=%+v",
					rep.FactsV1, rep.Checks[0].FactsV1)
			}
		})
	}
}
