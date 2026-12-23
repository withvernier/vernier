package rag

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	// DefaultPDFTimeout bounds external pdftotext execution.
	DefaultPDFTimeout = 15 * time.Second
	// DefaultPDFMaxOutputBytes bounds captured PDF text size (4 MiB).
	DefaultPDFMaxOutputBytes = 4 * 1024 * 1024
)

var (
	// ErrUnsupportedFormat indicates the file extension has no registered extractor.
	ErrUnsupportedFormat = errors.New("rag: unsupported document format")
	// ErrPDFConverterUnavailable indicates pdftotext (or configured converter) is missing.
	ErrPDFConverterUnavailable = errors.New("rag: pdf converter unavailable")
	// ErrPDFOutputTooLarge indicates extracted PDF text exceeded the configured cap.
	ErrPDFOutputTooLarge = errors.New("rag: pdf output exceeds max size")
)

// TOCEntry describes one heading in an extracted Markdown document.
type TOCEntry struct {
	Level       int    `json:"level"`
	Heading     string `json:"heading"`
	SectionPath string `json:"section_path"`
	ByteOffset  int    `json:"byte_offset"`
	ByteLen     int    `json:"byte_len"`
}

// Section represents a heading-delimited section of an extracted Markdown document.
type Section struct {
	Level       int    `json:"level"`
	Heading     string `json:"heading"`
	SectionPath string `json:"section_path"`
	Content     string `json:"content"`
	ByteOffset  int    `json:"byte_offset"`
	ByteLen     int    `json:"byte_len"`
}

// ExtractedDoc is the normalized Markdown representation of an ingested file.
type ExtractedDoc struct {
	Title    string     `json:"title"`
	Markdown string     `json:"markdown"`
	Sections []Section  `json:"sections"`
	TOC      []TOCEntry `json:"toc"`
}

// PDFConverter abstracts PDF-to-text/Markdown conversion for pluggable backends.
type PDFConverter interface {
	ConvertPDF(ctx context.Context, filePath string) (string, error)
}

// PDFToTextConverter executes local pdftotext with strict timeout and output limits.
type PDFToTextConverter struct {
	Binary         string
	Timeout        time.Duration
	MaxOutputBytes int
}

// DefaultPDFToTextConverter returns a PDFToTextConverter with safe defaults.
func DefaultPDFToTextConverter() *PDFToTextConverter {
	return &PDFToTextConverter{Binary: "pdftotext", Timeout: DefaultPDFTimeout, MaxOutputBytes: DefaultPDFMaxOutputBytes}
}

// ConvertPDF runs `pdftotext -layout -enc UTF-8 <filePath> -` within timeout and size caps.
func (c *PDFToTextConverter) ConvertPDF(ctx context.Context, filePath string) (string, error) {
	bin := strings.TrimSpace(c.Binary)
	if bin == "" {
		bin = "pdftotext"
	}
	resolved, err := exec.LookPath(bin)
	if err != nil {
		return "", fmt.Errorf("%w: %s not found on PATH", ErrPDFConverterUnavailable, bin)
	}
	timeout, maxBytes := c.Timeout, c.MaxOutputBytes
	if timeout <= 0 {
		timeout = DefaultPDFTimeout
	}
	if maxBytes <= 0 {
		maxBytes = DefaultPDFMaxOutputBytes
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, resolved, "-layout", "-enc", "UTF-8", filePath, "-")
	stdout := boundedBuffer{limit: maxBytes}
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if stdout.exceeded {
			return "", ErrPDFOutputTooLarge
		}
		if runCtx.Err() != nil {
			return "", fmt.Errorf("rag: pdftotext timed out: %w", runCtx.Err())
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("rag: pdftotext failed: %s (%w)", msg, err)
		}
		return "", fmt.Errorf("rag: pdftotext failed: %w", err)
	}
	return stdout.buf.String(), nil
}

type boundedBuffer struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.limit {
		b.exceeded = true
		return 0, ErrPDFOutputTooLarge
	}
	return b.buf.Write(p)
}

// ExtractOptions configures format extraction.
type ExtractOptions struct {
	PDFConverter        PDFConverter
	MaxOfficeEntryBytes int64
	MaxFileBytes        int64
}

// Extract converts in-memory document bytes into a normalized ExtractedDoc.
func Extract(ctx context.Context, relPath string, data []byte, opts ExtractOptions) (*ExtractedDoc, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ext, stem := strings.ToLower(path.Ext(relPath)), fileTitleStem(relPath)
	switch ext {
	case ".md":
		return extractMarkdown(stem, string(data)), nil
	case ".yaml", ".yml":
		return extractYAML(stem, string(data)), nil
	case ".json":
		return extractJSON(stem, data), nil
	case ".sql":
		return extractSQL(stem, string(data)), nil
	case ".puml":
		return extractPlantUML(stem, string(data)), nil
	case ".xsd", ".xml":
		return extractXML(stem, ext == ".xsd", data), nil
	case ".csv":
		return extractCSV(stem, string(data)), nil
	case ".html", ".htm":
		return extractHTML(stem, string(data)), nil
	case ".txt":
		return finalizeDoc(stem, "# "+stem+"\n\n"+normalizeText(string(data))), nil
	case ".xlsx":
		return extractXLSX(stem, data, opts.MaxOfficeEntryBytes)
	case ".docx":
		return extractDOCX(stem, data, opts.MaxOfficeEntryBytes)
	case ".pdf":
		return extractPDFBytes(ctx, stem, data, opts.PDFConverter)
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedFormat, ext)
	}
}

// ExtractFile safely reads relPath inside rootPath using os.OpenRoot and extracts it.
func ExtractFile(ctx context.Context, rootPath, relPath string, opts ExtractOptions) (*ExtractedDoc, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := ReadFileSafe(rootPath, relPath, opts.MaxFileBytes)
	if err != nil {
		return nil, err
	}
	return Extract(ctx, relPath, data, opts)
}

func extractPDFBytes(ctx context.Context, stem string, data []byte, conv PDFConverter) (*ExtractedDoc, error) {
	if conv == nil {
		conv = DefaultPDFToTextConverter()
	}
	tmp, err := os.CreateTemp("", "vrn-rag-*.pdf")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	rawText, err := conv.ConvertPDF(ctx, tmpPath)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if errors.Is(err, ErrPDFConverterUnavailable) {
		maxBytes := DefaultPDFMaxOutputBytes
		switch c := conv.(type) {
		case *PDFToTextConverter:
			maxBytes = c.MaxOutputBytes
		case *PDFConverterChain:
			maxBytes = c.MaxOutputBytes
		}
		text, fallbackErr := readPDFText(ctx, data, maxBytes)
		if fallbackErr != nil {
			return nil, errors.Join(err, fallbackErr)
		}
		rawText, err = text, nil
	}
	if err != nil {
		return nil, err
	}
	var sb strings.Builder
	sb.WriteString("# " + stem + "\n")
	for i, page := range strings.Split(normalizeText(rawText), "\f") {
		if trimmed := strings.TrimSpace(page); trimmed != "" {
			fmt.Fprintf(&sb, "\n## Page %d\n\n%s\n", i+1, trimmed)
		}
	}
	return finalizeDoc(stem, sb.String()), nil
}

func extractMarkdown(stem, raw string) *ExtractedDoc {
	md := normalizeText(raw)
	sections, toc := BuildSectionsAndTOC(md)
	for _, entry := range toc {
		if entry.Level == 1 && entry.Heading != "" {
			return &ExtractedDoc{Title: entry.Heading, Markdown: md, Sections: sections, TOC: toc}
		}
	}
	return &ExtractedDoc{Title: markdownFrontmatterTitle(md, stem), Markdown: md, Sections: sections, TOC: toc}
}

var reTopYAMLKey = regexp.MustCompile(`^([\p{L}\p{M}\p{N}_.-]+):(?:\s|$)`)

func extractYAML(stem, raw string) *ExtractedDoc {
	text := normalizeText(raw)
	lines := strings.Split(text, "\n")
	return buildFencedSectionsDoc(stem, "yaml", lines, yamlTopKeyHeadings(text, lines))
}

func yamlTopKeyHeadings(text string, lines []string) map[int]string {
	headings := make(map[int]string)
	dec := yaml.NewDecoder(strings.NewReader(text))
	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return headings
		}
		if err != nil {
			return yamlLineFallbackHeadings(lines)
		}
		if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
			continue
		}
		mapping := doc.Content[0]
		for i := 0; i+1 < len(mapping.Content); i += 2 {
			keyNode := mapping.Content[i]
			lineIdx := keyNode.Line - 1
			if keyNode.Kind != yaml.ScalarNode || lineIdx < 0 || lineIdx >= len(lines) {
				continue
			}
			if _, exists := headings[lineIdx]; exists {
				continue
			}
			if h := collapseSpaces(keyNode.Value); h != "" {
				headings[lineIdx] = h
			}
		}
	}
}

func yamlLineFallbackHeadings(lines []string) map[int]string {
	headings := make(map[int]string)
	for i, line := range lines {
		if m := reTopYAMLKey.FindStringSubmatch(line); len(m) == 2 {
			headings[i] = m[1]
		}
	}
	return headings
}

func buildFencedSectionsDoc(stem, lang string, lines []string, headings map[int]string) *ExtractedDoc {
	var sb strings.Builder
	sb.WriteString("# " + stem + "\n")
	var buf []string
	flush := func() {
		writeFencedLines(&sb, lang, buf)
		buf = buf[:0]
	}
	for i, line := range lines {
		if h := headings[i]; h != "" {
			flush()
			sb.WriteString("\n## " + h + "\n")
		}
		buf = append(buf, line)
	}
	flush()
	return finalizeDoc(stem, sb.String())
}

func writeFencedLines(sb *strings.Builder, lang string, lines []string) {
	lines = trimBlankEdges(lines)
	if len(lines) == 0 {
		return
	}
	fence := initialFenceChar(lines)
	start := 0
	for i, line := range lines {
		if lineFenceChar(line) == fence {
			writeSingleFence(sb, fence, lang, lines[start:i])
			fence = flipFenceChar(fence)
			start = i
		}
	}
	writeSingleFence(sb, fence, lang, lines[start:])
}

func writeSingleFence(sb *strings.Builder, fence byte, lang string, lines []string) {
	if len(lines) == 0 {
		return
	}
	marker := strings.Repeat(string(fence), 3)
	sb.WriteString("\n" + marker + lang + "\n" + strings.Join(lines, "\n") + "\n" + marker + "\n")
}

func initialFenceChar(lines []string) byte {
	var first byte
	hasTick, hasTilde := false, false
	for _, line := range lines {
		c := lineFenceChar(line)
		if c == 0 {
			continue
		}
		if first == 0 {
			first = c
		}
		hasTick = hasTick || c == '`'
		hasTilde = hasTilde || c == '~'
	}
	if !hasTick {
		return '`'
	}
	if !hasTilde {
		return '~'
	}
	return flipFenceChar(first)
}

func lineFenceChar(line string) byte {
	t := strings.TrimSpace(line)
	if strings.HasPrefix(t, "```") {
		return '`'
	}
	if strings.HasPrefix(t, "~~~") {
		return '~'
	}
	return 0
}

func flipFenceChar(c byte) byte {
	if c == '`' {
		return '~'
	}
	return '`'
}

func trimBlankEdges(lines []string) []string {
	start, end := 0, len(lines)
	for start < end && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	return lines[start:end]
}

func extractJSON(stem string, data []byte) *ExtractedDoc {
	var top map[string]json.RawMessage
	if json.Unmarshal(data, &top) == nil && len(top) > 0 {
		var sb strings.Builder
		sb.WriteString("# " + stem + "\n")
		for _, k := range extractJSONTopKeys(data) {
			sb.WriteString("\n## " + k + "\n\n```json\n")
			var pretty bytes.Buffer
			if json.Indent(&pretty, top[k], "", "  ") == nil {
				sb.Write(pretty.Bytes())
			} else {
				sb.Write(top[k])
			}
			sb.WriteString("\n```\n")
		}
		return finalizeDoc(stem, sb.String())
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, data, "", "  ") == nil {
		return finalizeDoc(stem, "# "+stem+"\n\n```json\n"+pretty.String()+"\n```\n")
	}
	return finalizeDoc(stem, "# "+stem+"\n\n"+normalizeText(string(data)))
}

func extractJSONTopKeys(data []byte) []string {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	var keys []string
	seen := make(map[string]struct{})
	for dec.More() {
		kTok, err := dec.Token()
		if err != nil {
			break
		}
		if key, ok := kTok.(string); ok {
			if _, dup := seen[key]; !dup {
				seen[key] = struct{}{}
				keys = append(keys, key)
			}
		}
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			break
		}
	}
	return keys
}

func extractPlantUML(stem, raw string) *ExtractedDoc {
	text, title := strings.TrimSpace(normalizeText(raw)), stem
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "@startuml ") {
			if cand := strings.TrimSpace(strings.TrimPrefix(t, "@startuml ")); cand != "" {
				title = cand
				break
			}
		} else if strings.HasPrefix(strings.ToLower(t), "title ") {
			if cand := strings.TrimSpace(t[6:]); cand != "" {
				title = cand
				break
			}
		}
	}
	return finalizeDoc(title, "# "+title+"\n\n```puml\n"+text+"\n```\n")
}

func extractXML(stem string, isXSD bool, data []byte) *ExtractedDoc {
	fallback := func() *ExtractedDoc {
		return finalizeDoc(stem, "# "+stem+"\n\n```xml\n"+strings.TrimSpace(normalizeText(string(data)))+"\n```\n")
	}
	if !isXSD {
		return fallback()
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	var sb, docBuf strings.Builder
	sb.WriteString("# " + stem + "\n")
	var inDoc, found bool
	var depth int
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fallback()
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			local, name, typ := t.Name.Local, xmlAttr(t.Attr, "name"), xmlAttr(t.Attr, "type")
			if (local == "complexType" || local == "simpleType" || local == "element") && name != "" {
				found = true
				if depth <= 2 {
					sb.WriteString(fmt.Sprintf("\n## %s: %s\n", local, name))
				} else if typ != "" {
					sb.WriteString(fmt.Sprintf("- `%s`: `%s`\n", name, typ))
				} else {
					sb.WriteString(fmt.Sprintf("- `%s`\n", name))
				}
			} else if local == "documentation" {
				inDoc = true
				docBuf.Reset()
			}
		case xml.CharData:
			if inDoc {
				docBuf.Write(t)
			}
		case xml.EndElement:
			if t.Name.Local == "documentation" && inDoc {
				if txt := strings.TrimSpace(docBuf.String()); txt != "" {
					sb.WriteString(txt + "\n")
				}
				inDoc = false
			}
			depth = max(depth-1, 0)
		}
	}
	if !found {
		return fallback()
	}
	return finalizeDoc(stem, sb.String())
}

func xmlAttr(attrs []xml.Attr, local string) string {
	for _, a := range attrs {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

func extractCSV(stem, raw string) *ExtractedDoc {
	r := csv.NewReader(strings.NewReader(normalizeText(raw)))
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil || len(rows) == 0 {
		return finalizeDoc(stem, "# "+stem+"\n\n"+normalizeText(raw))
	}
	var sb strings.Builder
	sb.WriteString("# " + stem + "\n\n")
	writeMarkdownTable(&sb, rows)
	return finalizeDoc(stem, sb.String())
}

func finalizeDoc(title, markdown string) *ExtractedDoc {
	md := strings.TrimSpace(normalizeText(markdown)) + "\n"
	sections, toc := BuildSectionsAndTOC(md)
	return &ExtractedDoc{Title: title, Markdown: md, Sections: sections, TOC: toc}
}

func normalizeText(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(strings.TrimPrefix(s, "\ufeff"), "\r\n", "\n"), "\r", "\n")
}

func fileTitleStem(relPath string) string {
	base := path.Base(filepath.ToSlash(relPath))
	if stem := strings.TrimSuffix(base, path.Ext(base)); stem != "" {
		return stem
	}
	return base
}

func writeMarkdownTable(sb *strings.Builder, rows [][]string) {
	cols := 0
	for _, row := range rows {
		cols = max(cols, len(row))
	}
	if len(rows) == 0 || cols == 0 {
		return
	}
	writeRow := func(cells []string) {
		sb.WriteByte('|')
		for i := 0; i < cols; i++ {
			val := ""
			if i < len(cells) {
				val = sanitizeTableCell(cells[i])
			}
			sb.WriteString(" " + val + " |")
		}
		sb.WriteByte('\n')
	}
	writeRow(rows[0])
	sb.WriteString("|" + strings.Repeat(" --- |", cols) + "\n")
	for _, row := range rows[1:] {
		writeRow(row)
	}
}

func sanitizeTableCell(cell string) string {
	cell = strings.ReplaceAll(strings.ReplaceAll(cell, "\r\n", " "), "\n", " ")
	return strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(cell, "\r", " "), "|", `\|`))
}
