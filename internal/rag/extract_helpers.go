package rag

import (
	"bytes"
	"context"
	"fmt"
	stdhtml "html"
	"io"
	"net/url"
	"regexp"
	"strings"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
	"github.com/dslipak/pdf"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var reSQLNameAnnotation = regexp.MustCompile(`(?i)^--\s*name:\s*(\S+)`)
var reTableDelimiter = regexp.MustCompile(`(?m)^\|(?:[-:]+\|)+$`)

func extractSQL(stem, raw string) *ExtractedDoc {
	lines := strings.Split(normalizeText(raw), "\n")
	headings := make(map[int]string)
	blockDepth := 0
	inQuote := false
	for i, line := range lines {
		var code, name string
		code, name, blockDepth, inQuote = scanSQLLine(line, blockDepth, inQuote)
		if name != "" {
			headings[i] = name
		} else if h := parseSQLCreateHeading(code); h != "" {
			headings[i] = h
		}
	}
	return buildFencedSectionsDoc(stem, "sql", lines, headings)
}

func scanSQLLine(line string, blockDepth int, inQuote bool) (string, string, int, bool) {
	var code strings.Builder
	var name string
	var quote byte
	if inQuote {
		quote = '\''
	}
	for i := 0; i < len(line); {
		if blockDepth > 0 {
			if i+1 < len(line) && line[i] == '/' && line[i+1] == '*' {
				blockDepth++
				i += 2
				continue
			}
			if i+1 < len(line) && line[i] == '*' && line[i+1] == '/' {
				blockDepth--
				i += 2
				continue
			}
			i++
			continue
		}
		if quote != 0 {
			code.WriteByte(line[i])
			if line[i] == quote {
				if i+1 < len(line) && line[i+1] == quote {
					code.WriteByte(line[i+1])
					i += 2
					continue
				}
				quote = 0
			}
			i++
			continue
		}
		if i+1 < len(line) && line[i] == '/' && line[i+1] == '*' {
			blockDepth++
			code.WriteByte(' ')
			i += 2
			continue
		}
		if i+1 < len(line) && line[i] == '-' && line[i+1] == '-' {
			if strings.TrimSpace(code.String()) == "" {
				if m := reSQLNameAnnotation.FindStringSubmatch(line[i:]); len(m) == 2 {
					name = m[1]
				}
			}
			break
		}
		if line[i] == '\'' || line[i] == '"' {
			quote = line[i]
		}
		code.WriteByte(line[i])
		i++
	}
	return strings.TrimSpace(code.String()), name, blockDepth, quote == '\''
}

func parseSQLCreateHeading(code string) string {
	word, rest := nextSQLWord(code)
	if !strings.EqualFold(word, "create") {
		return ""
	}
	word, rest = nextSQLWord(rest)
	if strings.EqualFold(word, "or") {
		var rep string
		rep, rest = nextSQLWord(rest)
		if !strings.EqualFold(rep, "replace") {
			return ""
		}
		word, rest = nextSQLWord(rest)
	}
	objType, rest := parseSQLCreateKind(word, rest)
	if objType == "" {
		return ""
	}
	if objType == "index" {
		if w, after := nextSQLWord(rest); strings.EqualFold(w, "concurrently") {
			rest = after
		}
	}
	rest = skipSQLIfNotExists(rest)
	ident := readSQLIdentifier(rest)
	if objType == "index" && strings.EqualFold(ident, "on") {
		return ""
	}
	return ident
}

func parseSQLCreateKind(word, rest string) (string, string) {
	w := strings.ToLower(word)
	if w == "global" || w == "local" {
		w, rest = nextSQLWord(rest)
		w = strings.ToLower(w)
	}
	switch w {
	case "unique":
		if next, after := nextSQLWord(rest); strings.EqualFold(next, "index") {
			return "index", after
		}
		return "", ""
	case "temp", "temporary", "unlogged":
		if next, after := nextSQLWord(rest); strings.EqualFold(next, "table") || strings.EqualFold(next, "view") {
			return strings.ToLower(next), after
		}
		return "", ""
	case "materialized", "recursive":
		if next, after := nextSQLWord(rest); strings.EqualFold(next, "view") {
			return "view", after
		}
		return "", ""
	case "constraint":
		if next, after := nextSQLWord(rest); strings.EqualFold(next, "trigger") {
			return "trigger", after
		}
		return "", ""
	case "table", "view", "index", "function", "procedure", "type", "trigger":
		return w, rest
	default:
		return "", ""
	}
}

func skipSQLIfNotExists(s string) string {
	w1, r1 := nextSQLWord(s)
	w2, r2 := nextSQLWord(r1)
	w3, r3 := nextSQLWord(r2)
	if strings.EqualFold(w1, "if") && strings.EqualFold(w2, "not") && strings.EqualFold(w3, "exists") {
		return r3
	}
	return s
}

func nextSQLWord(s string) (string, string) {
	s = strings.TrimLeft(s, " \t")
	i := 0
	for i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != '(' && s[i] != ';' {
		i++
	}
	return s[:i], s[i:]
}

func readSQLIdentifier(s string) string {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return ""
	}
	var out strings.Builder
	for {
		part, rest, ok := readSQLIdentPart(s)
		if !ok {
			return ""
		}
		out.WriteString(part)
		s = rest
		if len(s) == 0 || s[0] != '.' {
			break
		}
		out.WriteByte('.')
		s = s[1:]
	}
	return out.String()
}

func readSQLIdentPart(s string) (string, string, bool) {
	if s == "" {
		return "", "", false
	}
	switch s[0] {
	case '"', '`':
		q := s[0]
		for i := 1; i < len(s); i++ {
			if s[i] == q {
				if i+1 < len(s) && s[i+1] == q {
					i++
					continue
				}
				return s[:i+1], s[i+1:], true
			}
		}
		return "", "", false
	case '[':
		if end := strings.IndexByte(s[1:], ']'); end >= 0 {
			return s[:end+2], s[end+2:], true
		}
		return "", "", false
	default:
		i := 0
		for i < len(s) && !isSQLIdentStop(s[i]) {
			i++
		}
		if i == 0 {
			return "", "", false
		}
		return s[:i], s[i:], true
	}
}

func isSQLIdentStop(b byte) bool {
	return b == ' ' || b == '\t' || b == '(' || b == ';' || b == ',' || b == '.'
}

func extractHTML(stem, raw string) (*ExtractedDoc, error) {
	doc, err := parseRAGHTML(normalizeText(raw))
	if err != nil {
		return nil, err
	}
	md, err := renderRAGHTML(localHTMLConverter, doc, nil)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(md, "#") {
		md = "# " + stem + "\n\n" + md
	}
	return extractMarkdown(stem, md), nil
}

var (
	localHTMLConverter = newRAGHTMLConverter(false)
	webHTMLConverter   = newRAGHTMLConverter(true)
)

func newRAGHTMLConverter(web bool) *converter.Converter {
	plugins := []converter.Plugin{
		base.NewBasePlugin(),
		commonmark.NewCommonmarkPlugin(commonmark.WithLinkEmptyHrefBehavior(commonmark.LinkBehaviorSkip)),
	}
	if web {
		plugins = append(plugins, table.NewTablePlugin(table.WithCellPaddingBehavior(table.CellPaddingBehaviorMinimal)))
	}
	cv := converter.NewConverter(converter.WithPlugins(plugins...))
	cv.Register.TagType("template", converter.TagTypeRemove, converter.PriorityEarly)
	// Keep words contiguous when an HTML tag emphasizes part of a word.
	for _, tag := range []string{"b", "strong", "em", "i"} {
		cv.Register.RendererFor(tag, converter.TagTypeInline, base.RenderAsPlaintextWrapper, converter.PriorityEarly)
	}
	if web {
		cv.Register.PostRenderer(spaceTableDelimiters, converter.PriorityStandard+30)
	} else {
		// Local extraction exposes decoded text, including literal angle brackets.
		cv.Register.TextTransformer(func(_ converter.Context, text string) string {
			return strings.ReplaceAll(text, "&", "&amp;")
		}, converter.PriorityEarly)
		cv.Register.TextTransformer(func(_ converter.Context, text string) string {
			return stdhtml.UnescapeString(text)
		}, converter.PriorityLate)
		// Local extraction has historically retained table cells as searchable text.
		for _, tag := range []string{"th", "td"} {
			cv.Register.RendererFor(tag, converter.TagTypeInline, renderLocalHTMLCell, converter.PriorityEarly)
		}
		cv.Register.TagType("tr", converter.TagTypeBlock, converter.PriorityEarly)
	}
	return cv
}

func spaceTableDelimiters(_ converter.Context, md []byte) []byte {
	// This runs before the CommonMark plugin expands fenced code line breaks.
	return reTableDelimiter.ReplaceAllFunc(md, func(line []byte) []byte {
		cells := bytes.Trim(line, "|")
		return []byte("| " + strings.ReplaceAll(string(cells), "|", " | ") + " |")
	})
}

func renderLocalHTMLCell(ctx converter.Context, w converter.Writer, node *html.Node) converter.RenderStatus {
	if node.PrevSibling != nil {
		w.WriteByte(' ')
	}
	ctx.RenderChildNodes(ctx, w, node)
	return converter.RenderSuccess
}

func renderRAGHTML(cv *converter.Converter, node *html.Node, baseURL *url.URL) (string, error) {
	for n := range node.Descendants() {
		if n.DataAtom == atom.A || n.DataAtom == atom.Img {
			resolveHTMLURLs(n, baseURL)
		}
	}
	md, err := cv.ConvertNode(node)
	if err != nil {
		return "", fmt.Errorf("rag: convert HTML to Markdown: %w", err)
	}
	return strings.TrimSpace(string(md)), nil
}

func resolveHTMLURLs(node *html.Node, baseURL *url.URL) {
	for i := range node.Attr {
		attr := &node.Attr[i]
		if attr.Key != "href" && attr.Key != "src" {
			continue
		}
		raw := strings.TrimSpace(attr.Val)
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "" && u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "mailto" {
			attr.Val = ""
		} else if baseURL != nil {
			attr.Val = baseURL.ResolveReference(u).String()
		}
	}
}

// Preserve the local extractor's handling of self-closing raw-text tags and
// literal CDATA. x/net/html decodes character references in CDATA text tokens.
func parseRAGHTML(raw string) (*html.Node, error) {
	if strings.Contains(raw, "/>") || strings.Contains(raw, "<![CDATA[") {
		var fixed strings.Builder
		tokens := html.NewTokenizer(strings.NewReader(raw))
		tokens.AllowCDATA(true)
		for {
			token := tokens.Next()
			chunk := tokens.Raw()
			if token == html.TextToken && bytes.HasPrefix(chunk, []byte("<![CDATA[")) {
				chunk = bytes.ReplaceAll(chunk, []byte("&"), []byte("&amp;"))
			}
			fixed.Write(chunk)
			if token == html.ErrorToken {
				if err := tokens.Err(); err != io.EOF {
					return nil, err
				}
				break
			}
			if token == html.SelfClosingTagToken {
				name, _ := tokens.TagName()
				switch tag := string(name); tag {
				case "script", "style", "noscript":
					tokens.NextIsNotRawText()
					fixed.WriteString("</" + tag + ">")
				}
			}
		}
		raw = fixed.String()
	}
	return html.Parse(strings.NewReader(raw))
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// readPDFText keeps form feeds between pages, including pages without text.
func readPDFText(ctx context.Context, data []byte, maxBytes int) (out string, err error) {
	if maxBytes <= 0 {
		maxBytes = DefaultPDFMaxOutputBytes
	}
	// The PDF reader can panic when resolving malformed objects.
	defer func() {
		if recovered := recover(); recovered != nil {
			out, err = "", fmt.Errorf("rag: read PDF: %v", recovered)
		}
	}()
	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("rag: read PDF: %w", err)
	}
	var text strings.Builder
	for i, pages := 1, reader.NumPage(); i <= pages; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		page := reader.Page(i)
		if page.V.IsNull() {
			return "", fmt.Errorf("rag: PDF page %d missing", i)
		}
		pageText, err := pdfPageText(page)
		if err != nil {
			return "", fmt.Errorf("rag: read PDF page %d: %w", i, err)
		}
		separatorBytes := 0
		if i > 1 {
			separatorBytes = 1
		}
		if len(pageText) > maxBytes-text.Len()-separatorBytes {
			return "", ErrPDFOutputTooLarge
		}
		if i > 1 {
			text.WriteByte('\f')
		}
		text.WriteString(pageText)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return text.String(), nil
}

func pdfPageText(page pdf.Page) (string, error) {
	switch page.V.Key("Contents").Kind() {
	case pdf.Null:
		return "", nil
	case pdf.Array:
		// GetPlainText accepts a single stream. Content also reads stream arrays.
		var text strings.Builder
		var y float64
		for i, glyph := range page.Content().Text {
			if i > 0 && glyph.Y != y {
				text.WriteByte('\n')
			}
			text.WriteString(glyph.S)
			y = glyph.Y
		}
		return text.String(), nil
	default:
		return page.GetPlainText(nil)
	}
}
