package desk

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"vernier/internal/viking"
)

func restrictedSearch(err error) (SearchResponse, int) {
	res := SearchResponse{Status: viking.StatusAccessUnknown, Reason: "Доступ к источнику не подтверждён.", Hits: []viking.Hit{}}
	if errors.Is(err, viking.ErrAccessDenied) {
		res.Status = viking.StatusAccessDenied
		res.Reason = "Нет доступа к источнику."
	}
	return res, http.StatusForbidden
}

const maxChunkSnippetRunes = 320

type snippetLine struct {
	text        string
	heading     bool
	testBullet  bool
	substantive bool
}

func buildInformativeChunkSnippet(chunk viking.Chunk, query string) string {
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
			snippet = head + " — " + snippet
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

func assembleSnippetWindow(lines []snippetLine, anchor int) string {
	var parts []string
	total := 0
	add := func(text string) bool {
		clean := strings.Join(strings.Fields(text), " ")
		if clean == "" {
			return false
		}
		n := utf8.RuneCountInString(clean)
		if len(parts) > 0 && total+1+n > maxChunkSnippetRunes {
			return false
		}
		parts = append(parts, clean)
		total += n + 1
		return true
	}
	if lines[anchor].testBullet {
		for i := max(0, anchor-2); i < anchor; i++ {
			if lines[i].substantive {
				add(lines[i].text)
			}
		}
		add(lines[anchor].text)
	} else if lines[anchor].heading {
		add(strings.TrimSpace(strings.TrimLeft(lines[anchor].text, "#")))
		for i := anchor + 1; i < len(lines) && total < maxChunkSnippetRunes-40; i++ {
			if lines[i].substantive && !add(lines[i].text) {
				break
			}
		}
	} else {
		if anchor > 0 && lines[anchor-1].substantive && (utf8.RuneCountInString(lines[anchor].text) < 90 || strings.HasPrefix(strings.ToLower(lines[anchor].text), "- **then**")) {
			add(lines[anchor-1].text)
		}
		add(lines[anchor].text)
		for i := anchor + 1; i < len(lines) && total < maxChunkSnippetRunes-40; i++ {
			if lines[i].substantive && !add(lines[i].text) {
				break
			}
		}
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
