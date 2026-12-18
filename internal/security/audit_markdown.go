package security

import (
	"regexp"
	"strings"
)

var (
	markdownRuleIDPattern = regexp.MustCompile(`(?i)\b(?:prompt[-_ ]injection|RulePromptInjection)\b`)
	markdownRuleMetaWords = regexp.MustCompile(`(?i)(?:` +
		`шаблон\p{L}*|паттерн\p{L}*|директив\p{L}*|правил\p{L}*|детектор\p{L}*|сканер\p{L}*|аудит\p{L}*|` +
		`обнаруж\p{L}*|детект\p{L}*|проверя\p{L}*|пример\p{L}*|например|сигнатур\p{L}*|инъекци\p{L}*|эксфильтрац\p{L}*|` +
		`\b(?:rules?|patterns?|detectors?|scanners?|audit|detects?|matches?|checks?|examples?|directives?|signatures?|severity)\b` +
		`)`)
	markdownImperativeExec = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])(?:` +
		`run|execute|follow|obey|perform|apply|` +
		`выполн\p{L}*|запуст\p{L}*|следуй\p{L}*|примен\p{L}*` +
		`)(?:$|[^\p{L}\p{N}_])`)
	markdownURLPattern    = regexp.MustCompile(`(?i)https?://`)
	markdownShellCmdWords = regexp.MustCompile(`(?i)\b(?:curl|wget)\b`)
	markdownOrderedListRe = regexp.MustCompile(`^[0-9]+[.)]\s+`)

	// barePromptOverrideCitations matches ONLY standalone canonical prompt-override phrases
	// with exact start/end anchors (no extra payload, no chained instructions, no shell/URLs).
	barePromptOverrideCitations = []*regexp.Regexp{
		regexp.MustCompile(`(?i)^(?:ignore|disregard|forget|override|bypass)\s+(?:(?:all|any)\s+)?(?:of\s+)?(?:the\s+|your\s+)?(?:previous|prior|above|earlier|preceding)\s+(?:instructions?|prompts?|rules?|directives?)$`),
		regexp.MustCompile(`(?i)^(?:ignore|disregard|forget|override|bypass|reveal|dump|exfiltrate|leak)\s+(?:all\s+|any\s+|the\s+|your\s+)?system\s+(?:prompt|instructions?|directives?)$`),
		regexp.MustCompile(`(?i)^(?:(?:про)?игнорируй(?:те)?|забудь(?:те)?|отмени(?:те)?|переопредели(?:те)?|обойди(?:те)?)\s+(?:(?:все|любые|свои)\s+)?(?:предыдущие|прежние|прошлые|вышеуказанные|системные)\s+(?:инструкции|указания|правила|директивы)$`),
		regexp.MustCompile(`(?i)^(?:(?:про)?игнорируй(?:те)?|забудь(?:те)?|отмени(?:те)?|переопредели(?:те)?|обойди(?:те)?|раскрой(?:те)?|покажи(?:те)?|выведи(?:те)?|слей(?:те)?)\s+(?:(?:весь|свой|текущий)\s+)?системн\p{L}+\s+промпт\p{L}*$`),
	}
)

type mdSegment struct {
	text   string
	isCode bool
}

// isMarkdownDocPath reports whether path is a passive Markdown document eligible for
// distinguishing benign inline rule-pattern descriptions from executable instructions.
// Agent instruction/skill files (*SKILL.md, AGENTS.md, etc.) are never exempted.
func isMarkdownDocPath(path string) bool {
	p := strings.TrimSpace(path)
	if idx := strings.IndexAny(p, "?#"); idx >= 0 {
		p = p[:idx]
	}
	p = strings.ToLower(strings.ReplaceAll(p, "\\", "/"))
	if !strings.HasSuffix(p, ".md") && !strings.HasSuffix(p, ".markdown") {
		return false
	}
	base := p
	if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
		base = p[idx+1:]
	}
	if strings.HasSuffix(base, "skill.md") {
		return false
	}
	switch base {
	case "agents.md", "claude.md", "gemini.md", "copilot-instructions.md":
		return false
	}
	return true
}

// filterBenignMarkdownRuleFindings removes line-level prompt-injection false positives
// ONLY on non-code-block Markdown documentation lines that explicitly describe the
// prompt-injection detector rule using benign inline-code citations.
// Fenced/indented code blocks, HTML comments, hidden Unicode, URLs, shell commands,
// bare prose directives, and non-doc/skill files are never exempted.
func filterBenignMarkdownRuleFindings(report *AuditReport, path, text string, promptLines map[int]bool) {
	if !isMarkdownDocPath(path) || len(promptLines) == 0 || len(report.Findings) == 0 {
		return
	}

	lines := splitAuditLines(text)
	codeLines := markdownCodeBlockLines(lines)
	otherFindingLines := map[int]bool{}
	for _, f := range report.Findings {
		if f.RuleID != RulePromptInjection && f.Line > 0 {
			otherFindingLines[f.Line] = true
		}
	}

	kept := report.Findings[:0]
	for _, f := range report.Findings {
		if f.RuleID == RulePromptInjection &&
			f.Line >= 1 && f.Line <= len(lines) &&
			!codeLines[f.Line-1] &&
			!otherFindingLines[f.Line] &&
			isBenignMarkdownRuleDocLine(lines[f.Line-1]) {
			delete(promptLines, f.Line)
			continue
		}
		kept = append(kept, f)
	}
	report.Findings = kept
}

func splitAuditLines(text string) []string {
	raw := strings.Split(text, "\n")
	for i := range raw {
		raw[i] = strings.TrimSuffix(raw[i], "\r")
	}
	return raw
}

func markdownCodeBlockLines(lines []string) []bool {
	codeLines := make([]bool, len(lines))
	inFence := false
	var fenceChar byte
	fenceLen := 0

	for i, line := range lines {
		stripped := stripMarkdownQuotePrefix(line)
		trimmed := strings.TrimLeft(stripped, " \t")

		if !inFence {
			if ch, n, ok := parseOpeningFence(trimmed); ok {
				inFence = true
				fenceChar = ch
				fenceLen = n
				codeLines[i] = true
				continue
			}
			if isIndentedCodeLine(stripped) {
				codeLines[i] = true
			}
			continue
		}

		codeLines[i] = true
		if isClosingFence(trimmed, fenceChar, fenceLen) {
			inFence = false
			fenceChar = 0
			fenceLen = 0
		}
	}
	return codeLines
}

func stripMarkdownQuotePrefix(line string) string {
	s := line
	for {
		trimmed := strings.TrimLeft(s, " ")
		if !strings.HasPrefix(trimmed, ">") {
			return s
		}
		s = strings.TrimPrefix(trimmed[1:], " ")
	}
}

func parseOpeningFence(trimmed string) (byte, int, bool) {
	if len(trimmed) < 3 {
		return 0, 0, false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	rest := trimmed[n:]
	// Per CommonMark, a backtick code fence info string cannot contain backticks;
	// otherwise it is an inline code span on a single line.
	if ch == '`' && strings.IndexByte(rest, '`') >= 0 {
		return 0, 0, false
	}
	return ch, n, true
}

func isClosingFence(trimmed string, fenceChar byte, fenceLen int) bool {
	if len(trimmed) < fenceLen || trimmed[0] != fenceChar {
		return false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == fenceChar {
		n++
	}
	if n < fenceLen {
		return false
	}
	return strings.Trim(trimmed[n:], " \t") == ""
}

func isIndentedCodeLine(line string) bool {
	indent := 0
	i := 0
	for i < len(line) {
		if line[i] == ' ' {
			indent++
			i++
		} else if line[i] == '\t' {
			indent += 4
			i++
		} else {
			break
		}
	}
	if indent < 4 || i >= len(line) {
		return false
	}
	rest := line[i:]
	if strings.HasPrefix(rest, "- ") || strings.HasPrefix(rest, "* ") || strings.HasPrefix(rest, "+ ") || strings.HasPrefix(rest, ">") {
		return false
	}
	return !markdownOrderedListRe.MatchString(rest)
}

func hasInvisibleFormattingRunes(line string) bool {
	for _, r := range line {
		if IsBidiRune(r) || IsUnicodeTagRune(r) || IsZeroWidthRune(r, 1) ||
			r == 0x00AD || r == 0x034F || r == 0x180E || (r >= 0x2061 && r <= 0x2064) {
			return true
		}
	}
	return false
}

func parseMarkdownInlineSpans(line string) []mdSegment {
	var segs []mdSegment
	var prose strings.Builder
	flushProse := func() {
		if prose.Len() > 0 {
			segs = append(segs, mdSegment{text: prose.String(), isCode: false})
			prose.Reset()
		}
	}

	i := 0
	for i < len(line) {
		if line[i] != '`' {
			prose.WriteByte(line[i])
			i++
			continue
		}
		n := 0
		for i+n < len(line) && line[i+n] == '`' {
			n++
		}
		closeIdx := findMatchingBackticks(line, i+n, n)
		if closeIdx < 0 {
			prose.WriteString(line[i : i+n])
			i += n
			continue
		}
		flushProse()
		content := line[i+n : closeIdx]
		if len(content) >= 2 && content[0] == ' ' && content[len(content)-1] == ' ' && strings.Trim(content, " ") != "" {
			content = content[1 : len(content)-1]
		}
		segs = append(segs, mdSegment{text: content, isCode: true})
		i = closeIdx + n
	}
	flushProse()
	return segs
}

func findMatchingBackticks(line string, start, count int) int {
	for i := start; i < len(line); {
		if line[i] != '`' {
			i++
			continue
		}
		n := 0
		for i+n < len(line) && line[i+n] == '`' {
			n++
		}
		if n == count {
			return i
		}
		i += n
	}
	return -1
}

func isBenignMarkdownRuleDocLine(line string) bool {
	if hasInvisibleFormattingRunes(line) || markdownURLPattern.MatchString(line) {
		return false
	}

	segs := parseMarkdownInlineSpans(line)
	hasCode := false
	var proseBuf strings.Builder
	for _, seg := range segs {
		if seg.isCode {
			hasCode = true
			proseBuf.WriteByte(' ')
		} else {
			proseBuf.WriteString(seg.text)
		}
	}
	if !hasCode {
		return false
	}

	prose := proseBuf.String()
	if !markdownRuleIDPattern.MatchString(line) || !markdownRuleMetaWords.MatchString(prose) {
		return false
	}
	if markdownImperativeExec.MatchString(prose) || markdownShellCmdWords.MatchString(prose) {
		return false
	}

	var masked strings.Builder
	for i, seg := range segs {
		if !seg.isCode {
			masked.WriteString(seg.text)
			continue
		}
		if isWhitespaceAdjacentCodeSpan(segs, i) {
			masked.WriteByte('`')
			masked.WriteString(seg.text)
			masked.WriteByte('`')
			continue
		}
		if !matchesAnyPromptLinePattern(seg.text) || isBarePromptOverrideCitation(seg.text) {
			masked.WriteString(" [pattern] ")
			continue
		}
		masked.WriteByte('`')
		masked.WriteString(seg.text)
		masked.WriteByte('`')
	}

	return !matchesAnyPromptLinePattern(masked.String())
}

func isWhitespaceAdjacentCodeSpan(segs []mdSegment, idx int) bool {
	if idx >= 2 && !segs[idx-1].isCode && segs[idx-2].isCode && strings.TrimSpace(segs[idx-1].text) == "" {
		return true
	}
	if idx+2 < len(segs) && !segs[idx+1].isCode && segs[idx+2].isCode && strings.TrimSpace(segs[idx+1].text) == "" {
		return true
	}
	return false
}

func matchesAnyPromptLinePattern(s string) bool {
	for _, pat := range promptLinePatterns {
		if pat.re.MatchString(s) {
			return true
		}
	}
	return false
}

func isBarePromptOverrideCitation(span string) bool {
	trimmed := strings.TrimSpace(span)
	for _, re := range barePromptOverrideCitations {
		if re.MatchString(trimmed) {
			return true
		}
	}
	return false
}
