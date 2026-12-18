package openspec

import (
	"fmt"
	"os"
	"strings"
)

type Requirement struct {
	Name      string     `json:"name"`
	Scenarios []Scenario `json:"scenarios"`
}
type Scenario struct {
	Name  string   `json:"name"`
	Tests []string `json:"tests"`
}

// The Next profile checks test references in the baseline. A draft can precede its tests.
func requirements(f File, delta bool, root *os.Root) ([]Requirement, error) {
	var out []Requirement
	var req *Requirement
	var scenario *Scenario
	var section, normative, when, then bool
	seen := map[string]bool{}
	fail := func(format string, args ...any) error {
		return fmt.Errorf("%s: %s", f.Path, fmt.Sprintf(format, args...))
	}
	finish := func() error {
		if req != nil && (!normative || scenario == nil) {
			return fail("%s: нужны SHALL или MUST и сценарий", req.Name)
		}
		if scenario != nil && (!when || !then || (!delta && len(scenario.Tests) == 0)) {
			return fail("%s: проверьте WHEN, THEN и ссылку на тест", scenario.Name)
		}
		return nil
	}
	fence := ""
	for line := range strings.SplitSeq(f.Body, "\n") {
		s := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(s, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") {
			fence = s[:3]
			continue
		}
		switch {
		case strings.HasPrefix(s, "## "):
			if err := finish(); err != nil {
				return nil, err
			}
			req, scenario = nil, nil
			section = (!delta && s == "## Requirements") || (delta && (s == "## ADDED Requirements" || s == "## MODIFIED Requirements"))
			if !section && strings.HasSuffix(s, " Requirements") {
				return nil, fail("неподдерживаемая секция %s", s)
			}
		case strings.HasPrefix(s, "### Requirement:"):
			if err := finish(); err != nil {
				return nil, err
			}
			name := strings.TrimSpace(strings.TrimPrefix(s, "### Requirement:"))
			if !section || name == "" || seen[name] {
				return nil, fail("секция или имя требования %q", name)
			}
			seen[name] = true
			out = append(out, Requirement{Name: name})
			req = &out[len(out)-1]
			scenario = nil
			normative = false
		case strings.HasPrefix(s, "#### Scenario:"):
			if scenario != nil {
				if err := finish(); err != nil {
					return nil, err
				}
			}
			name := strings.TrimSpace(strings.TrimPrefix(s, "#### Scenario:"))
			if req == nil || name == "" {
				return nil, fail("сценарий без требования или имени")
			}
			for _, prior := range req.Scenarios {
				if prior.Name == name {
					return nil, fail("повтор сценария %s", name)
				}
			}
			req.Scenarios = append(req.Scenarios, Scenario{Name: name})
			scenario = &req.Scenarios[len(req.Scenarios)-1]
			when, then = false, false
		case scenario != nil:
			if strings.HasPrefix(s, "- **WHEN** ") {
				when = true
			}
			if strings.HasPrefix(s, "- **THEN** ") && when {
				then = true
			}
			if strings.HasPrefix(s, "- Test: ") {
				ref := strings.Trim(strings.TrimPrefix(s, "- Test: "), "`")
				if root != nil {
					if err := CheckTest(root, ref); err != nil {
						return nil, fail("%s: %v", scenario.Name, err)
					}
				}
				scenario.Tests = append(scenario.Tests, ref)
			}
		case req != nil:
			for _, word := range strings.Fields(s) {
				if word == "SHALL" || word == "MUST" {
					normative = true
				}
			}
		}
	}
	if fence != "" || len(out) == 0 {
		return nil, fail("нет требований или не закрыт блок кода")
	}
	if err := finish(); err != nil {
		return nil, err
	}
	ears := LintFileEARS(f)
	for _, issue := range ears.Issues {
		if issue.Severity == EARSSeverityError {
			baseErr := fmt.Errorf("%s:%d: EARS [%s]: %s", f.Path, issue.Line, issue.RuleID, issue.Message)
			return nil, WrapRemediation(baseErr, RemediationForEARS(issue))
		}
	}
	return out, nil
}

// ValidateBundleTests checks any declared "- Test:" references in change delta specs against dir.
func ValidateBundleTests(dir string, b Bundle) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	prefix := "openspec/changes/" + b.Change + "/specs/"
	for _, f := range b.Files {
		if !strings.HasPrefix(f.Path, prefix) || !strings.HasSuffix(f.Path, "/spec.md") {
			continue
		}
		if _, err := requirements(f, true, root); err != nil {
			return err
		}
	}
	return nil
}
