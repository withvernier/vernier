package eval

import (
	"bytes"
	"encoding/xml"
	"io"
	"strconv"
	"strings"
)

type junitSuiteTotals struct {
	tests, failures, errors, skipped       string
	before, failed, errored, skippedBefore int
}

func (t junitSuiteTotals) matches(c junitCounts) bool {
	return junitCountMatches(t.tests, c.tests-t.before) &&
		junitCountMatches(t.failures, c.failures-t.failed) &&
		junitCountMatches(t.errors, c.errors-t.errored) &&
		junitCountMatches(t.skipped, c.skipped-t.skippedBefore)
}

func junitCountMatches(expected string, actual int) bool {
	return expected == "" || expected == strconv.Itoa(actual)
}

type junitCounts struct {
	tests, failures, errors, skipped int
}

func (c *junitCounts) snapshot(attrs map[string]string) junitSuiteTotals {
	return junitSuiteTotals{
		tests: attrs["tests"], failures: attrs["failures"], errors: attrs["errors"], skipped: attrs["skipped"],
		before: c.tests, failed: c.failures, errored: c.errors, skippedBefore: c.skipped,
	}
}

func (c *junitCounts) recordStatus(status string) {
	switch status {
	case "failure":
		c.failures++
	case "error":
		c.errors++
	case "skipped":
		c.skipped++
	}
}

func parseXMLAttrs(raw []xml.Attr) (map[string]string, bool) {
	attrs := make(map[string]string, len(raw))
	for _, a := range raw {
		if _, dup := attrs[a.Name.Local]; dup {
			return nil, false
		}
		attrs[a.Name.Local] = a.Value
	}
	return attrs, true
}

type junitRegressionParser struct {
	dec    *xml.Decoder
	runner string
	file   string
	name   string
	exit   int
	suites []string
	totals []junitSuiteTotals
	counts junitCounts
	offset int
	root   bool
	found  bool
	result RegressionRunResult
}

// Bun nests describe blocks under a file suite. Its classname lists them in reverse.
func parseJUnitRegression(raw []byte, runner, file, name string, exit int) RegressionRunResult {
	invalid := RegressionRunResult{ExitCode: exit, Outcome: OutcomeSetupFailed}
	if runner != "bun" && runner != "junit" || name == "" || file == "" || exit < 0 || exit > 1 {
		return invalid
	}
	p := junitRegressionParser{
		dec:    xml.NewDecoder(bytes.NewReader(raw)),
		runner: runner,
		file:   file,
		name:   name,
		exit:   exit,
		offset: 1,
		result: RegressionRunResult{ExitCode: exit, Outcome: OutcomeTestNotFound},
	}
	for {
		tok, err := p.dec.Token()
		if err == io.EOF {
			return p.finalize(invalid)
		}
		if err != nil || !p.consumeToken(tok) {
			return invalid
		}
	}
}

func (p *junitRegressionParser) finalize(invalid RegressionRunResult) RegressionRunResult {
	if !p.root || len(p.suites) != 0 {
		return invalid
	}
	if p.counts.tests == 0 && p.exit == 0 {
		return invalid
	}
	if p.result.Outcome == OutcomePassed && p.counts.tests-p.counts.skipped <= 0 {
		return invalid
	}
	return p.result
}

func (p *junitRegressionParser) consumeToken(tok xml.Token) bool {
	switch tag := tok.(type) {
	case xml.StartElement:
		return p.consumeStart(tag)
	case xml.EndElement:
		return p.consumeEnd()
	case xml.CharData:
		return len(bytes.TrimSpace(tag)) == 0
	case xml.Directive:
		return false
	default:
		return true
	}
}

func (p *junitRegressionParser) consumeStart(tag xml.StartElement) bool {
	if tag.Name.Space != "" || (p.root && len(p.suites) == 0) {
		return false
	}
	attrs, ok := parseXMLAttrs(tag.Attr)
	if !ok {
		return false
	}
	switch tag.Name.Local {
	case "testsuites", "testsuite":
		return p.consumeSuiteStart(tag.Name.Local, attrs)
	case "properties", "system-out", "system-err":
		return p.root && p.dec.Skip() == nil
	case "testcase":
		return p.consumeTestcase(attrs)
	default:
		return false
	}
}

func (p *junitRegressionParser) consumeSuiteStart(local string, attrs map[string]string) bool {
	if local == "testsuites" && p.root {
		return false
	}
	p.root = true
	p.totals = append(p.totals, p.counts.snapshot(attrs))
	if local == "testsuites" {
		p.offset = 2
	}
	p.suites = append(p.suites, attrs["name"])
	return true
}

func (p *junitRegressionParser) consumeTestcase(attrs map[string]string) bool {
	p.counts.tests++
	if len(p.suites) < p.offset || attrs["name"] == "" {
		return false
	}
	status, kind, ok := junitStatus(p.dec)
	if !ok {
		return false
	}
	p.counts.recordStatus(status)
	if !p.matchesTestcase(attrs) {
		return status == "skipped"
	}
	if p.found {
		return false
	}
	p.found = true
	count, countErr := strconv.Atoi(attrs["assertions"])
	hasAssertion := p.runner != "bun" || (countErr == nil && count > 0)
	p.result = classifyJUnitCase(status, kind, p.exit, hasAssertion)
	return true
}

func (p *junitRegressionParser) matchesTestcase(attrs map[string]string) bool {
	if p.runner == "bun" {
		parts := append(p.suites[p.offset:len(p.suites):len(p.suites)], attrs["name"])
		return attrs["file"] == p.file && strings.Join(parts, " ") == p.name
	}
	return attrs["classname"] != "" &&
		attrs["classname"]+"#"+attrs["name"] == p.name &&
		(attrs["file"] == "" || attrs["file"] == p.file)
}

func (p *junitRegressionParser) consumeEnd() bool {
	if len(p.suites) == 0 {
		return false
	}
	i := len(p.suites) - 1
	if !p.totals[i].matches(p.counts) {
		return false
	}
	p.totals = p.totals[:i]
	p.suites = p.suites[:i]
	return true
}

func looksLikeJUnitXML(output string) bool {
	return hasJUnitXMLProlog([]byte(output))
}

func hasJUnitXMLProlog(raw []byte) bool {
	s := raw
	for {
		s = bytes.TrimLeft(s, " \t\r\n")
		switch {
		case bytes.HasPrefix(s, []byte("<!--")):
			end := bytes.Index(s[4:], []byte("-->"))
			if end < 0 {
				return false
			}
			s = s[4+end+3:]
		case bytes.HasPrefix(s, []byte("<?")):
			end := bytes.Index(s[2:], []byte("?>"))
			if end < 0 {
				return false
			}
			s = s[2+end+2:]
		default:
			return hasJUnitRootStart(s)
		}
	}
}

func hasJUnitRootStart(s []byte) bool {
	if !bytes.HasPrefix(s, []byte("<testsuite")) {
		return false
	}
	rest := s[len("<testsuite"):]
	if len(rest) > 0 && rest[0] == 's' {
		rest = rest[1:]
	}
	if len(rest) == 0 {
		return true
	}
	switch rest[0] {
	case ' ', '\t', '\r', '\n', '>', '/':
		return true
	default:
		return false
	}
}

// parseJUnitFacts parses a JUnit XML report into TestRunFacts, rejecting truncated or malformed XML.
func parseJUnitFacts(raw []byte) (TestRunFacts, bool) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var totals []junitSuiteTotals
	var root bool
	var counts junitCounts
	for {
		tok, err := dec.Token()
		if err == io.EOF && root && len(totals) == 0 {
			passed := counts.tests - counts.skipped - counts.failures - counts.errors
			failed := counts.failures + counts.errors
			return TestRunFacts{
				TestsRun:        passed + failed,
				TestsPassed:     passed,
				TestsFailed:     failed,
				TestsSkipped:    counts.skipped,
				RunnerCompleted: true,
			}, true
		}
		if err != nil {
			return TestRunFacts{TestsSkipped: counts.skipped}, false
		}
		if !consumeJUnitFactsToken(dec, tok, &root, &totals, &counts) {
			return TestRunFacts{TestsSkipped: counts.skipped}, false
		}
	}
}

func consumeJUnitFactsToken(
	dec *xml.Decoder,
	tok xml.Token,
	root *bool,
	totals *[]junitSuiteTotals,
	counts *junitCounts,
) bool {
	switch tag := tok.(type) {
	case xml.StartElement:
		return consumeJUnitFactsStart(dec, tag, root, totals, counts)
	case xml.EndElement:
		if len(*totals) == 0 {
			return false
		}
		i := len(*totals) - 1
		if !(*totals)[i].matches(*counts) {
			return false
		}
		*totals = (*totals)[:i]
		return true
	case xml.CharData:
		return len(bytes.TrimSpace(tag)) == 0
	case xml.Directive:
		return false
	default:
		return true
	}
}

func consumeJUnitFactsStart(
	dec *xml.Decoder,
	tag xml.StartElement,
	root *bool,
	totals *[]junitSuiteTotals,
	counts *junitCounts,
) bool {
	if tag.Name.Space != "" || (*root && len(*totals) == 0) {
		return false
	}
	attrs, ok := parseXMLAttrs(tag.Attr)
	if !ok {
		return false
	}
	switch tag.Name.Local {
	case "testsuites", "testsuite":
		if tag.Name.Local == "testsuites" && *root {
			return false
		}
		*root = true
		*totals = append(*totals, counts.snapshot(attrs))
		return true
	case "properties", "system-out", "system-err":
		return *root && dec.Skip() == nil
	case "testcase":
		if len(*totals) == 0 || attrs["name"] == "" {
			return false
		}
		counts.tests++
		status, _, ok := junitStatus(dec)
		if !ok {
			return false
		}
		counts.recordStatus(status)
		return true
	default:
		return false
	}
}

func validateJUnitFacts(facts TestRunFacts, parsed bool) string {
	if !parsed || !facts.RunnerCompleted {
		return "eval: JUnit XML отчёт оборван или некорректен (runner_completed=false)"
	}
	if facts.TestsRun <= 0 {
		if facts.TestsSkipped > 0 {
			return "eval: JUnit отчёт завершился с кодом 0, но все тесты были пропущены (0 выполненных)"
		}
		return "eval: JUnit отчёт завершился с кодом 0, но не содержит выполненных тестов (0 тестов)"
	}
	if facts.TestsFailed > 0 {
		return "eval: JUnit отчёт содержит проваленные тесты при коде возврата 0"
	}
	return ""
}

func junitStatus(dec *xml.Decoder) (status, kind string, ok bool) {
	for {
		tok, err := dec.Token()
		if err != nil {
			return "", "", false
		}
		switch child := tok.(type) {
		case xml.EndElement:
			return status, kind, true
		case xml.StartElement:
			if !consumeJUnitStatusChild(dec, child, &status, &kind) {
				return "", "", false
			}
		case xml.CharData:
			if len(bytes.TrimSpace(child)) > 0 {
				return "", "", false
			}
		}
	}
}

func consumeJUnitStatusChild(dec *xml.Decoder, child xml.StartElement, status, kind *string) bool {
	switch child.Name.Local {
	case "properties", "system-out", "system-err":
	case "skipped", "failure", "error":
		if *status != "" || child.Name.Space != "" {
			return false
		}
		*status = child.Name.Local
		var ok bool
		*kind, ok = extractJUnitStatusKind(child.Attr)
		if !ok {
			return false
		}
	default:
		return false
	}
	return dec.Skip() == nil
}

func extractJUnitStatusKind(raw []xml.Attr) (string, bool) {
	attrs, ok := parseXMLAttrs(raw)
	if !ok {
		return "", false
	}
	return attrs["type"], true
}

func classifyJUnitCase(status, kind string, exit int, hasAssertion bool) RegressionRunResult {
	r := RegressionRunResult{ExitCode: exit, Outcome: OutcomeSetupFailed}
	switch {
	case status == "skipped":
		r.Outcome, r.TestSkipped = OutcomeTestSkipped, true
	case status == "" && exit == 0 && hasAssertion:
		r.Outcome, r.Passed, r.TestPassed, r.TestExecuted = OutcomePassed, true, true, true
	case (status == "failure" || status == "error") && exit == 1:
		r.TestExecuted, r.TestFailed = true, true
		switch kind {
		case "AssertionError", "java.lang.AssertionError", "org.opentest4j.AssertionFailedError", "junit.framework.AssertionFailedError":
			if status == "failure" && hasAssertion {
				r.Outcome = OutcomeAssertionFailed
			}
		case "TimeoutError", "java.util.concurrent.TimeoutException":
			r.Outcome = OutcomeTimeout
		case "":
			return r
		default:
			r.Outcome = OutcomePanic
		}
	}
	return r
}
