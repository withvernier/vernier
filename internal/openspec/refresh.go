package openspec

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode"
)

// KnowledgeGaps compares an accepted bundle with documents from one target commit.
func KnowledgeGaps(b Bundle, files map[string]string) ([]string, error) {
	var live Architecture
	if err := decode(files[manifest], &live); err != nil || len(live.Components) == 0 {
		return nil, fmt.Errorf("не удалось прочитать карту C4 в Git")
	}
	approved, adrs, caps, changes, err := collectBundleGaps(b, files)
	if err != nil {
		return nil, err
	}
	components, compChanges := componentCapabilityGaps(approved, live, caps)
	changes = append(changes, compChanges...)
	changes = appendRelationGaps(approved, live, components, changes)
	return appendGapSummary(changes, caps, components, adrs), nil
}

func collectBundleGaps(b Bundle, files map[string]string) (Architecture, []ADR, []string, []string, error) {
	var approved Architecture
	var adrs []ADR
	var caps, changes []string
	for _, f := range b.Files {
		switch {
		case f.Path == manifest:
			if err := decode(f.Body, &approved); err != nil {
				return approved, nil, nil, nil, err
			}
		case decisionPath.MatchString(f.Path):
			adr, err := parseADR(f)
			if err != nil {
				return approved, nil, nil, nil, err
			}
			adrs = append(adrs, adr)
		case strings.HasSuffix(f.Path, "/spec.md"):
			cap, specChanges, err := specRequirementGaps(f, files)
			if err != nil {
				return approved, nil, nil, nil, err
			}
			caps = appendUnique(caps, cap)
			changes = append(changes, specChanges...)
		}
	}
	return approved, adrs, caps, changes, nil
}

func specRequirementGaps(f File, files map[string]string) (string, []string, error) {
	cap := path.Base(path.Dir(f.Path))
	target := "openspec/specs/" + cap + "/spec.md"
	if body, ok := files[target]; ok {
		if _, err := requirements(File{Path: target, Body: body}, false, nil); err != nil {
			return "", nil, err
		}
	}
	baseline := requirementBlocks(files[target])
	delta := requirementBlocks(f.Body)
	reqs, err := requirements(f, true, nil)
	if err != nil {
		return "", nil, err
	}
	var changes []string
	for _, req := range reqs {
		before, after := baseline[req.Name], delta[req.Name]
		if before == after {
			continue
		}
		action := "Добавить"
		if before != "" {
			action = "Сверить редакцию"
		}
		changes = append(changes, fmt.Sprintf("%s «%s» в %s", action, req.Name, target))
		if before != "" {
			changes = append(changes, DiffSummary(before, after)...)
		}
	}
	return cap, changes, nil
}

func componentCapabilityGaps(approved, live Architecture, caps []string) ([]string, []string) {
	var components, changes []string
	for _, c := range approved.Components {
		for _, cap := range c.Capabilities {
			if !slices.Contains(caps, cap) {
				continue
			}
			components = appendUnique(components, c.ID)
			if !hasLiveCapability(live.Components, c.ID, cap) {
				changes = append(changes, "Проверить связь C4 "+c.ID+" с "+cap+" в "+manifest)
			}
		}
	}
	return components, changes
}

func hasLiveCapability(components []Component, id, cap string) bool {
	return slices.ContainsFunc(components, func(other Component) bool {
		return other.ID == id && slices.Contains(other.Capabilities, cap)
	})
}

func appendRelationGaps(approved, live Architecture, components, changes []string) []string {
	for _, r := range approved.Relations {
		if !slices.Contains(components, r.From) && !slices.Contains(components, r.To) {
			continue
		}
		if !hasLiveRelation(live.Relations, r) {
			link := r.From + " -> " + r.To
			if via := strings.TrimSpace(r.Via); via != "" {
				link += " (" + via + ")"
			}
			changes = appendUnique(changes, "Проверить связь C4 "+link+" в "+manifest)
		}
	}
	return changes
}

func hasLiveRelation(relations []Relation, target Relation) bool {
	wantVia := strings.TrimSpace(target.Via)
	return slices.ContainsFunc(relations, func(other Relation) bool {
		return target.From == other.From &&
			target.To == other.To &&
			wantVia == strings.TrimSpace(other.Via)
	})
}

func appendGapSummary(changes, caps, components []string, adrs []ADR) []string {
	if len(changes) == 0 {
		return changes
	}
	var decisions []string
	for _, adr := range adrs {
		if adrMatchesGap(adr, caps, components) {
			decisions = appendUnique(decisions, adr.Path)
		}
	}
	if len(components) > 0 {
		changes = append(changes, "Затронутые компоненты C4: "+strings.Join(components, ", "))
	}
	if len(decisions) > 0 {
		changes = append(changes, "Кандидаты на пересмотр: "+strings.Join(decisions, ", "))
	}
	return changes
}

func adrMatchesGap(adr ADR, caps, components []string) bool {
	return slices.ContainsFunc(adr.Capabilities, func(cap string) bool { return slices.Contains(caps, cap) }) ||
		slices.ContainsFunc(adr.Affects, func(id string) bool { return slices.Contains(components, id) })
}

// Preserve normative text and examples. Test references are added during promotion.
func requirementBlocks(body string) map[string]string {
	blocks := map[string]string{}
	lines := splitLines(body)
	if len(lines) == 0 {
		return blocks
	}
	codeLines := scanCodeBlockLinesAST(strings.Join(lines, "\n"))
	var scanner markdownBlockScanner
	var reqLines []string
	var key string
	finish := func() {
		if key != "" {
			blocks[key] = strings.Join(reqLines, "\n")
		}
		key = ""
		reqLines = nil
	}
	for i, line := range lines {
		inCode := scanner.step(line) || (i < len(codeLines) && codeLines[i])
		if !inCode {
			s := strings.TrimSpace(line)
			if s == "" || strings.HasPrefix(s, "- Test:") {
				continue
			}
			if leadingIndentColumns(strings.TrimSuffix(line, "\r")) <= 3 {
				if nextKey, stop := refreshRequirementHeadingBoundary(s); stop {
					finish()
					key = nextKey
					continue
				}
			}
		}
		if key != "" {
			reqLines = append(reqLines, strings.TrimRight(line, " \t"))
		}
	}
	finish()
	return blocks
}

func refreshRequirementHeadingBoundary(trimmed string) (string, bool) {
	switch {
	case strings.HasPrefix(trimmed, "# "), strings.HasPrefix(trimmed, "## "):
		return "", true
	case strings.HasPrefix(trimmed, "### Requirement:"):
		name, _ := parseRequirementHeading(trimmed)
		return name, true
	case strings.HasPrefix(trimmed, "### "):
		return "", true
	default:
		return "", false
	}
}

// Only flag known process claims, never whole files or historical comparisons.
func GuideWarnings(files map[string]string, changes []string) []string {
	var warnings []string
	for _, rule := range []struct{ file, claim, requires string }{
		{"docs/diagrams/atlas.html", "в next реализовано сравнение без записи", ""},
		{"docs/diagrams/README.md", "первый прототип next только читает и сравнивает состояния", ""},
		{"docs/diagrams/03-execution.md", "атомарная передача прав другому исполнителю на схеме 14 пока проектируется", "consult-vs-handoff-run"},
		{"docs/diagrams/atlas.html", "схема показывает предложенную передачу с согласием получателя", "consult-vs-handoff-run"},
	} {
		if rule.requires != "" && !slices.Contains(changes, rule.requires) {
			continue
		}
		if line, ok := refreshFindActiveClaimLine(files[rule.file], rule.claim); ok {
			warnings = append(warnings, fmt.Sprintf("Проверить описание в %s, строка %d: «%s»", rule.file, line, rule.claim))
		}
	}
	return warnings
}

var (
	refreshHistoricalWordPrefixes = []string{
		"раньше", "ранее", "прежде", "изначально", "считалось",
		"историч", "архивн", "устарел", "устаревш",
		"previously", "formerly", "historically", "historical", "deprecated", "archived", "legacy",
	}
	refreshHistoricalPhrases = []string{
		"в прошлом", "до этого", "в ранней версии", "в старой версии",
		"в прошлой версии", "в прежней версии", "used to", "in the past",
	}
)

func refreshFindActiveClaimLine(body, claim string) (int, bool) {
	if body == "" || claim == "" {
		return 0, false
	}
	text := strings.ToLower(body)
	offset := 0
	for offset < len(text) {
		rel := strings.Index(text[offset:], claim)
		if rel < 0 {
			return 0, false
		}
		pos := offset + rel
		if !refreshIsHistoricalMention(text, pos, len(claim)) {
			return 1 + strings.Count(text[:pos], "\n"), true
		}
		offset = pos + len(claim)
	}
	return 0, false
}

func refreshIsHistoricalMention(text string, pos, claimLen int) bool {
	if refreshInsideHTMLComment(text, pos) {
		return true
	}
	lineStart := strings.LastIndexByte(text[:pos], '\n') + 1
	lineEnd := len(text)
	if nl := strings.IndexByte(text[pos+claimLen:], '\n'); nl >= 0 {
		lineEnd = pos + claimLen + nl
	}
	rawPrefix := text[lineStart:pos]
	if refreshInsideStrikethrough(rawPrefix) {
		return true
	}
	prefix := refreshSentenceLead(refreshStripHTMLWithBlockBreaks(rawPrefix))
	if refreshHasHistoricalMarker(prefix) {
		return true
	}
	suffix := refreshSentenceTail(refreshStripHTMLWithBlockBreaks(text[pos+claimLen : lineEnd]))
	return refreshHasHistoricalMarker(suffix)
}

func refreshInsideHTMLComment(text string, pos int) bool {
	openIdx := strings.LastIndex(text[:pos], "<!--")
	return openIdx >= 0 && !strings.Contains(text[openIdx+4:pos], "-->")
}

func refreshInsideStrikethrough(rawPrefix string) bool {
	for _, tag := range []struct{ open, close string }{{"<del", "</del>"}, {"<s>", "</s>"}, {"<s ", "</s>"}} {
		openIdx := strings.LastIndex(rawPrefix, tag.open)
		if openIdx >= 0 && strings.LastIndex(rawPrefix, tag.close) < openIdx {
			return true
		}
	}
	return false
}

func refreshStripHTMLWithBlockBreaks(s string) string {
	if !strings.ContainsRune(s, '<') {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != '<' {
			out.WriteByte(s[i])
			i++
			continue
		}
		end := strings.IndexByte(s[i:], '>')
		if end < 0 {
			out.WriteString(s[i:])
			break
		}
		tag := s[i+1 : i+end]
		if refreshIsBlockHTMLTag(tag) {
			out.WriteByte('\n')
		} else {
			out.WriteByte(' ')
		}
		i += end + 1
	}
	return out.String()
}

func refreshIsBlockHTMLTag(tag string) bool {
	name := strings.TrimLeft(strings.TrimSpace(tag), "/")
	if idx := strings.IndexAny(name, " \t\r\n/"); idx >= 0 {
		name = name[:idx]
	}
	switch name {
	case "p", "div", "li", "td", "th", "tr", "br", "section", "article", "h1", "h2", "h3", "h4", "h5", "h6":
		return true
	default:
		return false
	}
}

func refreshSentenceLead(s string) string {
	if idx := strings.LastIndexByte(s, '\n'); idx >= 0 {
		s = s[idx+1:]
	}
	for i := len(s) - 1; i >= 0; i-- {
		switch s[i] {
		case '.', '!', '?', ';':
			if i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t' {
				return s[i+1:]
			}
		}
	}
	return s
}

func refreshSentenceTail(s string) string {
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = s[:idx]
	}
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '.', '!', '?', ';':
			if i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t' {
				return s[:i]
			}
		}
	}
	return s
}

func refreshHasHistoricalMarker(clause string) bool {
	words := strings.FieldsFunc(clause, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if len(words) == 0 {
		return false
	}
	for _, w := range words {
		for _, pref := range refreshHistoricalWordPrefixes {
			if strings.HasPrefix(w, pref) {
				return true
			}
		}
	}
	joined := " " + strings.Join(words, " ") + " "
	for _, phrase := range refreshHistoricalPhrases {
		if strings.Contains(joined, " "+phrase+" ") {
			return true
		}
	}
	return false
}
