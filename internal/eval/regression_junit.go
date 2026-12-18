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
		tests, failures, errors string
		before, failed, errored int
	}
	var totals []summary
	tests, failures, errors := 0, 0, 0
	offset := 1
	result := RegressionRunResult{ExitCode: exit, Outcome: OutcomeTestNotFound}
	for {
		tok, err := dec.Token()
		if err == io.EOF && root && len(suites) == 0 {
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
				totals = append(totals, summary{attrs["tests"], attrs["failures"], attrs["errors"], tests, failures, errors})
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
				if status == "failure" {
					failures++
				} else if status == "error" {
					errors++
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
				t.errors != "" && t.errors != strconv.Itoa(errors-t.errored) {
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
