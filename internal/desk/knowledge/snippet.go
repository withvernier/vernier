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
		hits := countSnippetMatches(ln.text, terms)
		if hits == 0 {
			continue
		}
		score := hits * 10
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
	return truncateSnippetRunes(strings.Join(strings.Fields(snippet), " "), maxChunkSnippetRunes)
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
		heading := strings.HasPrefix(s, "#") && strings.Contains(s, " ")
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
	if len(terms) == 0 {
		return 0
	}
	tokens := snippetQueryTerms(line)
	hits := 0
	for _, q := range terms {
		qr := []rune(q)
		for _, tok := range tokens {
			if tok == q {
				hits++
				break
			}
			tr := []rune(tok)
			if len(qr) >= 4 && len(tr) >= 4 && string(qr[:4]) == string(tr[:4]) {
				hits++
				break
			}
		}
	}
	return hits
}

func truncateSnippetRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes-1]) + "…"
}
