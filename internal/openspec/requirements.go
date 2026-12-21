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

type reqParser struct {
	path      string
	delta     bool
	root      *os.Root
	out       []Requirement
	req       *Requirement
	scenario  *Scenario
	section   bool
	normative bool
	when      bool
	then      bool
	fence     string
	seen      map[string]bool
}

// The Next profile checks test references in the baseline. A draft can precede its tests.
func requirements(f File, delta bool, root *os.Root) ([]Requirement, error) {
	p := reqParser{
		path:  f.Path,
		delta: delta,
		root:  root,
		seen:  map[string]bool{},
	}
	for line := range strings.SplitSeq(f.Body, "\n") {
		if err := p.parseLine(line); err != nil {
			return nil, err
		}
	}
	if p.fence != "" || len(p.out) == 0 {
		return nil, p.fail("нет требований или не закрыт блок кода")
	}
	if err := p.finish(); err != nil {
		return nil, err
	}
	if err := checkRequirementsEARS(f); err != nil {
		return nil, err
	}
	return p.out, nil
}

func (p *reqParser) fail(format string, args ...any) error {
	return fmt.Errorf("%s: %s", p.path, fmt.Sprintf(format, args...))
}

func (p *reqParser) finish() error {
	if p.req != nil && (!p.normative || p.scenario == nil) {
		return p.fail("%s: нужны SHALL или MUST и сценарий", p.req.Name)
	}
	if p.scenario != nil && (!p.when || !p.then || (!p.delta && len(p.scenario.Tests) == 0)) {
		return p.fail("%s: проверьте WHEN, THEN и ссылку на тест", p.scenario.Name)
	}
	return nil
}

func (p *reqParser) parseLine(line string) error {
	s := strings.TrimSpace(line)
	if p.handleFence(s) {
		return nil
	}
	switch {
	case strings.HasPrefix(s, "## "):
		return p.handleSectionHeading(s)
	case strings.HasPrefix(s, "### Requirement:"):
		return p.handleRequirementHeading(s)
	case strings.HasPrefix(s, "#### Scenario:"):
		return p.handleScenarioHeading(s)
	case p.scenario != nil:
		return p.handleScenarioLine(s)
	case p.req != nil:
		p.handleRequirementLine(s)
	}
	return nil
}

func (p *reqParser) handleFence(s string) bool {
	if p.fence != "" {
		if strings.HasPrefix(s, p.fence) {
			p.fence = ""
		}
		return true
	}
	if strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") {
		p.fence = s[:3]
		return true
	}
	return false
}

func (p *reqParser) handleSectionHeading(s string) error {
	if err := p.finish(); err != nil {
		return err
	}
	p.req, p.scenario = nil, nil
	p.section = isSupportedRequirementsSection(s, p.delta)
	if !p.section && strings.HasSuffix(s, " Requirements") {
		return p.fail("неподдерживаемая секция %s", s)
	}
	return nil
}

func isSupportedRequirementsSection(heading string, delta bool) bool {
	if !delta {
		return heading == "## Requirements"
	}
	return heading == "## ADDED Requirements" || heading == "## MODIFIED Requirements"
}

func (p *reqParser) handleRequirementHeading(s string) error {
	if err := p.finish(); err != nil {
		return err
	}
	name := strings.TrimSpace(strings.TrimPrefix(s, "### Requirement:"))
	if !p.section || name == "" || p.seen[name] {
		return p.fail("секция или имя требования %q", name)
	}
	p.seen[name] = true
	p.out = append(p.out, Requirement{Name: name})
	p.req = &p.out[len(p.out)-1]
	p.scenario = nil
	p.normative = false
	return nil
}

func (p *reqParser) handleScenarioHeading(s string) error {
	if p.scenario != nil {
		if err := p.finish(); err != nil {
			return err
		}
	}
	name := strings.TrimSpace(strings.TrimPrefix(s, "#### Scenario:"))
	if p.req == nil || name == "" {
		return p.fail("сценарий без требования или имени")
	}
	for _, prior := range p.req.Scenarios {
		if prior.Name == name {
			return p.fail("повтор сценария %s", name)
		}
	}
	p.req.Scenarios = append(p.req.Scenarios, Scenario{Name: name})
	p.scenario = &p.req.Scenarios[len(p.req.Scenarios)-1]
	p.when, p.then = false, false
	return nil
}

func (p *reqParser) handleScenarioLine(s string) error {
	if strings.HasPrefix(s, "- **WHEN** ") {
		p.when = true
	}
	if strings.HasPrefix(s, "- **THEN** ") && p.when {
		p.then = true
	}
	if strings.HasPrefix(s, "- Test: ") {
		ref := strings.Trim(strings.TrimPrefix(s, "- Test: "), "`")
		if p.root != nil {
			if err := CheckTest(p.root, ref); err != nil {
				return p.fail("%s: %v", p.scenario.Name, err)
			}
		}
		p.scenario.Tests = append(p.scenario.Tests, ref)
	}
	return nil
}

func (p *reqParser) handleRequirementLine(s string) {
	for _, word := range strings.Fields(s) {
		if word == "SHALL" || word == "MUST" {
			p.normative = true
		}
	}
}

func checkRequirementsEARS(f File) error {
	ears := LintFileEARS(f)
	for _, issue := range ears.Issues {
		if issue.Severity == EARSSeverityError {
			baseErr := fmt.Errorf("%s:%d: EARS [%s]: %s", f.Path, issue.Line, issue.RuleID, issue.Message)
			return WrapRemediation(baseErr, RemediationForEARS(issue))
		}
	}
	return nil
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
