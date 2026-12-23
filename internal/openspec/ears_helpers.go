package openspec

import (
	"strings"
	"unicode"
)

type backtickRun struct {
	start int
	end   int
	size  int
}

type codeSpan struct {
	openStart  int
	openEnd    int
	closeStart int
	closeEnd   int
}

type indexedLine struct {
	lineNo int
	text   string
}

type lineBlock struct {
	lines []indexedLine
}

func (b *lineBlock) add(lineNo int, text string) {
	b.lines = append(b.lines, indexedLine{lineNo: lineNo, text: text})
}

func (b *lineBlock) empty() bool {
	return len(b.lines) == 0
}

func (b *lineBlock) reset() {
	b.lines = nil
}

func (b *lineBlock) firstLine() int {
	if len(b.lines) == 0 {
		return 0
	}
	return b.lines[0].lineNo
}

func (b *lineBlock) joined() string {
	if len(b.lines) == 0 {
		return ""
	}
	if len(b.lines) == 1 {
		return b.lines[0].text
	}
	var sb strings.Builder
	for i, l := range b.lines {
		if i > 0 {
			sb.WriteByte(' ')
		}
		sb.WriteString(l.text)
	}
	return sb.String()
}

func (b *lineBlock) lineAtOffset(offset int) int {
	if len(b.lines) == 0 {
		return 0
	}
	pos := 0
	for i, l := range b.lines {
		if i > 0 {
			pos++
		}
		end := pos + len(l.text)
		if offset < end {
			return l.lineNo
		}
		pos = end
	}
	return b.lines[len(b.lines)-1].lineNo
}

// findInlineCodeSpans parses CommonMark inline code spans in O(n) time,
// matching opening backtick runs only with closing runs of identical length.
func findInlineCodeSpans(s string) []codeSpan {
	if !strings.ContainsRune(s, '`') {
		return nil
	}
	var runs []backtickRun
	bySize := make(map[int][]int)
	for i := 0; i < len(s); {
		if s[i] != '`' {
			i++
			continue
		}
		start := i
		for i < len(s) && s[i] == '`' {
			i++
		}
		idx := len(runs)
		size := i - start
		runs = append(runs, backtickRun{start: start, end: i, size: size})
		bySize[size] = append(bySize[size], idx)
	}
	if len(runs) < 2 {
		return nil
	}

	cursors := make(map[int]int, len(bySize))
	var spans []codeSpan
	for i := 0; i < len(runs); {
		size := runs[i].size
		list := bySize[size]
		c := cursors[size]
		for c < len(list) && list[c] <= i {
			c++
		}
		cursors[size] = c
		if c < len(list) {
			j := list[c]
			spans = append(spans, codeSpan{
				openStart:  runs[i].start,
				openEnd:    runs[i].end,
				closeStart: runs[j].start,
				closeEnd:   runs[j].end,
			})
			cursors[size] = c + 1
			i = j + 1
			continue
		}
		i++
	}
	return spans
}

// stripInlineCode masks CommonMark inline code spans with ASCII spaces,
// preserving byte length and byte offsets for non-code text.
func stripInlineCode(s string) string {
	spans := findInlineCodeSpans(s)
	if len(spans) == 0 {
		return s
	}
	buf := []byte(s)
	for _, sp := range spans {
		for i := sp.openStart; i < sp.closeEnd; i++ {
			buf[i] = ' '
		}
	}
	return string(buf)
}

// unwrapInlineCode replaces only the backtick delimiters of inline code spans
// with ASCII spaces so measurable thresholds written as inline code remain visible.
func unwrapInlineCode(s string) string {
	spans := findInlineCodeSpans(s)
	if len(spans) == 0 {
		return s
	}
	buf := []byte(s)
	for _, sp := range spans {
		for i := sp.openStart; i < sp.openEnd; i++ {
			buf[i] = ' '
		}
		for i := sp.closeStart; i < sp.closeEnd; i++ {
			buf[i] = ' '
		}
	}
	return string(buf)
}

func meaningfulWords(s string) []string {
	var out []string
	var cur []rune
	hasAlnum := false
	flush := func() {
		if hasAlnum {
			out = append(out, string(cur))
		}
		cur = cur[:0]
		hasAlnum = false
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur = append(cur, r)
			hasAlnum = true
		} else if r == '-' || r == '_' {
			cur = append(cur, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func countNormativeModals(body string) int {
	n := 0
	for _, word := range strings.Fields(stripInlineCode(body)) {
		trimmed := strings.Trim(word, ".,;:!?()[]\"'")
		if trimmed == "SHALL" || trimmed == "MUST" {
			n++
		}
	}
	return n
}

func hasPredicateAfterLastModal(body string) bool {
	cleaned := stripInlineCode(body)
	tokens := meaningfulWords(cleaned)
	lastModal := -1
	for i, tok := range tokens {
		if tok == "SHALL" || tok == "MUST" {
			lastModal = i
		}
	}
	if lastModal < 0 {
		return true
	}
	for _, tok := range tokens[lastModal+1:] {
		if !isRequirementSkipWord(strings.ToLower(tok)) {
			return true
		}
	}
	// Also check if an inline code token immediately follows the modal alongside other words.
	unwrapped := meaningfulWords(unwrapInlineCode(body))
	lastUnwrapped := -1
	for i, tok := range unwrapped {
		if tok == "SHALL" || tok == "MUST" {
			lastUnwrapped = i
		}
	}
	if lastUnwrapped >= 0 {
		for _, tok := range unwrapped[lastUnwrapped+1:] {
			if !isRequirementSkipWord(strings.ToLower(tok)) {
				return true
			}
		}
	}
	return false
}

func isRequirementSkipWord(lw string) bool {
	switch lw {
	case "shall", "must", "not", "the", "a", "an",
		"в", "и", "к", "о", "с", "у", "а":
		return true
	default:
		return false
	}
}

func leadingIndent(raw string) int {
	n := 0
	for _, r := range raw {
		if r == ' ' {
			n++
		} else if r == '\t' {
			n += 4
		} else {
			break
		}
	}
	return n
}

func isBulletLine(trimmed string) bool {
	return strings.HasPrefix(trimmed, "- ") ||
		strings.HasPrefix(trimmed, "* ") ||
		strings.HasPrefix(trimmed, "+ ") ||
		trimmed == "-" || trimmed == "*" || trimmed == "+"
}
