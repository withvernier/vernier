package openspec

import "strings"

// markdownBlockScanner tracks fenced and indented Markdown code blocks line by line.
type markdownBlockScanner struct {
	inFence     bool
	fenceCh     byte
	fenceLen    int
	inIndented  bool
	inParagraph bool
}

// step advances the scanner by one raw line and reports whether the line belongs
// to a fenced or indented code block.
func (s *markdownBlockScanner) step(rawLine string) bool {
	line := strings.TrimSuffix(rawLine, "\r")
	indent := leadingIndentColumns(line)
	trimmed := strings.TrimSpace(line)

	if s.inFence {
		if indent <= 3 && isFenceClose(trimmed, s.fenceCh, s.fenceLen) {
			s.inFence = false
			s.fenceCh = 0
			s.fenceLen = 0
			s.inParagraph = false
		}
		return true
	}

	if trimmed == "" {
		s.inIndented = false
		s.inParagraph = false
		return false
	}

	if s.inIndented {
		if indent >= 4 {
			return true
		}
		s.inIndented = false
	}

	if !s.inParagraph && indent >= 4 {
		s.inIndented = true
		return true
	}

	if indent <= 3 {
		if ch, n, ok := parseFenceOpen(trimmed); ok {
			s.inFence = true
			s.fenceCh = ch
			s.fenceLen = n
			s.inParagraph = false
			return true
		}
	}

	s.inParagraph = !(indent <= 3 && isATXHeading(trimmed))
	return false
}

func leadingIndentColumns(line string) int {
	cols := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			cols++
		case '\t':
			cols += 4 - (cols % 4)
		default:
			return cols
		}
	}
	return cols
}

func isATXHeading(trimmed string) bool {
	if trimmed == "" || trimmed[0] != '#' {
		return false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == '#' {
		n++
	}
	if n > 6 {
		return false
	}
	return n == len(trimmed) || trimmed[n] == ' ' || trimmed[n] == '\t'
}

func parseFenceOpen(trimmed string) (byte, int, bool) {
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
	if ch == '`' && strings.ContainsRune(trimmed[n:], '`') {
		return 0, 0, false
	}
	return ch, n, true
}

func isFenceClose(trimmed string, openCh byte, openLen int) bool {
	if len(trimmed) < openLen || trimmed[0] != openCh {
		return false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == openCh {
		n++
	}
	if n < openLen {
		return false
	}
	return strings.TrimSpace(trimmed[n:]) == ""
}

// parseRequirementHeading parses a level-3 requirement heading using one shared grammar
// across requirement validation and baseline spec merging.
func parseRequirementHeading(trimmed string) (string, bool) {
	rest, ok := strings.CutPrefix(trimmed, "### Requirement:")
	if !ok {
		return "", false
	}
	return strings.TrimSpace(rest), true
}

// stripMarkdownInlineCode replaces CommonMark inline code spans (matching backtick runs)
// with spaces so literal code content is not inspected as prose.
func stripMarkdownInlineCode(s string) string {
	if !strings.ContainsRune(s, '`') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != '`' {
			b.WriteByte(s[i])
			i++
			continue
		}
		n := 0
		for i+n < len(s) && s[i+n] == '`' {
			n++
		}
		closeIdx := findClosingBackticks(s, i+n, n)
		if closeIdx < 0 {
			b.WriteString(s[i : i+n])
			i += n
			continue
		}
		b.WriteByte(' ')
		i = closeIdx + n
	}
	return b.String()
}

func findClosingBackticks(s string, start, want int) int {
	for i := start; i < len(s); {
		if s[i] != '`' {
			i++
			continue
		}
		n := 0
		for i+n < len(s) && s[i+n] == '`' {
			n++
		}
		if n == want {
			return i
		}
		i += n
	}
	return -1
}
