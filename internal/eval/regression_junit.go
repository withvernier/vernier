package eval

import (
	"bytes"
	"encoding/xml"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/joshdk/go-junit"
)

func parseJUnitRegression(raw []byte, runner, file, name string, exit int) RegressionRunResult {
	invalid := RegressionRunResult{ExitCode: exit, Outcome: OutcomeSetupFailed}
	if runner != "bun" && runner != "junit" || name == "" || file == "" || exit < 0 || exit > 1 {
		return invalid
	}
	report, _, ok := ingestJUnitReport(raw, runner)
	if !ok || (report.suite.Totals.Tests == 0 && exit == 0) {
		return invalid
	}

	result := RegressionRunResult{ExitCode: exit, Outcome: OutcomeTestNotFound}
	found := false
	for i, test := range report.suite.Tests {
		var scope *junitSuitePath
		if runner == "bun" {
			scope = report.bunScopes[i]
		}
		if !matchesJUnitTest(test, scope, runner, file, name) {
			if test.Status != junit.StatusSkipped {
				return invalid
			}
			continue
		}
		if found {
			return invalid
		}
		found = true
		count, err := strconv.Atoi(test.Properties["assertions"])
		hasAssertion := runner != "bun" || (err == nil && count > 0)
		failure, _ := test.Error.(junit.Error)
		result = classifyJUnitCase(test.Status, failure.Type, exit, hasAssertion)
	}
	return result
}

// Bun nests describe blocks under a file suite. Its classname lists them in reverse.
func matchesJUnitTest(test junit.Test, scope *junitSuitePath, runner, file, name string) bool {
	testFile := test.Properties["file"]
	if runner == "bun" {
		if testFile != file {
			return false
		}
		parts := []string{test.Name}
		for ; scope != nil; scope = scope.parent {
			parts = append(parts, scope.name)
		}
		slices.Reverse(parts)
		return strings.Join(parts, " ") == name
	}
	return test.Classname != "" && test.Classname+"#"+test.Name == name &&
		(testFile == "" || testFile == file)
}

type junitSuitePath struct {
	name   string
	parent *junitSuitePath
}

type junitReport struct {
	suite     junit.Suite
	bunScopes []*junitSuitePath
}

type junitCounts struct {
	tests, failures, errors, skipped int
}

type junitSuiteFrame struct {
	tests, failures, errors, skipped string
	before                           junitCounts
	bunScope                         *junitSuitePath
}

func (s junitSuiteFrame) matches(c junitCounts) bool {
	return junitCountMatches(s.tests, c.tests-s.before.tests) &&
		junitCountMatches(s.failures, c.failures-s.before.failures) &&
		junitCountMatches(s.errors, c.errors-s.before.errors) &&
		junitCountMatches(s.skipped, c.skipped-s.before.skipped)
}

func junitCountMatches(expected string, actual int) bool {
	return expected == "" || expected == strconv.Itoa(actual)
}

type junitReportValidator struct {
	dec       *xml.Decoder
	cases     *xml.Encoder
	runner    string
	root      bool
	fileDepth int
	suites    []junitSuiteFrame
	counts    junitCounts
	bunScopes []*junitSuitePath
}

// go-junit accepts multiple roots, overwrites duplicate attributes, and replaces
// declared totals. Validate those constraints before consuming its result.
// Project validated cases into one suite so go-junit does not repeatedly copy
// nested suites' inner XML or interpret opaque logs and failure bodies.
func ingestJUnitReport(raw []byte, runner string) (junitReport, int, bool) {
	var input bytes.Buffer
	enc := xml.NewEncoder(&input)
	root := xml.StartElement{Name: xml.Name{Local: "testsuite"}}
	if err := enc.EncodeToken(root); err != nil {
		return junitReport{}, 0, false
	}
	v := junitReportValidator{dec: xml.NewDecoder(bytes.NewReader(raw)), cases: enc, runner: runner}
	if !v.validate() {
		return junitReport{}, v.counts.skipped, false
	}
	if enc.EncodeToken(root.End()) != nil || enc.Close() != nil {
		return junitReport{}, v.counts.skipped, false
	}

	suites, err := junit.Ingest(input.Bytes())
	if err != nil || len(suites) != 1 {
		return junitReport{}, v.counts.skipped, false
	}
	suite := suites[0]
	totals := suite.Totals
	if totals.Tests != v.counts.tests || totals.Failed != v.counts.failures ||
		totals.Error != v.counts.errors || totals.Skipped != v.counts.skipped {
		return junitReport{}, v.counts.skipped, false
	}
	return junitReport{suite: suite, bunScopes: v.bunScopes}, totals.Skipped, true
}

func (v *junitReportValidator) validate() bool {
	for {
		tok, err := v.dec.Token()
		if err == io.EOF {
			return v.root && len(v.suites) == 0
		}
		if err != nil || !v.consumeToken(tok) {
			return false
		}
	}
}

func (v *junitReportValidator) consumeToken(tok xml.Token) bool {
	switch tag := tok.(type) {
	case xml.StartElement:
		return v.consumeStart(tag)
	case xml.EndElement:
		i := len(v.suites) - 1
		if i < 0 || !v.suites[i].matches(v.counts) {
			return false
		}
		v.suites = v.suites[:i]
	case xml.CharData:
		return len(bytes.TrimSpace(tag)) == 0
	case xml.Directive:
		return false
	}
	return true
}

func (v *junitReportValidator) consumeStart(tag xml.StartElement) bool {
	if tag.Name.Space != "" || (v.root && len(v.suites) == 0) {
		return false
	}
	attrs, ok := parseXMLAttrs(tag.Attr)
	if !ok {
		return false
	}
	switch tag.Name.Local {
	case "testsuites", "testsuite":
		return v.startSuite(tag.Name.Local, attrs)
	case "properties", "system-out", "system-err":
		return v.root && v.dec.Skip() == nil
	case "testcase":
		return v.consumeTestcase(attrs)
	default:
		return false
	}
}

func (v *junitReportValidator) startSuite(tag string, attrs map[string]string) bool {
	if !v.root {
		v.root = true
		v.fileDepth = 1
		if tag == "testsuites" {
			v.fileDepth = 2
		}
	} else if tag == "testsuites" {
		return false
	}
	frame := junitSuiteFrame{
		tests: attrs["tests"], failures: attrs["failures"], errors: attrs["errors"],
		skipped: attrs["skipped"], before: v.counts,
	}
	if v.runner == "bun" && len(v.suites) >= v.fileDepth {
		parent := v.suites[len(v.suites)-1].bunScope
		frame.bunScope = &junitSuitePath{name: attrs["name"], parent: parent}
	}
	v.suites = append(v.suites, frame)
	return true
}

type junitCaseXML struct {
	XMLName    xml.Name        `xml:"testcase"`
	Name       string          `xml:"name,attr"`
	Classname  string          `xml:"classname,attr,omitempty"`
	File       string          `xml:"file,attr,omitempty"`
	Assertions string          `xml:"assertions,attr,omitempty"`
	Status     *junitStatusXML `xml:",any"`
}

type junitStatusXML struct {
	XMLName xml.Name
	Kind    string `xml:"type,attr,omitempty"`
}

func (v *junitReportValidator) consumeTestcase(attrs map[string]string) bool {
	depth := len(v.suites)
	if depth == 0 || attrs["name"] == "" || (v.runner != "" && depth < v.fileDepth) {
		return false
	}
	status, ok := readJUnitStatus(v.dec)
	if !ok {
		return false
	}
	v.counts.tests++
	if status != nil {
		switch status.XMLName.Local {
		case "failure":
			v.counts.failures++
		case "error":
			v.counts.errors++
		case "skipped":
			v.counts.skipped++
		}
	}
	if v.runner == "bun" {
		v.bunScopes = append(v.bunScopes, v.suites[depth-1].bunScope)
	}
	return v.cases.Encode(junitCaseXML{
		Name: attrs["name"], Classname: attrs["classname"], File: attrs["file"],
		Assertions: attrs["assertions"], Status: status,
	}) == nil
}

func readJUnitStatus(dec *xml.Decoder) (*junitStatusXML, bool) {
	var status *junitStatusXML
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, false
		}
		switch child := tok.(type) {
		case xml.EndElement:
			return status, true
		case xml.StartElement:
			switch child.Name.Local {
			case "properties", "system-out", "system-err":
			case "skipped", "failure", "error":
				if status != nil || child.Name.Space != "" {
					return nil, false
				}
				attrs, ok := parseXMLAttrs(child.Attr)
				if !ok {
					return nil, false
				}
				status = &junitStatusXML{XMLName: child.Name, Kind: attrs["type"]}
			default:
				return nil, false
			}
			if dec.Skip() != nil {
				return nil, false
			}
		case xml.CharData:
			if len(bytes.TrimSpace(child)) > 0 {
				return nil, false
			}
		}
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

func classifyJUnitCase(status junit.Status, kind string, exit int, hasAssertion bool) RegressionRunResult {
	r := RegressionRunResult{ExitCode: exit, Outcome: OutcomeSetupFailed}
	switch {
	case status == junit.StatusSkipped:
		r.Outcome, r.TestSkipped = OutcomeTestSkipped, true
	case status == junit.StatusPassed && exit == 0 && hasAssertion:
		r.Outcome, r.Passed, r.TestPassed, r.TestExecuted = OutcomePassed, true, true, true
	case (status == junit.StatusFailed || status == junit.StatusError) && exit == 1:
		r.TestExecuted, r.TestFailed = true, true
		switch kind {
		case "AssertionError", "java.lang.AssertionError", "org.opentest4j.AssertionFailedError", "junit.framework.AssertionFailedError":
			if status == junit.StatusFailed && hasAssertion {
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
