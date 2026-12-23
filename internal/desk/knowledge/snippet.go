package knowledge

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"vernier/internal/rag"
)

const maxChunkSnippetRunes = 320

type snippetLine struct {
	text        string
	heading     bool
	testBullet  bool
	substantive bool
}

func buildInformativeChunkSnippet(chunk rag.DocChunk, query string) string {
	lines := parseSnippetLines(chunk.Body)
	if len(lines) == 0 {
		return ""
	}
	terms := snippetQueryTerms(query)
	bestIdx, bestScore := -1, 0
	for i, ln := range lines {
		exact, prefix := countSnippetMatchBreakdown(ln.text, terms)
		if exact == 0 && prefix == 0 {
			continue
		}
		score := exact*20 + prefix*10
		if ln.substantive {
			score += 5
			if utf8.RuneCountInString(ln.text) >= 35 {
				score += 2
			}
		} else if ln.heading {
			score += 1
		}
		if score > bestScore {
			bestScore, bestIdx = score, i
		}
	}
	if bestIdx < 0 {
		for i, ln := range lines {
			if ln.substantive {
				bestIdx = i
				break
			}
		}
		if bestIdx < 0 {
			bestIdx = 0
		}
	}
	snippet := assembleSnippetWindow(lines, bestIdx)
	if utf8.RuneCountInString(snippet) < 60 && strings.TrimSpace(chunk.Heading) != "" {
		head := strings.TrimSpace(chunk.Heading)
		if idx := strings.LastIndex(head, " > "); idx >= 0 {
			head = strings.TrimSpace(head[idx+3:])
		}
		if head != "" && !strings.Contains(strings.ToLower(snippet), strings.ToLower(head)) {
			snippet = prependSnippetContext(head, " — ", snippet)
		}
	}
	return windowSnippetAroundMatch(strings.Join(strings.Fields(snippet), " "), terms, maxChunkSnippetRunes)
}

func isSnippetATXHeading(line string) bool {
	trimmed := strings.TrimLeft(line, "#")
	hashes := len(line) - len(trimmed)
	return hashes >= 1 && hashes <= 6 && (trimmed == "" || strings.HasPrefix(trimmed, " ") || strings.HasPrefix(trimmed, "\t"))
}

func parseSnippetLines(body string) []snippetLine {
	rawLines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	start := 0
	if len(rawLines) >= 2 && strings.TrimSpace(rawLines[0]) == "---" {
		for i := 1; i < min(len(rawLines), 40); i++ {
			if strings.TrimSpace(rawLines[i]) == "---" {
				start = i + 1
				break
			}
		}
	}
	out := make([]snippetLine, 0, len(rawLines)-start)
	for _, raw := range rawLines[start:] {
		s := strings.TrimSpace(raw)
		if s == "" || s == "---" || s == "***" || s == "===" || strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") {
			continue
		}
		heading := isSnippetATXHeading(s)
		lower := strings.ToLower(s)
		testBullet := strings.HasPrefix(lower, "- test:") || strings.HasPrefix(lower, "* test:") ||
			strings.HasPrefix(lower, "test:") || strings.HasPrefix(lower, "- **test**:") || strings.HasPrefix(lower, "- **test:**")
		out = append(out, snippetLine{text: s, heading: heading, testBullet: testBullet, substantive: !heading && !testBullet})
	}
	return out
}

// Reserve room for the matching line and any closer context already selected.
func prependSnippetContext(prefix, separator, snippet string) string {
	available := maxChunkSnippetRunes - utf8.RuneCountInString(snippet) - utf8.RuneCountInString(separator)
	if available < 2 {
		return snippet
	}
	prefix = strings.Join(strings.Fields(prefix), " ")
	return truncateSnippetRunes(prefix, available) + separator + snippet
}

func assembleSnippetWindow(lines []snippetLine, anchor int) string {
	line := lines[anchor]
	snippet := strings.Join(strings.Fields(line.text), " ")
	if line.testBullet {
		for i := anchor - 1; i >= max(0, anchor-2); i-- {
			if lines[i].heading {
				break
			}
			if lines[i].substantive {
				snippet = prependSnippetContext(lines[i].text, " ", snippet)
			}
		}
		return snippet
	}
	if line.heading {
		snippet = strings.TrimSpace(strings.TrimLeft(snippet, "#"))
	} else if anchor > 0 && lines[anchor-1].substantive && (utf8.RuneCountInString(line.text) < 90 || strings.HasPrefix(strings.ToLower(line.text), "- **then**")) {
		snippet = prependSnippetContext(lines[anchor-1].text, " ", snippet)
	}

	total := utf8.RuneCountInString(snippet)
	parts := []string{snippet}
	for i := anchor + 1; i < len(lines) && total < maxChunkSnippetRunes-40; i++ {
		if lines[i].heading {
			break
		}
		if !lines[i].substantive {
			continue
		}
		next := strings.Join(strings.Fields(lines[i].text), " ")
		total += 1 + utf8.RuneCountInString(next)
		if total > maxChunkSnippetRunes {
			break
		}
		parts = append(parts, next)
	}
	return strings.Join(parts, " ")
}

func snippetQueryTerms(s string) []string {
	var out []string
	var buf strings.Builder
	flush := func() {
		if buf.Len() == 0 {
			return
		}
		tok := buf.String()
		buf.Reset()
		if !slices.Contains(out, tok) {
			out = append(out, tok)
		}
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			lr := unicode.ToLower(r)
			if lr == 'ё' {
				lr = 'е'
			}
			buf.WriteRune(lr)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func countSnippetMatches(line string, terms []string) int {
	exact, prefix := countSnippetMatchBreakdown(line, terms)
	return exact + prefix
}

func countSnippetMatchBreakdown(line string, terms []string) (exact, prefix int) {
	if len(terms) == 0 {
		return 0, 0
	}
	tokens := snippetQueryTerms(line)
	for _, q := range terms {
		if slices.Contains(tokens, q) {
			exact++
			continue
		}
		qr := []rune(q)
		if len(qr) < 4 {
			continue
		}
		for _, tok := range tokens {
			tr := []rune(tok)
			if len(tr) >= 4 && slices.Equal(qr[:4], tr[:4]) {
				prefix++
				break
			}
		}
	}
	return exact, prefix
}

func findSnippetMatchSpan(runes []rune, terms []string) (start, end int, found bool) {
	if len(terms) == 0 || len(runes) == 0 {
		return 0, 0, false
	}
	prefixStart, prefixEnd, hasPrefix := 0, 0, false
	var buf []rune
	tokStart := -1
	checkToken := func(tokEnd int) (exactHit bool) {
		if len(buf) == 0 {
			return false
		}
		tok := string(buf)
		for _, q := range terms {
			if tok == q {
				return true
			}
			if !hasPrefix && len(buf) >= 4 {
				qr := []rune(q)
				if len(qr) >= 4 && slices.Equal(buf[:4], qr[:4]) {
					prefixStart, prefixEnd, hasPrefix = tokStart, tokEnd, true
				}
			}
		}
		return false
	}
	for i, r := range runes {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if tokStart < 0 {
				tokStart = i
			}
			lr := unicode.ToLower(r)
			if lr == 'ё' {
				lr = 'е'
			}
			buf = append(buf, lr)
			continue
		}
		if checkToken(i) {
			return tokStart, i, true
		}
		buf = buf[:0]
		tokStart = -1
	}
	if checkToken(len(runes)) {
		return tokStart, len(runes), true
	}
	return prefixStart, prefixEnd, hasPrefix
}

func windowSnippetAroundMatch(s string, terms []string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return string(runes[:1])
	}
	matchStart, matchEnd, found := findSnippetMatchSpan(runes, terms)
	if !found || matchEnd <= maxRunes-1 {
		return truncateSnippetRunes(s, maxRunes)
	}
	const contextBefore = 60
	start := max(0, matchStart-contextBefore)
	if start == 0 {
		return string(runes[:maxRunes-1]) + "…"
	}
	if len(runes)-start <= maxRunes-1 {
		start = min(matchStart, max(1, len(runes)-(maxRunes-1)))
		if len(runes)-start <= maxRunes-1 {
			return "…" + string(runes[start:])
		}
	}
	if maxRunes <= 2 {
		return "…" + string(runes[matchStart:min(len(runes), matchStart+maxRunes-1)])
	}
	end := min(len(runes), start+maxRunes-2)
	if matchEnd > end && matchStart > start {
		start = min(matchStart, max(1, matchEnd-(maxRunes-2)))
		end = min(len(runes), start+maxRunes-2)
	}
	if end >= len(runes) {
		return "…" + string(runes[start:])
	}
	return "…" + string(runes[start:end]) + "…"
}

func truncateSnippetRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return string(r[:1])
	}
	return string(r[:maxRunes-1]) + "…"
}
