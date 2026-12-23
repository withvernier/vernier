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
	path         string
	delta        bool
	root         *os.Root
	out          []Requirement
	req          *Requirement
	scenario     *Scenario
	section      bool
	normative    bool
	when         bool
	then         bool
	lineNo       int
	reqParagraph []string
	emptyClause  *EARSIssue
	blocks       markdownBlockScanner
	seen         map[string]bool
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
		p.lineNo++
		if err := p.parseLine(line); err != nil {
			return nil, err
		}
	}
	if p.blocks.inFence || len(p.out) == 0 {
		return nil, p.fail("нет требований или не закрыт блок кода")
	}
	if err := p.finish(); err != nil {
		return nil, err
	}
	if err := checkRequirementsEARS(f); err != nil {
		return nil, err
	}
	if p.emptyClause != nil {
		issue := *p.emptyClause
		baseErr := fmt.Errorf("%s:%d: EARS [%s]: %s", f.Path, issue.Line, issue.RuleID, issue.Message)
		return nil, WrapRemediation(baseErr, RemediationForEARS(issue))
	}
	return p.out, nil
}

func (p *reqParser) fail(format string, args ...any) error {
	return fmt.Errorf("%s: %s", p.path, fmt.Sprintf(format, args...))
}

func (p *reqParser) finishScenario() error {
	if p.scenario != nil && (!p.when || !p.then || (!p.delta && len(p.scenario.Tests) == 0)) {
		return p.fail("%s: проверьте WHEN, THEN и ссылку на тест", p.scenario.Name)
	}
	return nil
}

func (p *reqParser) finish() error {
	p.flushParagraph()
	if p.req != nil && (!p.normative || len(p.req.Scenarios) == 0) {
		return p.fail("%s: нужны SHALL или MUST и сценарий", p.req.Name)
	}
	return p.finishScenario()
}

func (p *reqParser) parseLine(line string) error {
	if p.blocks.step(line) {
		p.flushParagraph()
		return nil
	}
	s := strings.TrimSpace(line)
	if s == "" {
		p.flushParagraph()
		return nil
	}
	if leadingIndentColumns(strings.TrimSuffix(line, "\r")) <= 3 {
		switch {
		case strings.HasPrefix(s, "# ") && !strings.HasPrefix(s, "## "):
			return p.handleTopHeading()
		case strings.HasPrefix(s, "## "):
			return p.handleSectionHeading(s)
		case strings.HasPrefix(s, "### Requirement:"):
			return p.handleRequirementHeading(s)
		case strings.HasPrefix(s, "### "):
			return p.handleOtherH3()
		case strings.HasPrefix(s, "#### Scenario:"):
			return p.handleScenarioHeading(s)
		case strings.HasPrefix(s, "#### "):
			return p.handleOtherH4()
		}
	}
	switch {
	case p.scenario != nil:
		return p.handleScenarioLine(s)
	case p.req != nil:
		p.handleRequirementLine(s)
	}
	return nil
}

func (p *reqParser) handleTopHeading() error {
	if err := p.finish(); err != nil {
		return err
	}
	p.req, p.scenario = nil, nil
	p.section = false
	return nil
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

func (p *reqParser) handleOtherH3() error {
	if err := p.finish(); err != nil {
		return err
	}
	p.req, p.scenario = nil, nil
	return nil
}

func (p *reqParser) handleOtherH4() error {
	p.flushParagraph()
	if err := p.finishScenario(); err != nil {
		return err
	}
	p.scenario = nil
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
	name, _ := parseRequirementHeading(s)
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
	p.flushParagraph()
	if p.scenario != nil {
		if err := p.finishScenario(); err != nil {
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
	if body, ok := cutClauseLine(s, "- **WHEN**"); ok {
		p.when = true
		if body == "" {
			p.recordEmptyClause("WHEN")
		}
	}
	if body, ok := cutClauseLine(s, "- **THEN**"); ok && p.when {
		p.then = true
		if body == "" {
			p.recordEmptyClause("THEN")
		}
	}
	if rest, ok := strings.CutPrefix(s, "- Test:"); ok {
		ref := strings.TrimSpace(strings.Trim(strings.TrimSpace(rest), "`"))
		if ref == "" {
			return p.fail("%s: пустая ссылка на тест", p.scenario.Name)
		}
		if p.root != nil {
			if err := CheckTest(p.root, ref); err != nil {
				return p.fail("%s: %v", p.scenario.Name, err)
			}
		}
		p.scenario.Tests = append(p.scenario.Tests, ref)
	}
	return nil
}

func cutClauseLine(s, marker string) (string, bool) {
	if s == marker {
		return "", true
	}
	if !strings.HasPrefix(s, marker) {
		return "", false
	}
	next := s[len(marker)]
	if next != ' ' && next != '\t' {
		return "", false
	}
	return strings.TrimSpace(s[len(marker):]), true
}

func (p *reqParser) recordEmptyClause(kind string) {
	if p.emptyClause != nil || p.req == nil || p.scenario == nil {
		return
	}
	p.emptyClause = &EARSIssue{
		File:        p.path,
		Line:        p.lineNo,
		Requirement: p.req.Name,
		Scenario:    p.scenario.Name,
		RuleID:      "spec.ears-empty-clause",
		Severity:    EARSSeverityError,
		Term:        kind,
		Message:     fmt.Sprintf("пустая или заглушечная клауза %s в сценарии %q", kind, p.scenario.Name),
		Suggestion:  fmt.Sprintf("Заполните клаузу %s конкретным проверяемым действием или наблюдаемым результатом.", kind),
	}
}

func (p *reqParser) handleRequirementLine(s string) {
	p.reqParagraph = append(p.reqParagraph, s)
}

func (p *reqParser) flushParagraph() {
	if len(p.reqParagraph) == 0 {
		return
	}
	text := strings.Join(p.reqParagraph, " ")
	p.reqParagraph = nil
	if p.req != nil && hasNormativeModal(text) {
		p.normative = true
	}
}

func hasNormativeModal(text string) bool {
	for _, word := range strings.Fields(stripMarkdownInlineCode(text)) {
		trimmed := strings.Trim(word, ".,;:!?()[]")
		if trimmed == "SHALL" || trimmed == "MUST" {
			return true
		}
	}
	return false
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
