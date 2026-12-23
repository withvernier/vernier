package openspec

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Issue описывает структурную или семантическую ошибку валидации OpenSpec Markdown.
type Issue struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

func (i Issue) String() string {
	return fmt.Sprintf("%s: %s", i.Path, i.Message)
}

// MergeSpecResult описывает результат семантического 3-way слияния базовой спецификации OpenSpec.
type MergeSpecResult struct {
	Merged          string   `json:"merged"`
	Clean           bool     `json:"clean"`
	Conflicts       []string `json:"conflicts,omitempty"`
	AddedFromOurs   []string `json:"added_from_ours,omitempty"`
	AddedFromTheirs []string `json:"added_from_theirs,omitempty"`
}

type reqBlock struct {
	Key   string
	Title string
	Body  string
}

type parsedBaselineSpec struct {
	frontmatter   string
	heading       string
	preamble      string
	reqIntro      string
	trailing      string
	reqs          []reqBlock
	byKey         map[string]reqBlock
	duplicates    []string
	unclosedFence bool
}

// ValidateSpecMarkdown проверяет OpenSpec Markdown с помощью локального валидатора
// requirements (baseline при isDelta=false, delta при isDelta=true).
func ValidateSpecMarkdown(relPath, content string, isDelta bool) []Issue {
	relPath = strings.TrimSpace(relPath)
	if !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		return []Issue{{Path: relPath, Message: "нужен текст UTF-8"}}
	}
	if _, err := requirements(File{Path: relPath, Body: content}, isDelta, nil); err != nil {
		msg := err.Error()
		if relPath != "" {
			msg = strings.TrimPrefix(msg, relPath+": ")
		}
		return []Issue{{Path: relPath, Message: msg}}
	}
	return nil
}

// ParseBaselineSpecCapability проверяет, что относительный путь имеет строгий вид
// openspec/specs/<capability>/spec.md, и возвращает имя capability.
func ParseBaselineSpecCapability(relSlash string) (string, bool) {
	raw := strings.ReplaceAll(strings.TrimSpace(relSlash), "\\", "/")
	if raw == "" || strings.HasPrefix(raw, "/") {
		return "", false
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return "", false
		}
	}
	p := strings.TrimPrefix(path.Clean(raw), "./")
	rest, ok := strings.CutPrefix(p, "openspec/specs/")
	if !ok {
		return "", false
	}
	capName, ok := strings.CutSuffix(rest, "/spec.md")
	if !ok || !isSafeCapabilityName(capName) {
		return "", false
	}
	return capName, true
}

func isSafeCapabilityName(capName string) bool {
	if capName == "" || capName == "." || capName == ".." || strings.ContainsAny(capName, `/\`) {
		return false
	}
	for _, r := range capName {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func normalizeReqKey(name string) string {
	return strings.TrimSpace(name)
}

func normalizeSpecBlock(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
}

func mergeThreeWayText(base, ours, theirs string) (string, bool) {
	if ours == theirs {
		return ours, true
	}
	if ours == base {
		return theirs, true
	}
	if theirs == base {
		return ours, true
	}
	return "", false
}

// MergeBaselineSpec3Way выполняет детерминированное семантическое 3-way слияние
// базовой спецификации openspec/specs/<capName>/spec.md по блокам `### Requirement:`.
func MergeBaselineSpec3Way(base, ours, theirs, capName string) (MergeSpecResult, error) {
	capName = strings.TrimSpace(capName)
	if !isSafeCapabilityName(capName) {
		return MergeSpecResult{}, errors.New("capability name is required")
	}

	if res, deleted := checkBaselineFileDeletion(base, ours, theirs); deleted {
		return res, nil
	}

	baseDoc := parseBaselineSpecDoc(base)
	oursDoc := parseBaselineSpecDoc(ours)
	theirsDoc := parseBaselineSpecDoc(theirs)

	var conflicts []string
	if baseDoc.unclosedFence || oursDoc.unclosedFence || theirsDoc.unclosedFence {
		conflicts = append(conflicts, "unclosed code fence")
	}
	conflicts = appendDuplicateConflicts(conflicts, baseDoc.duplicates, oursDoc.duplicates, theirsDoc.duplicates)
	mergedFrontmatter, ok := mergeThreeWayText(baseDoc.frontmatter, oursDoc.frontmatter, theirsDoc.frontmatter)
	if !ok {
		conflicts = append(conflicts, "frontmatter")
	}
	mergedHeading, ok := mergeThreeWayText(baseDoc.heading, oursDoc.heading, theirsDoc.heading)
	if !ok {
		conflicts = append(conflicts, "heading")
	}
	if mergedHeading == "" {
		mergedHeading = "# Capability: " + capName
	}

	mergedPreamble, ok := mergeThreeWayText(baseDoc.preamble, oursDoc.preamble, theirsDoc.preamble)
	if !ok {
		conflicts = append(conflicts, "preamble")
	}

	mergedReqIntro, ok := mergeThreeWayText(baseDoc.reqIntro, oursDoc.reqIntro, theirsDoc.reqIntro)
	if !ok {
		conflicts = append(conflicts, "requirements intro")
	}

	mergedTrailing, ok := mergeThreeWayText(baseDoc.trailing, oursDoc.trailing, theirsDoc.trailing)
	if !ok {
		conflicts = append(conflicts, "trailing sections")
	}

	mergedReqs, addedOurs, addedTheirs, reqConflicts := mergeRequirementBlocks(baseDoc, oursDoc, theirsDoc)
	conflicts = append(conflicts, reqConflicts...)
	if len(conflicts) > 0 {
		return MergeSpecResult{
			Clean:           false,
			Conflicts:       conflicts,
			AddedFromOurs:   addedOurs,
			AddedFromTheirs: addedTheirs,
		}, nil
	}

	merged := renderBaselineSpec(mergedHeading, mergedPreamble, mergedReqIntro, mergedReqs, mergedTrailing)
	if mergedFrontmatter != "" {
		merged = mergedFrontmatter + "\n\n" + merged
	}
	validation := baselineValidationMarkdown(merged)
	specPath := "openspec/specs/" + capName + "/spec.md"
	if issues := ValidateSpecMarkdown(specPath, validation, false); len(issues) > 0 {
		return MergeSpecResult{
			Merged:          merged,
			Clean:           false,
			Conflicts:       []string{"openspec validation: " + issues[0].Message},
			AddedFromOurs:   addedOurs,
			AddedFromTheirs: addedTheirs,
		}, nil
	}
	if _, invIssues := ValidateInvariants(map[string]string{capName: validation}); len(invIssues) > 0 {
		invConflicts := make([]string, 0, len(invIssues))
		for _, issue := range invIssues {
			invConflicts = append(invConflicts, "invariant validation: "+issue.Code+": "+issue.Message)
		}
		return MergeSpecResult{
			Merged:          merged,
			Clean:           false,
			Conflicts:       invConflicts,
			AddedFromOurs:   addedOurs,
			AddedFromTheirs: addedTheirs,
		}, nil
	}

	return MergeSpecResult{
		Merged:          merged,
		Clean:           true,
		AddedFromOurs:   addedOurs,
		AddedFromTheirs: addedTheirs,
	}, nil
}

func checkBaselineFileDeletion(base, ours, theirs string) (MergeSpecResult, bool) {
	baseNorm := normalizeSpecBlock(base)
	oursNorm := normalizeSpecBlock(ours)
	theirsNorm := normalizeSpecBlock(theirs)
	if baseNorm == "" || (oursNorm != "" && theirsNorm != "") {
		return MergeSpecResult{}, false
	}
	switch {
	case oursNorm == "" && theirsNorm != "" && theirsNorm != baseNorm:
		return MergeSpecResult{
			Clean:     false,
			Conflicts: []string{"file deleted in ours vs modified in theirs"},
		}, true
	case theirsNorm == "" && oursNorm != "" && oursNorm != baseNorm:
		return MergeSpecResult{
			Clean:     false,
			Conflicts: []string{"file deleted in theirs vs modified in ours"},
		}, true
	default:
		return MergeSpecResult{
			Clean:     false,
			Conflicts: []string{"file deleted"},
		}, true
	}
}

func mergeRequirementBlocks(baseDoc, oursDoc, theirsDoc parsedBaselineSpec) (merged []reqBlock, addedOurs, addedTheirs, conflicts []string) {
	seen := make(map[string]bool, len(oursDoc.reqs)+len(theirsDoc.reqs)+len(baseDoc.reqs))

	// 1. Уцелевшие и добавленные требования в порядке ours.
	for _, oReq := range oursDoc.reqs {
		seen[oReq.Key] = true
		block, added, conflict := mergeOursRequirement(oReq, baseDoc, theirsDoc)
		if conflict != "" {
			conflicts = append(conflicts, conflict)
			continue
		}
		if block != nil {
			merged = append(merged, *block)
		}
		if added {
			addedOurs = append(addedOurs, oReq.Title)
		}
	}

	// 2. Требования из base, удалённые в ours.
	for _, bReq := range baseDoc.reqs {
		if seen[bReq.Key] {
			continue
		}
		seen[bReq.Key] = true
		tReq, inTheirs := theirsDoc.byKey[bReq.Key]
		if !inTheirs {
			continue
		}
		if normalizeSpecBlock(tReq.Body) != normalizeSpecBlock(bReq.Body) {
			conflicts = append(conflicts, bReq.Title)
		}
	}

	// 3. Требования, добавленные только в theirs (в их порядке из theirs).
	for _, tReq := range theirsDoc.reqs {
		if seen[tReq.Key] {
			continue
		}
		seen[tReq.Key] = true
		merged = append(merged, tReq)
		addedTheirs = append(addedTheirs, tReq.Title)
	}
	return merged, addedOurs, addedTheirs, conflicts
}

func mergeOursRequirement(oReq reqBlock, baseDoc, theirsDoc parsedBaselineSpec) (*reqBlock, bool, string) {
	bReq, inBase := baseDoc.byKey[oReq.Key]
	tReq, inTheirs := theirsDoc.byKey[oReq.Key]
	oBody := normalizeSpecBlock(oReq.Body)

	if inBase {
		bBody := normalizeSpecBlock(bReq.Body)
		if !inTheirs {
			if oBody != bBody {
				return nil, false, oReq.Title
			}
			return nil, false, ""
		}
		tBody := normalizeSpecBlock(tReq.Body)
		switch {
		case oBody == tBody, tBody == bBody:
			return &oReq, false, ""
		case oBody == bBody:
			return &tReq, false, ""
		default:
			return nil, false, oReq.Title
		}
	}

	if !inTheirs {
		return &oReq, true, ""
	}
	if oBody == normalizeSpecBlock(tReq.Body) {
		return &oReq, false, ""
	}
	return nil, false, oReq.Title
}

func renderBaselineSpec(heading, preamble, reqIntro string, reqs []reqBlock, trailing string) string {
	var out strings.Builder
	out.WriteString(strings.TrimSpace(heading))
	if preamble != "" {
		out.WriteString("\n\n")
		out.WriteString(preamble)
	}
	out.WriteString("\n\n## Requirements\n")
	if reqIntro != "" {
		out.WriteString("\n")
		out.WriteString(reqIntro)
		out.WriteString("\n")
	}
	for _, r := range reqs {
		out.WriteString("\n")
		out.WriteString(strings.TrimSpace(r.Body))
		out.WriteString("\n")
	}
	if trailing != "" {
		out.WriteString("\n")
		out.WriteString(trailing)
		out.WriteString("\n")
	}
	return out.String()
}

type baselineSpecParser struct {
	heading          string
	preambleLines    []string
	reqIntroLines    []string
	trailingLines    []string
	reqs             []reqBlock
	duplicates       []string
	seenRequirements bool
	inRequirements   bool
	inReqIntro       bool
	curName          string
	curLines         []string
}

func parseBaselineSpecDoc(content string) parsedBaselineSpec {
	doc := parseContractMarkdown(content)
	var p baselineSpecParser
	pos := doc.bodyLine()
	for _, h := range doc.headings {
		p.appendBodyLines(doc.lines[pos:h.Line])
		p.parseHeading(h, doc.lines[h.Line:h.end])
		pos = h.end
	}
	p.appendBodyLines(doc.lines[pos:])
	p.flushReq()
	return p.result(doc)
}

// baselineValidationMarkdown supplies the existing semantic validators with
// the AST's section headings while keeping their source line numbers.
func baselineValidationMarkdown(content string) string {
	if !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		return content
	}
	doc := parseContractMarkdown(content)
	start := doc.bodyLine()
	clear(doc.lines[:start])
	for i := start; i < len(doc.lines); i++ {
		marker, _, _ := strings.Cut(strings.TrimSpace(doc.lines[i]), " ")
		switch marker {
		case "#", "##", "###", "####":
			doc.lines[i] = ""
		}
	}
	for _, h := range doc.headings {
		clear(doc.lines[h.Line:h.end])
		if h.Text != "" {
			doc.lines[h.Line] = h.label()
		}
	}
	return strings.Join(doc.lines, "\n")
}

func (p *baselineSpecParser) flushReq() {
	if p.curName == "" {
		return
	}
	appendReqBlock(&p.reqs, &p.duplicates, p.curName, strings.TrimSpace(strings.Join(p.curLines, "\n")))
	p.curName = ""
	p.curLines = nil
}

func (p *baselineSpecParser) appendBodyLines(lines []string) {
	switch {
	case p.curName != "":
		p.curLines = append(p.curLines, lines...)
	case p.inReqIntro:
		p.reqIntroLines = append(p.reqIntroLines, lines...)
	case p.seenRequirements:
		p.trailingLines = append(p.trailingLines, lines...)
	default:
		p.preambleLines = append(p.preambleLines, lines...)
	}
}

func (p *baselineSpecParser) parseHeading(h contractHeading, lines []string) {
	switch {
	case h.Level == 1 && h.Text != "":
		p.flushReq()
		p.inRequirements = false
		p.inReqIntro = false
		if p.heading == "" {
			p.heading = strings.TrimSpace(strings.Join(lines, "\n"))
		} else {
			p.appendBodyLines(lines)
		}
	case h.Level == 2 && h.Text == "Requirements":
		p.flushReq()
		p.seenRequirements = true
		p.inRequirements = true
		p.inReqIntro = true
	case h.Level == 2 && h.Text != "":
		p.flushReq()
		p.inRequirements = false
		p.inReqIntro = false
		p.appendBodyLines(lines)
	default:
		if name, ok := parseRequirementHeading(h.label()); ok && name != "" && p.inRequirements {
			p.flushReq()
			p.inReqIntro = false
			p.curName = name
		}
		p.appendBodyLines(lines)
	}
}

func (p *baselineSpecParser) result(doc contractMarkdown) parsedBaselineSpec {
	byKey := make(map[string]reqBlock, len(p.reqs))
	for _, r := range p.reqs {
		byKey[r.Key] = r
	}
	return parsedBaselineSpec{
		frontmatter:   doc.frontmatter,
		heading:       strings.TrimSpace(p.heading),
		preamble:      trimBlankSpecLines(p.preambleLines),
		reqIntro:      trimBlankSpecLines(p.reqIntroLines),
		trailing:      trimBlankSpecLines(p.trailingLines),
		reqs:          p.reqs,
		byKey:         byKey,
		duplicates:    p.duplicates,
		unclosedFence: doc.unclosedFence,
	}
}

func trimBlankSpecLines(lines []string) string {
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}

func appendDuplicateConflicts(conflicts []string, lists ...[]string) []string {
	seen := make(map[string]bool)
	for _, list := range lists {
		for _, title := range list {
			key := normalizeReqKey(title)
			if seen[key] {
				continue
			}
			seen[key] = true
			conflicts = append(conflicts, "duplicate requirement: "+title)
		}
	}
	return conflicts
}

func appendReqBlock(reqs *[]reqBlock, duplicates *[]string, title, body string) {
	key := normalizeReqKey(title)
	for _, r := range *reqs {
		if r.Key == key {
			if duplicates != nil {
				*duplicates = append(*duplicates, title)
			}
			return
		}
	}
	*reqs = append(*reqs, reqBlock{Key: key, Title: title, Body: body})
}
