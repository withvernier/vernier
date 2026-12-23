package openspec

import (
	"fmt"
	"os"
	"strings"

	"github.com/yuin/goldmark/ast"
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
	reqLine   int
	reqBody   []string
	earsIssue *EARSIssue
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
	doc, src := parseSpecMarkdown(f.Body)
	for node := doc.FirstChild(); node != nil; node = node.NextSibling() {
		if err := p.parseBlock(node, src); err != nil {
			return nil, err
		}
	}
	if len(p.out) == 0 {
		return nil, p.fail("нет требований или не закрыт блок кода")
	}
	if err := p.finish(); err != nil {
		return nil, err
	}
	if p.earsIssue != nil {
		issue := *p.earsIssue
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
	if p.req == nil {
		return nil
	}
	if !p.normative || len(p.req.Scenarios) == 0 {
		return p.fail("%s: нужны SHALL или MUST и сценарий", p.req.Name)
	}
	if issue, ok := checkRequirementBody(p.path, p.reqLine, p.req.Name, strings.Join(p.reqBody, " ")); ok {
		p.recordEARSIssue(issue)
	}
	return p.finishScenario()
}

func (p *reqParser) parseBlock(node ast.Node, src specMarkdownSource) error {
	switch n := node.(type) {
	case *ast.Heading:
		return p.handleHeading(src.heading(n))
	case *ast.FencedCodeBlock:
		if _, closed := n.Attribute(attrFenceClose); !closed {
			return p.fail("нет требований или не закрыт блок кода")
		}
	case *ast.Paragraph:
		if p.req != nil && p.scenario == nil {
			p.handleRequirementParagraph(n, src)
		}
	case *ast.List:
		if p.req != nil {
			return p.handleList(n, src)
		}
	}
	return nil
}

func (p *reqParser) handleHeading(heading markdownHeadingAST) error {
	switch heading.Level {
	case 1:
		return p.handleTopHeading()
	case 2:
		return p.handleSectionHeading(heading.Text)
	case 3:
		if name, ok := parseRequirementHeading("### " + heading.Text); ok {
			return p.handleRequirementHeading(name, heading.Line+1)
		}
		return p.handleOtherH3()
	case 4:
		if name, ok := strings.CutPrefix(heading.Text, "Scenario:"); ok {
			return p.handleScenarioHeading(strings.TrimSpace(name))
		}
		return p.handleOtherH4()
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
		return p.fail("неподдерживаемая секция ## %s", s)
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
	if err := p.finishScenario(); err != nil {
		return err
	}
	p.scenario = nil
	return nil
}

func isSupportedRequirementsSection(heading string, delta bool) bool {
	if !delta {
		return heading == "Requirements"
	}
	return heading == "ADDED Requirements" || heading == "MODIFIED Requirements"
}

func (p *reqParser) handleRequirementHeading(name string, lineNo int) error {
	if err := p.finish(); err != nil {
		return err
	}
	if !p.section || name == "" || p.seen[name] {
		return p.fail("секция или имя требования %q", name)
	}
	p.seen[name] = true
	p.out = append(p.out, Requirement{Name: name})
	p.req = &p.out[len(p.out)-1]
	p.scenario = nil
	p.normative = false
	p.reqLine = lineNo
	p.reqBody = nil
	return nil
}

func (p *reqParser) handleScenarioHeading(name string) error {
	if err := p.finishScenario(); err != nil {
		return err
	}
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

func (p *reqParser) handleList(list *ast.List, src specMarkdownSource) error {
	for item := list.FirstChild(); item != nil; item = item.NextSibling() {
		paragraph := listItemParagraph(item)
		if paragraph == nil {
			continue
		}
		if p.scenario == nil {
			p.handleRequirementParagraph(paragraph, src)
		} else if list.Marker == '-' {
			if err := p.handleScenarioItem(paragraph, src); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *reqParser) handleScenarioItem(node ast.Node, src specMarkdownSource) error {
	lines := node.Lines()
	line := src.line(lines.At(0))
	if body, ok := cutClauseLine(line.text, "**WHEN**"); ok {
		p.when = true
		p.lintClause("WHEN", line.lineNo, body, node, src)
	} else if body, ok := cutClauseLine(line.text, "**THEN**"); ok {
		p.then = p.then || p.when
		p.lintClause("THEN", line.lineNo, body, node, src)
	}
	if rest, ok := strings.CutPrefix(line.text, "Test:"); ok {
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

func (p *reqParser) lintClause(kind string, lineNo int, body string, node ast.Node, src specMarkdownSource) {
	clause := scenarioClause{kind: kind, scenName: p.scenario.Name, startNo: lineNo}
	if body != "" {
		clause.block.add(lineNo, body)
	}
	lines := node.Lines()
	for i := 1; i < lines.Len(); i++ {
		line := src.line(lines.At(i))
		clause.block.add(line.lineNo, line.text)
	}
	lintScenarioClause(p.path, p.req.Name, clause, p.recordEARSIssue)
}

func (p *reqParser) recordEARSIssue(issue EARSIssue) {
	if p.earsIssue == nil && issue.Severity == EARSSeverityError {
		p.earsIssue = &issue
	}
}

func (p *reqParser) handleRequirementParagraph(node ast.Node, src specMarkdownSource) {
	var block lineBlock
	lines := node.Lines()
	for i := 0; i < lines.Len(); i++ {
		line := src.line(lines.At(i))
		block.add(line.lineNo, line.text)
	}
	body := block.joined()
	p.normative = p.normative || hasNormativeModal(body)
	p.reqBody = append(p.reqBody, body)
	lintVagueBlock(p.path, p.req.Name, "", block, p.recordEARSIssue)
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
