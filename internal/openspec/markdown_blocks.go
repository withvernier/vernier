package openspec

import (
	"sort"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

var (
	attrFenceOpen, attrFenceClose, attrHeadingLine = []byte("fence_open"), []byte("fence_close"), []byte("heading_line")
	markdownASTParser                              = func() parser.Parser {
		p := goldmark.DefaultParser()
		p.AddOptions(parser.WithBlockParsers(
			util.Prioritized(trackedBlockParser{BlockParser: parser.NewATXHeadingParser(), openAttr: attrHeadingLine}, 599),
			util.Prioritized(trackedBlockParser{BlockParser: parser.NewFencedCodeBlockParser(), openAttr: attrFenceOpen, closeAttr: attrFenceClose}, 699),
		))
		return p
	}()
)

type (
	markdownHeadingAST struct {
		Level, Line int
		Text        string
	}
	markdownCodeSpanAST struct {
		Start, Stop int
		Text        string
	}
	markdownBlockMask struct {
		CodeLines     []bool
		UnclosedFence bool
		Headings      []markdownHeadingAST
		CodeSpans     []markdownCodeSpanAST
	}
	trackedBlockParser struct {
		parser.BlockParser
		openAttr, closeAttr []byte
	}
)

func (p trackedBlockParser) Open(parent ast.Node, r text.Reader, pc parser.Context) (ast.Node, parser.State) {
	line, _ := r.Position()
	node, state := p.BlockParser.Open(parent, r, pc)
	if node != nil {
		node.SetAttribute(p.openAttr, line)
	}
	return node, state
}

func (p trackedBlockParser) Continue(node ast.Node, r text.Reader, pc parser.Context) parser.State {
	line, _ := r.Position()
	state := p.BlockParser.Continue(node, r, pc)
	if p.closeAttr != nil && state == parser.Close {
		node.SetAttribute(p.closeAttr, line)
	}
	return state
}

func lineIndexAtOffset(starts []int, offset int) int {
	return min(max(sort.Search(len(starts), func(i int) bool { return starts[i] > offset })-1, 0), len(starts)-1)
}

// newMarkdownBlockMask parses body with the CommonMark AST parser and collects
// code-block lines, unclosed-fence state, headings, and inline code spans.
func newMarkdownBlockMask(body string) markdownBlockMask {
	norm := strings.TrimSuffix(strings.ReplaceAll(body, "\r\n", "\n"), "\r")
	starts := make([]int, 1, strings.Count(norm, "\n")+1)
	for i := 0; i < len(norm); i++ {
		if norm[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	src := []byte(norm)
	root := markdownASTParser.Parse(text.NewReader(src))
	res := markdownBlockMask{CodeLines: make([]bool, len(starts))}
	_ = ast.Walk(root, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch node := n.(type) {
		case *ast.FencedCodeBlock:
			markFencedCodeBlock(root, node, starts, &res)
			return ast.WalkSkipChildren, nil
		case *ast.CodeBlock:
			for i := 0; i < node.Lines().Len(); i++ {
				res.CodeLines[lineIndexAtOffset(starts, node.Lines().At(i).Start)] = true
			}
			return ast.WalkSkipChildren, nil
		case *ast.Heading:
			res.Headings = append(res.Headings, buildHeadingAST(src, starts, node))
		case *ast.CodeSpan:
			if sp, ok := buildCodeSpanAST(src, node); ok {
				res.CodeSpans = append(res.CodeSpans, sp)
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return res
}

func markFencedCodeBlock(root ast.Node, node *ast.FencedCodeBlock, starts []int, res *markdownBlockMask) {
	openVal, ok := node.Attribute(attrFenceOpen)
	if !ok {
		return
	}
	openLine, endLine := openVal.(int), openVal.(int)
	if closeVal, closed := node.Attribute(attrFenceClose); closed {
		endLine = closeVal.(int)
	} else {
		res.UnclosedFence = true
		if node.Parent() == root {
			endLine = len(res.CodeLines) - 1
		} else if lines := node.Lines(); lines.Len() > 0 {
			endLine = max(endLine, lineIndexAtOffset(starts, lines.At(lines.Len()-1).Start))
		}
	}
	for i := max(openLine, 0); i <= min(endLine, len(res.CodeLines)-1); i++ {
		res.CodeLines[i] = true
	}
}

func buildHeadingAST(src []byte, starts []int, h *ast.Heading) markdownHeadingAST {
	lineIdx := 0
	if v, has := h.Attribute(attrHeadingLine); has {
		lineIdx = v.(int)
	} else if h.Lines().Len() > 0 {
		lineIdx = lineIndexAtOffset(starts, h.Lines().At(0).Start)
	}
	var parts []string
	for i := 0; i < h.Lines().Len(); i++ {
		seg := h.Lines().At(i)
		if s := strings.TrimSpace(string(seg.Value(src))); s != "" {
			parts = append(parts, s)
		}
	}
	return markdownHeadingAST{Level: h.Level, Line: lineIdx, Text: strings.Join(parts, " ")}
}

func buildCodeSpanAST(src []byte, cs *ast.CodeSpan) (markdownCodeSpanAST, bool) {
	first, ok1 := cs.FirstChild().(*ast.Text)
	last, ok2 := cs.LastChild().(*ast.Text)
	if !ok1 || !ok2 {
		return markdownCodeSpanAST{}, false
	}
	start := first.Segment.Start
	if start > 0 && src[start-1] != '`' {
		start--
	}
	openStart := start
	for ; openStart > 0 && src[openStart-1] == '`'; openStart-- {
	}
	ticks := start - openStart
	for i := last.Segment.Stop; ticks > 0 && i < len(src); {
		j := i
		for ; j < len(src) && src[j] == '`'; j++ {
		}
		if j-i == ticks {
			var txt strings.Builder
			for c := cs.FirstChild(); c != nil; c = c.NextSibling() {
				if t, ok := c.(*ast.Text); ok {
					txt.Write(t.Segment.Value(src))
				}
			}
			return markdownCodeSpanAST{Start: openStart, Stop: j, Text: txt.String()}, true
		}
		i = max(j, i+1)
	}
	return markdownCodeSpanAST{}, false
}

func scanCodeBlockLinesAST(body string) []bool { return newMarkdownBlockMask(body).CodeLines }
func extractMarkdownHeadingsAST(body string) []markdownHeadingAST {
	return newMarkdownBlockMask(body).Headings
}

func extractMarkdownCodeSpansAST(body string) []markdownCodeSpanAST {
	if !strings.ContainsRune(body, '`') {
		return nil
	}
	return newMarkdownBlockMask(body).CodeSpans
}

// markdownBlockScanner tracks fenced and indented Markdown code blocks line by line.
type markdownBlockScanner struct {
	inFence, inIndented, inParagraph bool
	fenceCh                          byte
	fenceLen                         int
}

// step advances the scanner by one raw line and reports whether the line belongs
// to a fenced or indented code block.
func (s *markdownBlockScanner) step(rawLine string) bool {
	line := strings.TrimSuffix(rawLine, "\r")
	indent, trimmed := leadingIndentColumns(line), strings.TrimSpace(line)
	if s.inFence {
		if indent <= 3 && isFenceClose(trimmed, s.fenceCh, s.fenceLen) {
			s.inFence, s.fenceCh, s.fenceLen, s.inParagraph = false, 0, 0, false
		}
		return true
	}
	if trimmed == "" {
		s.inIndented, s.inParagraph = false, false
		return false
	}
	if s.inIndented && indent >= 4 {
		return true
	}
	if s.inIndented = !s.inParagraph && indent >= 4; s.inIndented {
		return true
	}
	if indent <= 3 {
		if ch, n, ok := parseFenceOpen(trimmed); ok {
			s.inFence, s.fenceCh, s.fenceLen, s.inParagraph = true, ch, n, false
			return true
		}
	}
	s.inParagraph = !(indent <= 3 && isATXHeading(trimmed))
	return false
}

func leadingIndentColumns(line string) int {
	cols := 0
	for i := 0; i < len(line); i++ {
		if line[i] == ' ' {
			cols++
		} else if line[i] == '\t' {
			cols += 4 - (cols % 4)
		} else {
			return cols
		}
	}
	return cols
}

func countPrefixByte(s string, ch byte) int {
	n := 0
	for ; n < len(s) && s[n] == ch; n++ {
	}
	return n
}

func firstBlockIs[T ast.Node](line string) bool {
	_, ok := markdownASTParser.Parse(text.NewReader([]byte(line + "\n"))).FirstChild().(T)
	return ok
}

func isATXHeading(trimmed string) bool {
	return trimmed != "" && trimmed[0] == '#' && firstBlockIs[*ast.Heading](trimmed)
}

func parseFenceOpen(trimmed string) (byte, int, bool) {
	if len(trimmed) < 3 || (trimmed[0] != '`' && trimmed[0] != '~') || !firstBlockIs[*ast.FencedCodeBlock](trimmed) {
		return 0, 0, false
	}
	return trimmed[0], countPrefixByte(trimmed, trimmed[0]), true
}

func isFenceClose(trimmed string, openCh byte, openLen int) bool {
	n := countPrefixByte(trimmed, openCh)
	return openLen > 0 && n >= openLen && strings.TrimSpace(trimmed[n:]) == ""
}

// parseRequirementHeading parses a level-3 requirement heading using one shared grammar
// across requirement validation and baseline spec merging.
func parseRequirementHeading(trimmed string) (string, bool) {
	rest, ok := strings.CutPrefix(trimmed, "### Requirement:")
	return strings.TrimSpace(rest), ok
}

// stripMarkdownInlineCode replaces CommonMark inline code spans with spaces so
// literal code content is not inspected as prose.
func stripMarkdownInlineCode(s string) string {
	if !strings.ContainsRune(s, '`') {
		return s
	}
	norm := strings.TrimSuffix(strings.ReplaceAll(s, "\r\n", "\n"), "\r")
	spans := extractMarkdownCodeSpansAST("p " + norm)
	if len(spans) == 0 {
		return s
	}
	var b strings.Builder
	pos := 0
	for _, sp := range spans {
		if start, stop := sp.Start-2, sp.Stop-2; start >= pos && stop <= len(norm) {
			b.WriteString(norm[pos:start])
			b.WriteByte(' ')
			pos = stop
		}
	}
	return b.String() + norm[pos:]
}
