package rag

import (
	"html"
	"regexp"
	"strings"
)

var (
	reSQLNameAnnotation = regexp.MustCompile(`(?i)^--\s*name:\s*(\S+)`)
	reMultiBlank        = regexp.MustCompile(`\n{3,}`)
)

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

func extractHTML(stem, raw string) *ExtractedDoc {
	s := htmlToMarkdown(normalizeText(raw))
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	md := strings.TrimSpace(reMultiBlank.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
	if !strings.HasPrefix(md, "#") {
		md = "# " + stem + "\n\n" + md
	}
	return extractMarkdown(stem, md)
}

type htmlBuilder struct {
	body         strings.Builder
	heading      strings.Builder
	inHeading    bool
	headingLevel int
}

func (b *htmlBuilder) writeText(text string) {
	b.writeRaw(html.UnescapeString(text))
}

func (b *htmlBuilder) writeRaw(text string) {
	if b.inHeading {
		b.heading.WriteString(text)
	} else {
		b.body.WriteString(text)
	}
}

func (b *htmlBuilder) writeBreak() {
	if b.inHeading {
		b.heading.WriteByte(' ')
	} else {
		b.body.WriteByte('\n')
	}
}

func (b *htmlBuilder) writeCellSep() {
	if b.inHeading {
		b.heading.WriteByte(' ')
		return
	}
	cur := b.body.String()
	if len(cur) == 0 {
		return
	}
	if last := cur[len(cur)-1]; last != ' ' && last != '\n' && last != '\t' {
		b.body.WriteByte(' ')
	}
}

func (b *htmlBuilder) flushHeading() {
	if !b.inHeading {
		return
	}
	if inner := collapseSpaces(b.heading.String()); inner != "" {
		b.body.WriteString("\n\n" + strings.Repeat("#", b.headingLevel) + " " + inner + "\n\n")
	} else {
		b.body.WriteByte('\n')
	}
	b.heading.Reset()
	b.inHeading = false
	b.headingLevel = 0
}

func (b *htmlBuilder) handleTag(name string, isEnd bool) {
	if lvl := htmlHeadingLevel(name); lvl > 0 {
		b.flushHeading()
		if !isEnd {
			b.inHeading = true
			b.headingLevel = lvl
		}
		return
	}
	if isHTMLBlockTag(name) {
		b.writeBreak()
		return
	}
	if isEnd && (name == "td" || name == "th") {
		b.writeCellSep()
	}
}

type htmlTag struct {
	name        string
	isEnd       bool
	selfClosing bool
	end         int
}

func htmlToMarkdown(s string) string {
	var b htmlBuilder
	for i := 0; i < len(s); {
		if s[i] != '<' {
			next := strings.IndexByte(s[i:], '<')
			if next < 0 {
				b.writeText(s[i:])
				break
			}
			b.writeText(s[i : i+next])
			i += next
			continue
		}
		if end, cdata, ok := consumeHTMLSpecial(s, i); ok {
			if cdata != "" {
				b.writeRaw(cdata)
			}
			i = end
			continue
		}
		tag, ok := parseHTMLTagAt(s, i)
		if !ok {
			b.writeRaw("<")
			i++
			continue
		}
		i = tag.end
		if isHTMLRawDropTag(tag.name) {
			if !tag.isEnd && !tag.selfClosing {
				i = skipHTMLRawText(s, i, tag.name)
			}
			continue
		}
		b.handleTag(tag.name, tag.isEnd)
	}
	b.flushHeading()
	return b.body.String()
}

func consumeHTMLSpecial(s string, i int) (int, string, bool) {
	rest := s[i:]
	if strings.HasPrefix(rest, "<!--") {
		if off := strings.Index(rest[4:], "-->"); off >= 0 {
			return i + 4 + off + 3, "", true
		}
		return len(s), "", true
	}
	if len(rest) >= 9 && strings.EqualFold(rest[:9], "<![CDATA[") {
		if off := strings.Index(rest[9:], "]]>"); off >= 0 {
			return i + 9 + off + 3, rest[9 : 9+off], true
		}
		return len(s), rest[9:], true
	}
	if len(rest) >= 3 && rest[1] == '!' && isASCIILetter(rest[2]) {
		if end := findHTMLTagEnd(s, i+2); end >= 0 {
			return end + 1, "", true
		}
		return 0, "", false
	}
	if len(rest) >= 2 && rest[1] == '?' {
		if off := strings.Index(rest[2:], "?>"); off >= 0 {
			return i + 2 + off + 2, "", true
		}
		if end := findHTMLTagEnd(s, i+2); end >= 0 {
			return end + 1, "", true
		}
	}
	return 0, "", false
}

func parseHTMLTagAt(s string, i int) (htmlTag, bool) {
	j := i + 1
	if j >= len(s) {
		return htmlTag{}, false
	}
	isEnd := false
	if s[j] == '/' {
		isEnd = true
		j++
	}
	if j >= len(s) || !isASCIILetter(s[j]) {
		return htmlTag{}, false
	}
	nameStart := j
	for j < len(s) && isHTMLTagNameChar(s[j]) {
		j++
	}
	if j >= len(s) || (!isASCIIHTMLSpace(s[j]) && s[j] != '>' && s[j] != '/') {
		return htmlTag{}, false
	}
	closeIdx := findHTMLTagEnd(s, j)
	if closeIdx < 0 {
		return htmlTag{}, false
	}
	selfClosing := false
	if !isEnd {
		k := closeIdx - 1
		for k >= j && isASCIIHTMLSpace(s[k]) {
			k--
		}
		selfClosing = k >= j && s[k] == '/'
	}
	return htmlTag{
		name:        strings.ToLower(s[nameStart:j]),
		isEnd:       isEnd,
		selfClosing: selfClosing,
		end:         closeIdx + 1,
	}, true
}

func findHTMLTagEnd(s string, from int) int {
	var quote byte
	for j := from; j < len(s); j++ {
		ch := s[j]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
		} else if ch == '>' {
			return j
		}
	}
	return -1
}

func skipHTMLRawText(s string, from int, tagName string) int {
	n := len(tagName)
	for i := from; i < len(s); i++ {
		if s[i] != '<' || i+2+n > len(s) || s[i+1] != '/' {
			continue
		}
		if !strings.EqualFold(s[i+2:i+2+n], tagName) {
			continue
		}
		j := i + 2 + n
		for j < len(s) && isASCIIHTMLSpace(s[j]) {
			j++
		}
		if j < len(s) && s[j] == '>' {
			return j + 1
		}
	}
	return len(s)
}

func htmlHeadingLevel(name string) int {
	if len(name) == 2 && name[0] == 'h' && name[1] >= '1' && name[1] <= '6' {
		return int(name[1] - '0')
	}
	return 0
}

func isHTMLRawDropTag(name string) bool {
	return name == "script" || name == "style" || name == "noscript"
}

func isHTMLBlockTag(name string) bool {
	switch name {
	case "p", "div", "section", "article", "br", "hr", "tr", "li", "ul", "ol",
		"header", "footer", "main", "nav", "aside", "blockquote", "pre", "table", "dt", "dd":
		return true
	default:
		return false
	}
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isHTMLTagNameChar(b byte) bool {
	return isASCIILetter(b) || (b >= '0' && b <= '9') || b == '-' || b == ':'
}

func isASCIIHTMLSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
