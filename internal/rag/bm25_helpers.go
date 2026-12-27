package rag

import (
	"bytes"
	"sort"
	"strings"
	"unicode"

	"github.com/kljensen/snowball"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	"go.abhg.dev/goldmark/frontmatter"
)

var (
	attrBM25FenceOpen   = []byte("bm25_fence_open")
	attrBM25FenceClose  = []byte("bm25_fence_close")
	attrBM25HeadingLine = []byte("bm25_heading_line")

	bm25MarkdownParser = func() parser.Parser {
		p := goldmark.DefaultParser()
		p.AddOptions(parser.WithBlockParsers(
			util.Prioritized(bm25TrackedBlockParser{
				BlockParser: parser.NewATXHeadingParser(),
				openAttr:    attrBM25HeadingLine,
			}, 599),
			util.Prioritized(bm25TrackedBlockParser{
				BlockParser: parser.NewFencedCodeBlockParser(),
				openAttr:    attrBM25FenceOpen,
				closeAttr:   attrBM25FenceClose,
			}, 699),
		))
		return p
	}()
)

type bm25TrackedBlockParser struct {
	parser.BlockParser
	openAttr  []byte
	closeAttr []byte
}

func (p bm25TrackedBlockParser) Open(parent ast.Node, r text.Reader, pc parser.Context) (ast.Node, parser.State) {
	line, _ := r.Position()
	node, state := p.BlockParser.Open(parent, r, pc)
	if node != nil {
		node.SetAttribute(p.openAttr, line)
	}
	return node, state
}

func (p bm25TrackedBlockParser) Continue(node ast.Node, r text.Reader, pc parser.Context) parser.State {
	line, _ := r.Position()
	state := p.BlockParser.Continue(node, r, pc)
	if p.closeAttr != nil && state == parser.Close {
		node.SetAttribute(p.closeAttr, line)
	}
	return state
}

type bm25MarkdownMask struct {
	codeLines    []bool
	headingLines []bool
	firstH1      string
}

// FoldCyrillicYo lowercases s and folds Cyrillic 'ё'/'Ё' (both NFC and NFD) to 'е'.
func FoldCyrillicYo(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	var prevFolded rune
	for _, r := range s {
		if r == '\u0308' && prevFolded == 'е' {
			prevFolded = 0
			continue
		}
		lr := unicode.ToLower(r)
		if lr == 'ё' {
			lr = 'е'
		}
		b.WriteRune(lr)
		prevFolded = lr
	}
	return b.String()
}

// tokenizeNormalized splits UTF-8 text (Latin, Cyrillic, digits) into normalized lowercase tokens
// (with Cyrillic 'ё'/'Ё' in NFC and NFD forms folded to 'е') without Snowball stemming.
func tokenizeNormalized(text string) []string {
	var tokens []string
	var buf strings.Builder
	var prevFolded rune
	flush := func() {
		if buf.Len() == 0 {
			return
		}
		tokens = append(tokens, buf.String())
		buf.Reset()
		prevFolded = 0
	}
	for _, r := range text {
		if r == '\u0308' && prevFolded == 'е' {
			prevFolded = 0
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			lr := unicode.ToLower(r)
			if lr == 'ё' {
				lr = 'е'
			}
			buf.WriteRune(lr)
			prevFolded = lr
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

// tokenizeBM25 splits UTF-8 text (Latin, Cyrillic, digits) into normalized and Snowball-stemmed tokens.
func tokenizeBM25(text string) []string {
	tokens := tokenizeNormalized(text)
	for i, tok := range tokens {
		tokens[i] = stemToken(tok)
	}
	return tokens
}

// stemToken folds an indexed token to the same stem used at query time.
// Digits stay unchanged. Cyrillic uses the Russian Snowball stemmer, Latin the English one.
func stemToken(token string) string {
	lang := ""
	for _, r := range token {
		switch {
		case unicode.Is(unicode.Cyrillic, r):
			lang = "russian"
		case unicode.Is(unicode.Latin, r) && lang == "":
			lang = "english"
		}
	}
	if lang == "" {
		return token
	}
	stemmed, err := snowball.Stem(token, lang, true)
	if err != nil || stemmed == "" {
		return token
	}
	return stemmed
}

func splitBM25Lines(body string) []string {
	clean := strings.TrimPrefix(body, "\ufeff")
	clean = strings.ReplaceAll(clean, "\r\n", "\n")
	clean = strings.ReplaceAll(clean, "\r", "\n")
	return strings.Split(clean, "\n")
}

func bm25LineIndexAtOffset(starts []int, offset int) int {
	idx := sort.Search(len(starts), func(i int) bool { return starts[i] > offset }) - 1
	return min(max(idx, 0), len(starts)-1)
}

func scanBM25Markdown(lines []string) bm25MarkdownMask {
	n := len(lines)
	mask := bm25MarkdownMask{
		codeLines:    make([]bool, n),
		headingLines: make([]bool, n),
	}
	if n == 0 {
		return mask
	}
	starts := make([]int, n)
	var buf strings.Builder
	for i, line := range lines {
		starts[i] = buf.Len()
		buf.WriteString(line)
		if i+1 < n {
			buf.WriteByte('\n')
		}
	}
	src := []byte(buf.String())
	root := bm25MarkdownParser.Parse(text.NewReader(src))

	_ = ast.Walk(root, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || node == root {
			return ast.WalkContinue, nil
		}
		switch item := node.(type) {
		case *ast.FencedCodeBlock:
			markBM25FencedCodeBlock(root, item, starts, mask.codeLines)
			return ast.WalkSkipChildren, nil
		case *ast.CodeBlock:
			for i := 0; i < item.Lines().Len(); i++ {
				idx := bm25LineIndexAtOffset(starts, item.Lines().At(i).Start)
				mask.codeLines[idx] = true
			}
			return ast.WalkSkipChildren, nil
		case *ast.Heading:
			if v, ok := item.Attribute(attrBM25HeadingLine); ok {
				if lineIdx, valid := v.(int); valid && lineIdx >= 0 && lineIdx < n {
					mask.headingLines[lineIdx] = true
				}
				if item.Level == 1 && item.Parent() == root && mask.firstH1 == "" {
					mask.firstH1 = extractBM25HeadingText(src, item)
				}
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return mask
}

func markBM25FencedCodeBlock(root ast.Node, node *ast.FencedCodeBlock, starts []int, codeLines []bool) {
	openVal, ok := node.Attribute(attrBM25FenceOpen)
	if !ok {
		for i := 0; i < node.Lines().Len(); i++ {
			codeLines[bm25LineIndexAtOffset(starts, node.Lines().At(i).Start)] = true
		}
		return
	}
	openLine := openVal.(int)
	endLine := openLine
	if closeVal, closed := node.Attribute(attrBM25FenceClose); closed {
		endLine = closeVal.(int)
	} else if node.Parent() == root {
		endLine = len(codeLines) - 1
	} else if segs := node.Lines(); segs.Len() > 0 {
		endLine = max(endLine, bm25LineIndexAtOffset(starts, segs.At(segs.Len()-1).Start))
	}
	for i := max(openLine, 0); i <= min(endLine, len(codeLines)-1); i++ {
		codeLines[i] = true
	}
}

func extractBM25HeadingText(src []byte, h *ast.Heading) string {
	var parts []string
	for i := 0; i < h.Lines().Len(); i++ {
		seg := h.Lines().At(i)
		if s := strings.TrimSpace(string(seg.Value(src))); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " ")
}

func extractDocumentTitle(path, body string) string {
	lines := splitBM25Lines(body)
	if fmEnd := frontmatterEnd(lines); fmEnd >= 0 {
		lines = lines[fmEnd+1:]
	}
	if mask := scanBM25Markdown(lines); mask.firstH1 != "" {
		return mask.firstH1
	}
	return path
}

var bm25FrontmatterParser = func() parser.Parser {
	p := goldmark.DefaultParser()
	p.AddOptions(parser.WithBlockParsers(util.Prioritized(
		closedFrontmatterParser{BlockParser: &frontmatter.Parser{
			Formats: []frontmatter.Format{
				{Name: "YAML", Delim: '-', Unmarshal: func(raw []byte, dst any) error { *dst.(*[]byte) = raw; return nil }},
				{Name: "TOML", Delim: '+', Unmarshal: func(raw []byte, dst any) error { *dst.(*[]byte) = raw; return nil }},
			},
		}}, 0,
	)))
	return p
}()

func frontmatterEnd(lines []string) int {
	if len(lines) < 2 {
		return -1
	}
	src := []byte(strings.Join(lines, "\n"))
	if !hasClosedFrontmatter(src) {
		return -1
	}
	pc := parser.NewContext()
	bm25FrontmatterParser.Parse(text.NewReader(src), parser.WithContext(pc))
	fm := frontmatter.Get(pc)
	var raw []byte
	if fm == nil || fm.Decode(&raw) != nil {
		return -1
	}
	end := 1 + bytes.Count(raw, []byte("\n"))
	if end >= len(lines) {
		return -1
	}
	return end
}

func isMarkdownHeading(line string) bool {
	trimmed := strings.TrimLeft(line, "#")
	hashes := len(line) - len(trimmed)
	return hashes >= 1 && hashes <= 6 && (trimmed == "" || strings.HasPrefix(trimmed, " ") || strings.HasPrefix(trimmed, "\t"))
}

func stripMarkdownHeading(line string) string {
	return strings.TrimSpace(strings.TrimLeft(line, "#"))
}

func isTierNoiseLine(line string) bool {
	return line == "" || line == "---" || line == "***" || line == "==="
}

func isSnippetNoiseLine(line string) bool {
	if isTierNoiseLine(line) {
		return true
	}
	return strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~")
}

func isSubstantiveSnippetLine(idx int, line string, fmEnd int) bool {
	if fmEnd >= 0 && idx <= fmEnd {
		return false
	}
	return !isSnippetNoiseLine(line) && !isMarkdownHeading(line)
}

func countSnippetTermHits(line string, terms []string) int {
	lineTokens := tokenizeBM25(line)
	if len(lineTokens) == 0 {
		return 0
	}
	present := make(map[string]struct{}, len(lineTokens))
	for _, tok := range lineTokens {
		present[tok] = struct{}{}
	}
	hits := 0
	for _, term := range terms {
		if _, ok := present[term]; ok {
			hits++
		}
	}
	return hits
}

func findAdjacentContentLine(lines []string, headingIdx, fmEnd int) string {
	for j := headingIdx + 1; j < len(lines); j++ {
		if s := strings.TrimSpace(lines[j]); isSubstantiveSnippetLine(j, s, fmEnd) {
			return s
		}
	}
	for j := headingIdx - 1; j >= 0; j-- {
		if s := strings.TrimSpace(lines[j]); isSubstantiveSnippetLine(j, s, fmEnd) {
			return s
		}
	}
	return ""
}

func extractBM25Snippet(body string, terms []string) string {
	lines := splitBM25Lines(body)
	fmEnd := frontmatterEnd(lines)

	bestContentLine, bestContentScore := "", 0
	bestHeadingLine, bestHeadingIdx, bestHeadingScore := "", -1, 0
	bestMetaLine, bestMetaScore := "", 0

	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if isSnippetNoiseLine(line) {
			continue
		}
		hits := countSnippetTermHits(line, terms)
		if hits == 0 {
			continue
		}
		switch {
		case isSubstantiveSnippetLine(i, line, fmEnd):
			if hits > bestContentScore {
				bestContentScore = hits
				bestContentLine = line
			}
		case isMarkdownHeading(line):
			if hits > bestHeadingScore {
				bestHeadingScore = hits
				bestHeadingIdx = i
				bestHeadingLine = line
			}
		default:
			if hits > bestMetaScore {
				bestMetaScore = hits
				bestMetaLine = line
			}
		}
	}

	var bestLine string
	switch {
	case bestContentScore > 0:
		bestLine = bestContentLine
	case bestHeadingScore > 0:
		if ctxLine := findAdjacentContentLine(lines, bestHeadingIdx, fmEnd); ctxLine != "" {
			if headingText := stripMarkdownHeading(bestHeadingLine); headingText != "" {
				bestLine = headingText + " — " + ctxLine
			} else {
				bestLine = ctxLine
			}
		} else {
			bestLine = bestHeadingLine
		}
	default:
		bestLine = fallbackSnippetLine(lines, fmEnd, bestMetaLine, bestMetaScore)
	}

	bestLine = strings.Join(strings.Fields(bestLine), " ")
	return truncateBM25Runes(bestLine, bm25SnippetRunes)
}

func fallbackSnippetLine(lines []string, fmEnd int, bestMetaLine string, bestMetaScore int) string {
	for i, raw := range lines {
		if s := strings.TrimSpace(raw); isSubstantiveSnippetLine(i, s, fmEnd) {
			return s
		}
	}
	if bestMetaScore > 0 {
		return bestMetaLine
	}
	for _, raw := range lines {
		if s := strings.TrimSpace(raw); !isSnippetNoiseLine(s) {
			return s
		}
	}
	return ""
}

func truncateBM25Runes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes-1]) + "…"
}

func extractBM25Tiers(title, body string) (abstract, overview string) {
	lines := splitBM25Lines(body)
	if fmEnd := frontmatterEnd(lines); fmEnd >= 0 {
		lines = lines[fmEnd+1:]
	}
	mask := scanBM25Markdown(lines)

	first := ""
	var out []string
	sectionBody := 0
	for i, raw := range lines {
		if mask.codeLines[i] {
			continue
		}
		line := strings.TrimSpace(raw)
		if isTierNoiseLine(line) {
			continue
		}
		if mask.headingLines[i] {
			out = append(out, line)
			sectionBody = 0
			continue
		}
		collapsed := strings.Join(strings.Fields(line), " ")
		if first == "" {
			first = collapsed
		}
		if sectionBody < 2 {
			out = append(out, collapsed)
			sectionBody++
		}
	}

	t := strings.TrimSpace(title)
	switch {
	case first == "":
		abstract = truncateBM25Runes(t, bm25AbstractMaxRunes)
	case t != "" && !strings.HasPrefix(FoldCyrillicYo(first), FoldCyrillicYo(t)):
		abstract = truncateBM25Runes(t+" — "+first, bm25AbstractMaxRunes)
	default:
		abstract = truncateBM25Runes(first, bm25AbstractMaxRunes)
	}
	if len(out) == 0 {
		return abstract, truncateBM25Runes(t, bm25OverviewMaxRunes)
	}
	return abstract, truncateBM25Runes(strings.Join(out, "\n"), bm25OverviewMaxRunes)
}

func normalizeFallbackScope(scope string) string {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return "vernier://resources/local/"
	}
	return strings.TrimRight(scope, "/") + "/"
}

func defaultDocumentURI(path string) string {
	return "vernier://resources/local/" + strings.TrimPrefix(path, "/")
}
