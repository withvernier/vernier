package rag

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

const (
	// DefaultTargetRunes is the soft rune limit per emitted chunk.
	DefaultTargetRunes = 1800
	// DefaultOverlapRunes is the trailing overlap between adjacent split prose chunks.
	DefaultOverlapRunes = 150
)

// ChunkOptions configures structure-aware Markdown chunking.
type ChunkOptions struct {
	SourceKey      string
	AuthorityLabel string
	RelPath        string
	TargetRunes    int
	OverlapRunes   int
}

// Chunk is one indexable unit produced from a Markdown document.
type Chunk struct {
	Index       int    `json:"index"`
	SectionPath string `json:"section_path"`
	Heading     string `json:"heading"`
	Content     string `json:"content"`
	EmbedText   string `json:"embed_text"`
	ByteOffset  int    `json:"byte_offset"`
	ByteLen     int    `json:"byte_len"`
	RuneCount   int    `json:"rune_count"`
}

// ContextualPrefix formats the zero-cost embedding prefix for a chunk.
func ContextualPrefix(sourceKey, authorityLabel, relPath, sectionPath string) string {
	return fmt.Sprintf("[source: %s | authority: %s | file: %s | section: %s]\n",
		sourceKey, authorityLabel, relPath, sectionPath)
}

type headingHit struct {
	level       int
	heading     string
	sectionPath string
	offset      int
}

func parseATXHeading(line string) (int, string, bool) {
	if leadingIndent(line) >= 4 {
		return 0, "", false
	}
	t := strings.TrimSpace(line)
	level := 0
	for level < len(t) && t[level] == '#' {
		level++
	}
	if level == 0 || level > 6 {
		return 0, "", false
	}
	if level < len(t) && t[level] != ' ' && t[level] != '\t' {
		return 0, "", false
	}
	h := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(t[level:]), "# "))
	return level, h, true
}

func joinHeadingStack(stack []string) string {
	var parts []string
	for _, s := range stack {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " > ")
}

var (
	attrATXHeadingLine = []byte("atx_heading_line")
	headingASTParser   = func() parser.Parser {
		p := goldmark.DefaultParser()
		p.AddOptions(parser.WithBlockParsers(
			util.Prioritized(trackedATXHeadingParser{BlockParser: parser.NewATXHeadingParser()}, 599),
		))
		return p
	}()
)

type trackedATXHeadingParser struct {
	parser.BlockParser
}

func (p trackedATXHeadingParser) Open(parent ast.Node, r text.Reader, pc parser.Context) (ast.Node, parser.State) {
	line, _ := r.Position()
	node, state := p.BlockParser.Open(parent, r, pc)
	if node != nil {
		node.SetAttribute(attrATXHeadingLine, line)
	}
	return node, state
}

func prepareMarkdownForAST(md string) ([]byte, []int) {
	src := make([]byte, 0, len(md))
	starts := make([]int, 1, strings.Count(md, "\n")+strings.Count(md, "\r")+1)
	i := 0
	if strings.HasPrefix(md, "\ufeff") {
		i = len("\ufeff")
	}
	for i < len(md) {
		b := md[i]
		if b == '\r' || b == '\n' {
			src = append(src, '\n')
			if b == '\r' && i+1 < len(md) && md[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
			starts = append(starts, i)
			continue
		}
		src = append(src, b)
		i++
	}
	return src, starts
}

func extractHeadingText(src []byte, h *ast.Heading) string {
	var parts []string
	for i := 0; i < h.Lines().Len(); i++ {
		seg := h.Lines().At(i)
		if s := strings.TrimSpace(string(seg.Value(src))); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " ")
}

func scanHeadings(md string) []headingHit {
	if md == "" {
		return nil
	}
	src, lineStarts := prepareMarkdownForAST(md)
	root := headingASTParser.Parse(text.NewReader(src))

	var hits []headingHit
	var stack [6]string
	_ = ast.Walk(root, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || n == root {
			return ast.WalkContinue, nil
		}
		h, ok := n.(*ast.Heading)
		if !ok || h.Level < 1 || h.Level > 6 {
			return ast.WalkSkipChildren, nil
		}
		lineVal, isATX := h.Attribute(attrATXHeadingLine)
		lineIdx, ok := lineVal.(int)
		if !isATX || !ok || lineIdx < 0 || lineIdx >= len(lineStarts) {
			return ast.WalkSkipChildren, nil
		}
		textVal := extractHeadingText(src, h)
		stack[h.Level-1] = textVal
		clear(stack[h.Level:])
		if textVal != "" {
			hits = append(hits, headingHit{h.Level, textVal, joinHeadingStack(stack[:h.Level]), lineStarts[lineIdx]})
		}
		return ast.WalkSkipChildren, nil
	})
	return hits
}

// BuildSectionsAndTOC parses CommonMark ATX headings (H1..H6) via AST outside
// code blocks and HTML comments, returning contiguous sections and a full
// hierarchical TOC with exact byte spans.
func BuildSectionsAndTOC(markdown string) ([]Section, []TOCEntry) {
	if markdown == "" {
		return nil, nil
	}
	hits, total := scanHeadings(markdown), len(markdown)
	toc := make([]TOCEntry, len(hits))
	for i, h := range hits {
		end := total
		for j := i + 1; j < len(hits); j++ {
			if hits[j].level <= h.level {
				end = hits[j].offset
				break
			}
		}
		toc[i] = TOCEntry{h.level, h.heading, h.sectionPath, h.offset, end - h.offset}
	}

	var sections []Section
	if len(hits) == 0 {
		if c := strings.TrimSpace(markdown); c != "" {
			sections = append(sections, Section{Content: c, ByteLen: total})
		}
		return sections, toc
	}
	if hits[0].offset > 0 {
		if pre := strings.TrimSpace(markdown[:hits[0].offset]); pre != "" {
			sections = append(sections, Section{Content: pre, ByteLen: hits[0].offset})
		}
	}
	for i, h := range hits {
		end := total
		if i+1 < len(hits) {
			end = hits[i+1].offset
		}
		sections = append(sections, Section{
			Level: h.level, Heading: h.heading, SectionPath: h.sectionPath,
			Content: strings.TrimSpace(markdown[h.offset:end]), ByteOffset: h.offset, ByteLen: end - h.offset,
		})
	}
	return sections, toc
}

// ChunkMarkdown splits markdown into structure-aware chunks (H1..H3 boundaries),
// repeating Markdown table headers on continuation chunks and adding contextual EmbedText.
func ChunkMarkdown(markdown string, opts ChunkOptions) []Chunk {
	md := normalizeText(markdown)
	if strings.TrimSpace(md) == "" {
		return nil
	}
	target := opts.TargetRunes
	if target <= 0 {
		target = DefaultTargetRunes
	}
	overlap := opts.OverlapRunes
	if overlap == 0 {
		overlap = DefaultOverlapRunes
	} else if overlap < 0 {
		overlap = 0
	}
	if overlap >= target {
		overlap = target / 4
	}

	sections, _ := BuildSectionsAndTOC(md)
	var grouped []Section
	for _, sec := range sections {
		if sec.Level > 3 && len(grouped) > 0 {
			prev := &grouped[len(grouped)-1]
			end := sec.ByteOffset + sec.ByteLen
			prev.ByteLen = end - prev.ByteOffset
			prev.Content = strings.TrimSpace(md[prev.ByteOffset:end])
			continue
		}
		grouped = append(grouped, sec)
	}

	var chunks []Chunk
	for _, sec := range grouped {
		for _, piece := range splitSectionContent(sec.Content, target, overlap) {
			trimmed := strings.TrimSpace(piece)
			if trimmed == "" {
				continue
			}
			prefix := ContextualPrefix(opts.SourceKey, opts.AuthorityLabel, opts.RelPath, sec.SectionPath)
			chunks = append(chunks, Chunk{
				Index: len(chunks), SectionPath: sec.SectionPath, Heading: sec.Heading,
				Content: trimmed, EmbedText: prefix + trimmed,
				ByteOffset: sec.ByteOffset, ByteLen: sec.ByteLen, RuneCount: utf8.RuneCountInString(trimmed),
			})
		}
	}
	return chunks
}

type contentBlock struct {
	isTable bool
	header  string
	sep     string
	rows    []string
	text    string
}

func splitSectionContent(content string, targetRunes, overlapRunes int) []string {
	if utf8.RuneCountInString(content) <= targetRunes {
		return []string{content}
	}
	var out []string
	var cur strings.Builder
	for _, blk := range parseContentBlocks(content) {
		if blk.isTable {
			flushTableBlock(&out, &cur, blk, targetRunes)
		} else {
			flushProseBlock(&out, &cur, blk.text, targetRunes, overlapRunes)
		}
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		out = append(out, s)
	}
	return out
}

func flushProseBlock(out *[]string, cur *strings.Builder, text string, targetRunes, overlapRunes int) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if cur.Len() > 0 && utf8.RuneCountInString(cur.String())+2+utf8.RuneCountInString(text) <= targetRunes {
		cur.WriteString("\n\n" + text)
		return
	}
	if cur.Len() > 0 {
		prev := strings.TrimSpace(cur.String())
		*out = append(*out, prev)
		cur.Reset()
		if tail := trailingRunes(prev, overlapRunes); tail != "" && utf8.RuneCountInString(tail)+2+utf8.RuneCountInString(text) <= targetRunes {
			cur.WriteString(tail + "\n\n" + text)
			return
		}
	}
	if utf8.RuneCountInString(text) <= targetRunes {
		cur.WriteString(text)
		return
	}
	for _, line := range strings.Split(text, "\n") {
		if utf8.RuneCountInString(line) > targetRunes {
			if cur.Len() > 0 {
				*out = append(*out, strings.TrimSpace(cur.String()))
				cur.Reset()
			}
			*out = append(*out, splitRunes(line, targetRunes, overlapRunes)...)
			continue
		}
		if cur.Len() > 0 && utf8.RuneCountInString(cur.String())+1+utf8.RuneCountInString(line) > targetRunes {
			prev := strings.TrimSpace(cur.String())
			*out = append(*out, prev)
			cur.Reset()
			if tail := trailingRunes(prev, overlapRunes); tail != "" && utf8.RuneCountInString(tail)+1+utf8.RuneCountInString(line) <= targetRunes {
				cur.WriteString(tail + "\n")
			}
		} else if cur.Len() > 0 {
			cur.WriteByte('\n')
		}
		cur.WriteString(line)
	}
}

func flushTableBlock(out *[]string, cur *strings.Builder, blk contentBlock, targetRunes int) {
	headerBlock := blk.header + "\n" + blk.sep
	full := headerBlock
	if len(blk.rows) > 0 {
		full += "\n" + strings.Join(blk.rows, "\n")
	}
	if cur.Len() > 0 {
		if utf8.RuneCountInString(cur.String())+2+utf8.RuneCountInString(full) <= targetRunes {
			cur.WriteString("\n\n" + full)
			return
		}
		first := ""
		if len(blk.rows) > 0 {
			first = "\n" + blk.rows[0]
		}
		if utf8.RuneCountInString(cur.String()+"\n\n"+headerBlock+first) > targetRunes {
			*out = append(*out, strings.TrimSpace(cur.String()))
			cur.Reset()
		}
	}
	var buf strings.Builder
	if cur.Len() > 0 {
		buf.WriteString(cur.String() + "\n\n")
		cur.Reset()
	}
	buf.WriteString(headerBlock)
	hasRows := false
	for _, row := range blk.rows {
		if hasRows && utf8.RuneCountInString(buf.String())+1+utf8.RuneCountInString(row) > targetRunes {
			*out = append(*out, strings.TrimSpace(buf.String()))
			buf.Reset()
			buf.WriteString(headerBlock)
		}
		buf.WriteString("\n" + row)
		hasRows = true
	}
	if s := strings.TrimSpace(buf.String()); s != "" {
		*out = append(*out, s)
	}
}

func parseContentBlocks(content string) []contentBlock {
	lines := strings.Split(content, "\n")
	var blocks []contentBlock
	var para []string
	var fence byte
	var fenceLen int
	flushPara := func() {
		if text := strings.TrimSpace(strings.Join(para, "\n")); text != "" {
			blocks = append(blocks, contentBlock{text: text})
		}
		para = nil
	}
	for i := 0; i < len(lines); {
		if fence != 0 {
			para = append(para, lines[i])
			if isFenceClose(lines[i], fence, fenceLen) {
				fence, fenceLen = 0, 0
			}
			i++
			continue
		}
		if ch, n, ok := parseFenceOpen(lines[i]); ok {
			fence, fenceLen = ch, n
			para = append(para, lines[i])
			i++
			continue
		}
		if i+1 < len(lines) && isTableHeaderAndSep(lines[i], lines[i+1]) {
			flushPara()
			blk := contentBlock{isTable: true, header: lines[i], sep: lines[i+1]}
			for i += 2; i < len(lines) && isTableDataRow(lines[i]); i++ {
				blk.rows = append(blk.rows, lines[i])
			}
			blocks = append(blocks, blk)
			continue
		}
		if strings.TrimSpace(lines[i]) == "" {
			flushPara()
		} else {
			para = append(para, lines[i])
		}
		i++
	}
	flushPara()
	return blocks
}

func splitTableCells(line string) []string {
	t := strings.TrimSpace(line)
	t = strings.TrimPrefix(t, "|")
	if strings.HasSuffix(t, "|") && !strings.HasSuffix(t, `\|`) {
		t = strings.TrimSuffix(t, "|")
	}
	var cells []string
	start := 0
	for i := 0; i < len(t); i++ {
		if t[i] == '\\' && i+1 < len(t) {
			i++
			continue
		}
		if t[i] == '|' {
			cells = append(cells, t[start:i])
			start = i + 1
		}
	}
	cells = append(cells, t[start:])
	return cells
}

func isTableHeaderAndSep(header, sep string) bool {
	if leadingIndent(header) >= 4 || leadingIndent(sep) >= 4 {
		return false
	}
	if !isTableRow(header) || isTableSep(header) || !isTableSep(sep) {
		return false
	}
	return len(splitTableCells(header)) == len(splitTableCells(sep))
}

func isTableDataRow(line string) bool {
	if leadingIndent(line) >= 4 {
		return false
	}
	if _, _, ok := parseFenceOpen(line); ok {
		return false
	}
	if _, _, ok := parseATXHeading(line); ok {
		return false
	}
	return isTableRow(line)
}

func isTableRow(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" || !strings.Contains(t, "|") {
		return false
	}
	return strings.Trim(t, "| \t") != "" || strings.Count(t, "|") >= 2
}

func isTableSep(line string) bool {
	t := strings.TrimSpace(line)
	if !strings.Contains(t, "|") || !strings.Contains(t, "-") {
		return false
	}
	cells := splitTableCells(t)
	if len(cells) == 0 {
		return false
	}
	for _, raw := range cells {
		cell := strings.TrimSpace(raw)
		cell = strings.TrimPrefix(cell, ":")
		cell = strings.TrimSuffix(cell, ":")
		if cell == "" || strings.Trim(cell, "-") != "" {
			return false
		}
	}
	return true
}

func splitRunes(s string, targetRunes, overlapRunes int) []string {
	runes, step := []rune(s), max(targetRunes-overlapRunes, 1)
	var out []string
	for start := 0; start < len(runes); start += step {
		end := min(start+targetRunes, len(runes))
		out = append(out, string(runes[start:end]))
		if end == len(runes) {
			break
		}
	}
	return out
}

func trailingRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= maxRunes {
		return string(runes)
	}
	return strings.TrimSpace(string(runes[len(runes)-maxRunes:]))
}

// ReadSection finds the best matching TOC entry for sectionQuery and returns its
// Markdown slice, optionally truncated cleanly to maxBytes.
func ReadSection(markdown, sectionQuery string, maxBytes int) (string, *TOCEntry, bool) {
	query := strings.ToLower(strings.TrimSpace(sectionQuery))
	if query == "" {
		return "", nil, false
	}
	_, toc := BuildSectionsAndTOC(markdown)
	idx := -1
	for pass := 0; pass < 3 && idx < 0; pass++ {
		for i, e := range toc {
			sp, h := strings.ToLower(e.SectionPath), strings.ToLower(e.Heading)
			if (pass == 0 && sp == query) || (pass == 1 && h == query) ||
				(pass == 2 && (strings.Contains(sp, query) || strings.Contains(h, query))) {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		return "", nil, false
	}
	entry := toc[idx]
	slice := strings.TrimSpace(markdown[entry.ByteOffset:min(entry.ByteOffset+entry.ByteLen, len(markdown))])
	if maxBytes > 0 && len(slice) > maxBytes {
		slice = truncateUTF8(slice, maxBytes)
	}
	return slice, &entry, true
}

func truncateUTF8(s string, maxBytes int) string {
	const notice = "\n... [truncated]"
	if len(s) <= maxBytes {
		return s
	}
	budget := maxBytes - len(notice)
	if budget <= 0 {
		for budget = maxBytes; budget > 0 && !utf8.RuneStart(s[budget]); budget-- {
		}
		return s[:budget]
	}
	for budget > 0 && !utf8.RuneStart(s[budget]) {
		budget--
	}
	cut := s[:budget]
	if nl := strings.LastIndexByte(cut, '\n'); nl > budget/2 {
		cut = cut[:nl]
	}
	return strings.TrimRight(cut, " \t\n") + notice
}
