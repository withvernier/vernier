package eval

import (
	"bytes"
	"encoding/xml"
	"io"
	"strconv"
	"strings"
)

// Bun nests describe blocks under a file suite. Its classname lists them in reverse.
func parseJUnitRegression(raw []byte, runner, file, name string, exit int) RegressionRunResult {
	invalid := RegressionRunResult{ExitCode: exit, Outcome: OutcomeSetupFailed}
	if runner != "bun" && runner != "junit" || name == "" || file == "" || exit < 0 || exit > 1 {
		return invalid
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var suites []string
	var root, found bool
	type summary struct {
		tests, failures, errors, skipped       string
		before, failed, errored, skippedBefore int
	}
	var totals []summary
	tests, failures, errors, skipped := 0, 0, 0, 0
	offset := 1
	result := RegressionRunResult{ExitCode: exit, Outcome: OutcomeTestNotFound}
	for {
		tok, err := dec.Token()
		if err == io.EOF && root && len(suites) == 0 {
			if tests == 0 && exit == 0 {
				return invalid
			}
			if result.Outcome == OutcomePassed && tests-skipped <= 0 {
				return invalid
			}
			return result
		}
		if err != nil {
			return invalid
		}
		switch tag := tok.(type) {
		case xml.StartElement:
			if tag.Name.Space != "" || root && len(suites) == 0 {
				return invalid
			}
			attrs := map[string]string{}
			for _, a := range tag.Attr {
				if _, ok := attrs[a.Name.Local]; ok {
					return invalid
				}
				attrs[a.Name.Local] = a.Value
			}
			switch tag.Name.Local {
			case "testsuites", "testsuite":
				if tag.Name.Local == "testsuites" && root {
					return invalid
				}
				root = true
				totals = append(totals, summary{
					attrs["tests"], attrs["failures"], attrs["errors"], attrs["skipped"],
					tests, failures, errors, skipped,
				})
				if tag.Name.Local == "testsuites" {
					offset = 2
				}
				suites = append(suites, attrs["name"])
			case "properties", "system-out", "system-err":
				if !root || dec.Skip() != nil {
					return invalid
				}
			case "testcase":
				tests++
				if len(suites) < offset || attrs["name"] == "" {
					return invalid
				}
				status, kind, ok := junitStatus(dec)
				if !ok {
					return invalid
				}
				switch status {
				case "failure":
					failures++
				case "error":
					errors++
				case "skipped":
					skipped++
				}
				match := attrs["classname"] != "" && attrs["classname"]+"#"+attrs["name"] == name && (attrs["file"] == "" || attrs["file"] == file)
				if runner == "bun" {
					match = attrs["file"] == file && strings.Join(append(suites[offset:], attrs["name"]), " ") == name
				}
				if !match {
					if status != "skipped" {
						return invalid
					}
					continue
				}
				if found {
					return invalid
				}
				found = true
				count, countErr := strconv.Atoi(attrs["assertions"])
				result = classifyJUnitCase(status, kind, exit, runner != "bun" || countErr == nil && count > 0)
			default:
				return invalid
			}
		case xml.EndElement:
			i := len(suites) - 1
			t := totals[i]
			if t.tests != "" && t.tests != strconv.Itoa(tests-t.before) ||
				t.failures != "" && t.failures != strconv.Itoa(failures-t.failed) ||
				t.errors != "" && t.errors != strconv.Itoa(errors-t.errored) ||
				t.skipped != "" && t.skipped != strconv.Itoa(skipped-t.skippedBefore) {
				return invalid
			}
			totals = totals[:i]
			suites = suites[:i]
		case xml.CharData:
			if len(bytes.TrimSpace(tag)) != 0 {
				return invalid
			}
		case xml.Directive:
			return invalid
		}
	}
}

func looksLikeJUnitXML(output string) bool {
	trimmed := strings.TrimSpace(output)
	if strings.HasPrefix(trimmed, "<testsuites") || strings.HasPrefix(trimmed, "<testsuite") {
		return true
	}
	return strings.HasPrefix(trimmed, "<?xml") && strings.Contains(trimmed, "<testsuite")
}

// parseJUnitFacts parses a JUnit XML report into TestRunFacts, rejecting truncated or malformed XML.
func parseJUnitFacts(raw []byte) (TestRunFacts, bool) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var totals []junitFactsTotals
	var root bool
	tests, failures, errors, skipped := 0, 0, 0, 0
	for {
		tok, err := dec.Token()
		if err == io.EOF && root && len(totals) == 0 {
			passed := tests - skipped - failures - errors
			failed := failures + errors
			return TestRunFacts{
				TestsRun:        passed + failed,
				TestsPassed:     passed,
				TestsFailed:     failed,
				TestsSkipped:    skipped,
				RunnerCompleted: true,
			}, true
		}
		if err != nil {
			return TestRunFacts{TestsSkipped: skipped}, false
		}
		if !consumeJUnitFactsToken(dec, tok, &root, &totals, &tests, &failures, &errors, &skipped) {
			return TestRunFacts{TestsSkipped: skipped}, false
		}
	}
}

type junitFactsTotals struct {
	tests, failures, errors, skipped       string
	before, failed, errored, skippedBefore int
}

func consumeJUnitFactsToken(
	dec *xml.Decoder,
	tok xml.Token,
	root *bool,
	totals *[]junitFactsTotals,
	tests, failures, errors, skipped *int,
) bool {
	switch tag := tok.(type) {
	case xml.StartElement:
		if tag.Name.Space != "" || (*root && len(*totals) == 0) {
			return false
		}
		attrs := map[string]string{}
		for _, a := range tag.Attr {
			if _, dup := attrs[a.Name.Local]; dup {
				return false
			}
			attrs[a.Name.Local] = a.Value
		}
		switch tag.Name.Local {
		case "testsuites", "testsuite":
			if tag.Name.Local == "testsuites" && *root {
				return false
			}
			*root = true
			*totals = append(*totals, junitFactsTotals{
				attrs["tests"], attrs["failures"], attrs["errors"], attrs["skipped"],
				*tests, *failures, *errors, *skipped,
			})
			return true
		case "properties", "system-out", "system-err":
			return *root && dec.Skip() == nil
		case "testcase":
			if len(*totals) == 0 || attrs["name"] == "" {
				return false
			}
			*tests++
			status, _, ok := junitStatus(dec)
			if !ok {
				return false
			}
			switch status {
			case "failure":
				*failures++
			case "error":
				*errors++
			case "skipped":
				*skipped++
			}
			return true
		default:
			return false
		}
	case xml.EndElement:
		if len(*totals) == 0 {
			return false
		}
		i := len(*totals) - 1
		t := (*totals)[i]
		if t.tests != "" && t.tests != strconv.Itoa(*tests-t.before) ||
			t.failures != "" && t.failures != strconv.Itoa(*failures-t.failed) ||
			t.errors != "" && t.errors != strconv.Itoa(*errors-t.errored) ||
			t.skipped != "" && t.skipped != strconv.Itoa(*skipped-t.skippedBefore) {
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
			switch child.Name.Local {
			case "properties", "system-out", "system-err":
			case "skipped", "failure", "error":
				if status != "" || child.Name.Space != "" {
					return "", "", false
				}
				status = child.Name.Local
				for _, a := range child.Attr {
					if a.Name.Local == "type" {
						if kind != "" {
							return "", "", false
						}
						kind = a.Value
					}
				}
			default:
				return "", "", false
			}
			if dec.Skip() != nil {
				return "", "", false
			}
		case xml.CharData:
			if len(bytes.TrimSpace(child)) > 0 {
				return "", "", false
			}
		}
	}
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
