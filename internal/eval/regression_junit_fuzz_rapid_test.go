package eval

import (
	"fmt"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func feedJUnitStream(raw []byte, maxBytes, chunkSize int) (TestRunFacts, bool, bool) {
	cap := newJUnitStdoutCapture(maxBytes)
	if chunkSize <= 0 {
		chunkSize = 1
	}
	for off := 0; off < len(raw); off += chunkSize {
		end := min(off+chunkSize, len(raw))
		_, _ = cap.Write(raw[off:end])
	}
	return cap.Facts()
}

type testFailer interface {
	Helper()
	Fatalf(format string, args ...any)
}

func assertJUnitFactsInvariants(t testFailer, facts TestRunFacts, parsed bool) {
	t.Helper()
	if parsed {
		if !facts.RunnerCompleted {
			t.Fatalf("parsed=true but RunnerCompleted=false: %+v", facts)
		}
		if facts.TestsRun < 0 || facts.TestsPassed < 0 || facts.TestsFailed < 0 || facts.TestsSkipped < 0 {
			t.Fatalf("negative test counts: %+v", facts)
		}
		if facts.TestsRun != facts.TestsPassed+facts.TestsFailed {
			t.Fatalf("TestsRun != TestsPassed+TestsFailed: %+v", facts)
		}
	}
	reason := validateJUnitFacts(facts, parsed)
	if !parsed || !facts.RunnerCompleted || facts.TestsRun <= 0 || facts.TestsFailed > 0 {
		if reason == "" {
			t.Fatalf("validateJUnitFacts failed open for parsed=%v facts=%+v", parsed, facts)
		}
	} else if reason != "" {
		t.Fatalf("validateJUnitFacts rejected valid passing facts=%+v: %q", facts, reason)
	}
}

func FuzzJUnitXMLParsers(f *testing.F) {
	seeds := []struct {
		raw       string
		exit      int
		chunkSize int
	}{
		{`<testsuite tests="1" failures="0" errors="0" skipped="0"><testcase classname="pkg.A" name="testOk"/></testsuite>`, 0, 7},
		{`<testsuite tests="2" skipped="2"><testcase classname="pkg.A" name="t1"><skipped/></testcase><testcase classname="pkg.A" name="t2"><skipped/></testcase></testsuite>`, 0, 3},
		{"\xef\xbb\xbf<?xml version=\"1.0\"?>\n<!-- c1 --><!-- <testcase name=\"fake\"/> -->\n<testsuites tests=\"1\"><testsuite name=\"s\" tests=\"1\"><testcase classname=\"pkg.A\" name=\"t1\"><!-- inner --><failure type=\"AssertionError\">boom</failure></testcase></testsuite></testsuites>", 1, 5},
		{`<testsuites><testsuite name="f.test.ts" tests="1"><testsuite name="desc" tests="1"><testcase file="f.test.ts" name="it" assertions="1"/></testsuite></testsuite></testsuites>`, 0, 11},
		{`<!DOCTYPE html><testsuite tests="1"><testcase classname="pkg.A" name="t1"/></testsuite>`, 0, 4},
		{`<testsuite tests="1"><testcase name="t1" name="dup"/></testsuite>`, 0, 8},
		{`<testsuite tests="2"><testcase classname="pkg.A" name="t1"/></testsuite>`, 0, 16},
		{`<testsuite tests="1"><testcase classname="pkg.A" name="t1"><skipped/><failure type="AssertionError"/></testcase></testsuite>`, 1, 2},
		{`<!-- unclosed comment <testsuite tests="1"><testcase name="t1"/></testsuite>`, 0, 1},
		{`<testsuite tests="1"><testcase classname="pkg.A" name="t1"`, 0, 6},
	}
	for _, s := range seeds {
		f.Add([]byte(s.raw), s.exit, s.chunkSize)
	}

	f.Fuzz(func(t *testing.T, raw []byte, exit, chunkSize int) {
		if len(raw) > 32<<10 {
			return
		}
		if chunkSize <= 0 {
			chunkSize = 1
		}
		if chunkSize > 256 {
			chunkSize = chunkSize%256 + 1
		}
		if exit < -1 || exit > 2 {
			exit = exit & 1
		}

		_ = looksLikeJUnitXML(string(raw))
		_ = hasJUnitXMLProlog(raw)

		facts, parsed := parseJUnitFacts(raw)
		assertJUnitFactsInvariants(t, facts, parsed)

		sFacts, sParsed, _ := feedJUnitStream(raw, maxJUnitCaptureBytes, chunkSize)
		if sParsed {
			assertJUnitFactsInvariants(t, sFacts, sParsed)
		}

		// Tight cap must fail closed on overflow.
		if len(raw) > 64 {
			oFacts, oParsed, oDetected := feedJUnitStream(raw, 32, chunkSize)
			if oDetected && oParsed && len(raw) > 64 && oFacts.RunnerCompleted {
				// Valid only when non-XML whitespace/BOM stripped shrunk payload <= 32 bytes.
				if len(strings.TrimSpace(string(raw))) > 32 {
					t.Fatalf("overflowed JUnit capture returned parsed=true: %+v", oFacts)
				}
			}
		}

		for _, runner := range []string{"junit", "bun"} {
			res := parseJUnitRegression(raw, runner, "f.test.ts", "pkg.A#t1", exit)
			if res.Passed {
				if res.Outcome != OutcomePassed || !res.TestPassed || !res.TestExecuted ||
					res.TestFailed || res.TestSkipped || exit != 0 {
					t.Fatalf("inconsistent passed regression result: runner=%s exit=%d res=%+v", runner, exit, res)
				}
				if parsed && facts.TestsRun == 0 && facts.TestsSkipped > 0 {
					t.Fatalf("100%% skipped suite returned Passed=true: runner=%s res=%+v", runner, res)
				}
			}
		}
	})
}

func genSafeXMLComment(t *rapid.T, label string) string {
	parts := []string{
		"note",
		"line1\nline2",
		"- single dash -",
		"<testcase name=\"decoy\"><failure type=\"AssertionError\"/></testcase>",
		"<testcase name=\"decoy2\"><skipped/></testcase>",
		"<testsuite tests=\"99\"/>",
		"UTF-8 комментарий",
	}
	body := rapid.SampledFrom(parts).Draw(t, label)
	return "<!-- " + body + " -->"
}

func TestJUnitRapidAllSkippedNeverPasses(t *testing.T) {
	t.Parallel()
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		nSuites := rapid.IntRange(1, 4).Draw(rt, "nSuites")
		wrapRoot := rapid.Bool().Draw(rt, "wrapRoot") || nSuites > 1
		withBOM := rapid.Bool().Draw(rt, "withBOM")
		withTotals := rapid.Bool().Draw(rt, "withTotals")
		exitCode := rapid.IntRange(0, 1).Draw(rt, "exitCode")

		var body strings.Builder
		total := 0
		var targetClass, targetName, targetFile string

		for s := range nSuites {
			nCases := rapid.IntRange(1, 5).Draw(rt, fmt.Sprintf("nCases%d", s))
			total += nCases
			suiteAttrs := fmt.Sprintf(`name="suite_%d"`, s)
			if withTotals {
				suiteAttrs += fmt.Sprintf(` tests="%d" failures="0" errors="0" skipped="%d"`, nCases, nCases)
			}
			fmt.Fprintf(&body, "<testsuite %s>\n", suiteAttrs)
			for c := range nCases {
				cls := fmt.Sprintf("pkg.S%d", s)
				name := fmt.Sprintf("test_%d_%d", s, c)
				file := fmt.Sprintf("s%d.test.ts", s)
				if targetName == "" {
					targetClass, targetName, targetFile = cls, name, file
				}
				fmt.Fprintf(&body, "  <testcase classname=%q file=%q name=%q assertions=\"1\"><skipped/></testcase>\n", cls, file, name)
			}
			body.WriteString("</testsuite>\n")
		}

		var xmlDoc strings.Builder
		if rapid.Bool().Draw(rt, "prologComment") {
			xmlDoc.WriteString(genSafeXMLComment(rt, "pc") + "\n")
		}
		if wrapRoot {
			if withTotals {
				fmt.Fprintf(&xmlDoc, "<testsuites tests=\"%d\" failures=\"0\" errors=\"0\" skipped=\"%d\">\n", total, total)
			} else {
				xmlDoc.WriteString("<testsuites>\n")
			}
			xmlDoc.WriteString(body.String())
			xmlDoc.WriteString("</testsuites>")
		} else {
			xmlDoc.WriteString(strings.TrimSpace(body.String()))
		}

		plainRaw := []byte(xmlDoc.String())
		facts, parsed := parseJUnitFacts(plainRaw)
		if !parsed || facts.TestsRun != 0 || facts.TestsPassed != 0 || facts.TestsSkipped != total {
			rt.Fatalf("unexpected all-skipped facts: parsed=%v facts=%+v wantSkipped=%d", parsed, facts, total)
		}
		if reason := validateJUnitFacts(facts, parsed); reason == "" {
			rt.Fatalf("validateJUnitFacts accepted 100%% skipped suite: %+v", facts)
		}

		streamRaw := plainRaw
		if withBOM {
			streamRaw = append(append([]byte(nil), junitUTF8BOM...), plainRaw...)
		}
		chunkSize := rapid.IntRange(1, 25).Draw(rt, "chunkSize")
		sFacts, sParsed, detected := feedJUnitStream(streamRaw, maxJUnitCaptureBytes, chunkSize)
		if !detected || !sParsed || sFacts.TestsRun != 0 || sFacts.TestsSkipped != total {
			rt.Fatalf("stream all-skipped mismatch: detected=%v parsed=%v facts=%+v", detected, sParsed, sFacts)
		}
		if validateJUnitFacts(sFacts, sParsed) == "" {
			rt.Fatalf("validateJUnitFacts accepted streamed 100%% skipped suite")
		}

		resJUnit := parseJUnitRegression(plainRaw, "junit", targetFile, targetClass+"#"+targetName, exitCode)
		if resJUnit.Passed || resJUnit.Outcome == OutcomePassed || resJUnit.TestPassed {
			rt.Fatalf("junit regression passed on 100%% skipped suite: %+v", resJUnit)
		}
		resBun := parseJUnitRegression(plainRaw, "bun", targetFile, targetName, exitCode)
		if resBun.Passed || resBun.Outcome == OutcomePassed || resBun.TestPassed {
			rt.Fatalf("bun regression passed on 100%% skipped suite: %+v", resBun)
		}
	})
	if runs == 0 {
		t.Fatal("expected rapid checks to execute")
	}
}

func TestJUnitRapidCommentsPreserveCounts(t *testing.T) {
	t.Parallel()
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		nCases := rapid.IntRange(1, 12).Draw(rt, "nCases")
		withBOM := rapid.Bool().Draw(rt, "withBOM")
		withDecl := rapid.Bool().Draw(rt, "withDecl")
		chunkSize := rapid.IntRange(1, 19).Draw(rt, "chunkSize")

		var wantPassed, wantFailures, wantErrors, wantSkipped int
		var casesBuf strings.Builder
		for i := range nCases {
			if rapid.Bool().Draw(rt, fmt.Sprintf("preC%d", i)) {
				casesBuf.WriteString(genSafeXMLComment(rt, fmt.Sprintf("cpre%d", i)) + "\n")
			}
			status := rapid.IntRange(0, 3).Draw(rt, fmt.Sprintf("st%d", i))
			innerComment := ""
			if rapid.Bool().Draw(rt, fmt.Sprintf("inC%d", i)) {
				innerComment = genSafeXMLComment(rt, fmt.Sprintf("cin%d", i))
			}
			fmt.Fprintf(&casesBuf, `<testcase classname="pkg.Test" name="case_%d">%s`, i, innerComment)
			switch status {
			case 0:
				wantPassed++
			case 1:
				wantFailures++
				casesBuf.WriteString(`<failure type="AssertionError">fail</failure>`)
			case 2:
				wantErrors++
				casesBuf.WriteString(`<error type="RuntimeError">err</error>`)
			case 3:
				wantSkipped++
				casesBuf.WriteString(`<skipped/>`)
			}
			casesBuf.WriteString("</testcase>\n")
		}

		var doc strings.Builder
		if withDecl {
			doc.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
		}
		doc.WriteString(genSafeXMLComment(rt, "prolog1") + "\n")
		doc.WriteString(genSafeXMLComment(rt, "prolog2") + "\n")
		fmt.Fprintf(&doc, `<testsuite name="s" tests="%d" failures="%d" errors="%d" skipped="%d">`+"\n",
			nCases, wantFailures, wantErrors, wantSkipped)
		doc.WriteString(casesBuf.String())
		doc.WriteString(genSafeXMLComment(rt, "tail") + "\n")
		doc.WriteString("</testsuite>")

		plainRaw := []byte(doc.String())
		facts, parsed := parseJUnitFacts(plainRaw)
		wantFailed := wantFailures + wantErrors
		wantRun := wantPassed + wantFailed
		if !parsed || !facts.RunnerCompleted ||
			facts.TestsPassed != wantPassed ||
			facts.TestsFailed != wantFailed ||
			facts.TestsSkipped != wantSkipped ||
			facts.TestsRun != wantRun {
			rt.Fatalf("comments broke parseJUnitFacts: parsed=%v got=%+v want(run=%d pass=%d fail=%d skip=%d)",
				parsed, facts, wantRun, wantPassed, wantFailed, wantSkipped)
		}
		assertJUnitFactsInvariants(rt, facts, parsed)

		streamRaw := plainRaw
		if withBOM {
			streamRaw = append(append([]byte(nil), junitUTF8BOM...), plainRaw...)
		}
		sFacts, sParsed, detected := feedJUnitStream(streamRaw, maxJUnitCaptureBytes, chunkSize)
		if !detected || !sParsed ||
			sFacts.TestsRun != facts.TestsRun ||
			sFacts.TestsPassed != facts.TestsPassed ||
			sFacts.TestsFailed != facts.TestsFailed ||
			sFacts.TestsSkipped != facts.TestsSkipped ||
			sFacts.RunnerCompleted != facts.RunnerCompleted {
			rt.Fatalf("stream parser diverged on comments/BOM: detected=%v parsed=%v got=%+v want=%+v",
				detected, sParsed, sFacts, facts)
		}
	})
	if runs == 0 {
		t.Fatal("expected rapid checks to execute")
	}
}

func TestJUnitRapidTruncationFailsClosed(t *testing.T) {
	t.Parallel()
	runs := 0
	rapid.Check(t, func(rt *rapid.T) {
		runs++
		nCases := rapid.IntRange(1, 6).Draw(rt, "nCases")
		var doc strings.Builder
		fmt.Fprintf(&doc, `<testsuite name="s" tests="%d" failures="0" errors="0" skipped="0">`, nCases)
		for i := range nCases {
			fmt.Fprintf(&doc, `<testcase classname="pkg.T" name="c%d"/>`, i)
		}
		doc.WriteString(`</testsuite>`)

		full := []byte(doc.String())
		cut := rapid.IntRange(1, len(full)-1).Draw(rt, "cut")
		truncated := full[:cut]

		facts, parsed := parseJUnitFacts(truncated)
		if parsed || validateJUnitFacts(facts, parsed) == "" {
			rt.Fatalf("truncated JUnit XML (cut=%d/%d) did not fail closed: parsed=%v facts=%+v",
				cut, len(full), parsed, facts)
		}
		res := parseJUnitRegression(truncated, "junit", "t.go", "pkg.T#c0", 0)
		if res.Passed {
			rt.Fatalf("truncated JUnit XML returned Passed=true: %+v", res)
		}
	})
	if runs == 0 {
		t.Fatal("expected rapid checks to execute")
	}
}
