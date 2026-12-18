//go:build pagesgen

package pagesgen

import (
	"fmt"
	stdhtml "html"
	"path"
	"strings"
	"unicode"
)

// RenderMarkdown converts Markdown to clean semantic HTML with repo-aware link rewriting.
func RenderMarkdown(md, srcRepoRel, rootPrefix string, lctx LinkContext) string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var out strings.Builder
	i := 0
	for i < len(lines) {
		trim := strings.TrimSpace(lines[i])
		if trim == "" {
			i++
			continue
		}
		if strings.HasPrefix(trim, "```") {
			i = consumeCodeBlock(&out, lines, i)
			continue
		}
		if trim == "---" || trim == "***" || trim == "___" {
			out.WriteString("<hr>\n")
			i++
			continue
		}
		if level, text, ok := parseHeading(trim); ok {
			id := slugifyHeading(cleanInlineMarkdown(text))
			out.WriteString(fmt.Sprintf(`<h%d id="%s">%s</h%d>`+"\n",
				level, stdhtml.EscapeString(id), RenderInline(text, srcRepoRel, rootPrefix, lctx), level))
			i++
			continue
		}
		if strings.HasPrefix(trim, ">") {
			i = consumeBlockquote(&out, lines, i, srcRepoRel, rootPrefix, lctx)
			continue
		}
		if strings.HasPrefix(trim, "|") && i+1 < len(lines) && isTableSeparator(lines[i+1]) {
			i = consumePipeTable(&out, lines, i, srcRepoRel, rootPrefix, lctx)
			continue
		}
		if strings.HasPrefix(trim, "- ") || strings.HasPrefix(trim, "* ") {
			i = consumeUnorderedList(&out, lines, i, srcRepoRel, rootPrefix, lctx)
			continue
		}
		if orderedListRe.MatchString(trim) {
			i = consumeOrderedList(&out, lines, i, srcRepoRel, rootPrefix, lctx)
			continue
		}
		i = consumeParagraph(&out, lines, i, srcRepoRel, rootPrefix, lctx)
	}
	return out.String()
}

func consumeCodeBlock(out *strings.Builder, lines []string, i int) int {
	lang := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[i]), "```"))
	i++
	var codeLines []string
	for i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "```") {
		codeLines = append(codeLines, lines[i])
		i++
	}
	if i < len(lines) {
		i++
	}
	out.WriteString(renderCodeBlock(lang, strings.Join(codeLines, "\n")))
	return i
}

func consumeBlockquote(out *strings.Builder, lines []string, i int, srcRepoRel, rootPrefix string, lctx LinkContext) int {
	var qLines []string
	for i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), ">") {
		ql := strings.TrimSpace(lines[i])
		ql = strings.TrimPrefix(ql, ">")
		ql = strings.TrimPrefix(ql, " ")
		qLines = append(qLines, ql)
		i++
	}
	out.WriteString(renderBlockquote(qLines, srcRepoRel, rootPrefix, lctx))
	return i
}

func consumePipeTable(out *strings.Builder, lines []string, i int, srcRepoRel, rootPrefix string, lctx LinkContext) int {
	headers := splitTableRow(strings.TrimSpace(lines[i]))
	i += 2
	var rows [][]string
	for i < len(lines) {
		rt := strings.TrimSpace(lines[i])
		if rt == "" || !strings.HasPrefix(rt, "|") {
			break
		}
		rows = append(rows, splitTableRow(rt))
		i++
	}
	out.WriteString(`<div class="table-wrap"><table><thead><tr>`)
	for _, h := range headers {
		out.WriteString("<th>" + RenderInline(h, srcRepoRel, rootPrefix, lctx) + "</th>")
	}
	out.WriteString("</tr></thead><tbody>")
	for _, row := range rows {
		out.WriteString("<tr>")
		for c := 0; c < len(headers); c++ {
			cell := ""
			if c < len(row) {
				cell = row[c]
			}
			out.WriteString("<td>" + RenderInline(cell, srcRepoRel, rootPrefix, lctx) + "</td>")
		}
		out.WriteString("</tr>")
	}
	out.WriteString("</tbody></table></div>\n")
	return i
}

func consumeListContinuation(lines []string, i int, itemText string) (string, int) {
	for i < len(lines) {
		nextLine := lines[i]
		nt := strings.TrimSpace(nextLine)
		if nt == "" || strings.HasPrefix(nt, "- ") || strings.HasPrefix(nt, "* ") ||
			orderedListRe.MatchString(nt) || strings.HasPrefix(nt, "#") ||
			strings.HasPrefix(nt, "```") || strings.HasPrefix(nt, "|") || strings.HasPrefix(nt, ">") {
			break
		}
		if strings.HasPrefix(nextLine, "  ") || strings.HasPrefix(nextLine, "\t") {
			itemText += " " + nt
			i++
			continue
		}
		break
	}
	return itemText, i
}

func consumeUnorderedList(out *strings.Builder, lines []string, i int, srcRepoRel, rootPrefix string, lctx LinkContext) int {
	out.WriteString("<ul>\n")
	for i < len(lines) {
		lt := strings.TrimSpace(lines[i])
		if !(strings.HasPrefix(lt, "- ") || strings.HasPrefix(lt, "* ")) {
			break
		}
		itemText, nextI := consumeListContinuation(lines, i+1, strings.TrimSpace(lt[2:]))
		i = nextI
		out.WriteString("<li>" + renderListItem(itemText, srcRepoRel, rootPrefix, lctx) + "</li>\n")
	}
	out.WriteString("</ul>\n")
	return i
}

func consumeOrderedList(out *strings.Builder, lines []string, i int, srcRepoRel, rootPrefix string, lctx LinkContext) int {
	out.WriteString("<ol>\n")
	for i < len(lines) {
		lt := strings.TrimSpace(lines[i])
		m := orderedListRe.FindStringSubmatch(lt)
		if len(m) < 2 {
			break
		}
		itemText, nextI := consumeListContinuation(lines, i+1, strings.TrimSpace(m[1]))
		i = nextI
		out.WriteString("<li>" + RenderInline(itemText, srcRepoRel, rootPrefix, lctx) + "</li>\n")
	}
	out.WriteString("</ol>\n")
	return i
}

func consumeParagraph(out *strings.Builder, lines []string, i int, srcRepoRel, rootPrefix string, lctx LinkContext) int {
	var paraLines []string
	for i < len(lines) {
		pt := strings.TrimSpace(lines[i])
		if pt == "" || strings.HasPrefix(pt, "#") || strings.HasPrefix(pt, "```") ||
			strings.HasPrefix(pt, ">") || strings.HasPrefix(pt, "- ") || strings.HasPrefix(pt, "* ") ||
			orderedListRe.MatchString(pt) || pt == "---" || pt == "***" || pt == "___" ||
			(strings.HasPrefix(pt, "|") && i+1 < len(lines) && isTableSeparator(lines[i+1])) {
			break
		}
		paraLines = append(paraLines, pt)
		i++
	}
	if len(paraLines) > 0 {
		out.WriteString("<p>" + RenderInline(strings.Join(paraLines, " "), srcRepoRel, rootPrefix, lctx) + "</p>\n")
		return i
	}
	return i + 1
}

func renderCodeBlock(lang, code string) string {
	label := strings.TrimSpace(lang)
	if label == "" {
		label = "text"
	}
	var b strings.Builder
	b.WriteString(`<div class="code-block">`)
	b.WriteString(`<div class="code-head"><span>` + stdhtml.EscapeString(label) + `</span><button type="button" class="copy-btn" data-copy>Копировать</button></div>`)
	b.WriteString(`<pre><code class="language-` + stdhtml.EscapeString(label) + `">` + stdhtml.EscapeString(code) + `</code></pre>`)
	b.WriteString(`</div>` + "\n")
	return b.String()
}

func renderBlockquote(qLines []string, srcRepoRel, rootPrefix string, lctx LinkContext) string {
	if len(qLines) == 0 {
		return ""
	}
	if m := alertPrefixRe.FindStringSubmatch(strings.TrimSpace(qLines[0])); len(m) == 3 {
		kind := strings.ToLower(m[1])
		bodyLines := []string{}
		if strings.TrimSpace(m[2]) != "" {
			bodyLines = append(bodyLines, strings.TrimSpace(m[2]))
		}
		bodyLines = append(bodyLines, qLines[1:]...)
		return fmt.Sprintf(`<div class="callout callout-%s"><div class="callout-title">%s</div><p>%s</p></div>`+"\n",
			kind, stdhtml.EscapeString(m[1]), RenderInline(strings.TrimSpace(strings.Join(bodyLines, " ")), srcRepoRel, rootPrefix, lctx))
	}
	return "<blockquote><p>" + RenderInline(strings.TrimSpace(strings.Join(qLines, " ")), srcRepoRel, rootPrefix, lctx) + "</p></blockquote>\n"
}

func renderListItem(text, srcRepoRel, rootPrefix string, lctx LinkContext) string {
	if strings.HasPrefix(text, "[x] ") || strings.HasPrefix(text, "[X] ") {
		return `<span class="task-done" aria-label="выполнено">✓</span> ` + RenderInline(text[4:], srcRepoRel, rootPrefix, lctx)
	}
	if strings.HasPrefix(text, "[ ] ") {
		return `<span class="task-todo" aria-label="в плане">○</span> ` + RenderInline(text[4:], srcRepoRel, rootPrefix, lctx)
	}
	return RenderInline(text, srcRepoRel, rootPrefix, lctx)
}

func RenderInline(text, srcRepoRel, rootPrefix string, lctx LinkContext) string {
	// Mask inline code spans with placeholders first so emphasis (**...`code`...**)
	// and links ([...`code`...](url)) can span across inline code without leaking raw markers.
	type codePlaceholder struct {
		token string
		html  string
	}
	var codes []codePlaceholder
	var masked strings.Builder
	pos := 0
	for pos < len(text) {
		tick := strings.IndexByte(text[pos:], '`')
		if tick < 0 {
			masked.WriteString(text[pos:])
			break
		}
		if tick > 0 {
			masked.WriteString(text[pos : pos+tick])
		}
		rest := text[pos+tick+1:]
		end := strings.IndexByte(rest, '`')
		if end < 0 {
			masked.WriteString(text[pos+tick:])
			break
		}
		tok := fmt.Sprintf("\x00CODE%d\x00", len(codes))
		codes = append(codes, codePlaceholder{
			token: tok,
			html:  "<code>" + stdhtml.EscapeString(rest[:end]) + "</code>",
		})
		masked.WriteString(tok)
		pos = pos + tick + 1 + end + 1
	}
	rendered := renderInlineNonCode(masked.String(), srcRepoRel, rootPrefix, lctx)
	for _, cp := range codes {
		rendered = strings.ReplaceAll(rendered, cp.token, cp.html)
	}
	return rendered
}

func renderInlineNonCode(segment, srcRepoRel, rootPrefix string, lctx LinkContext) string {
	type placeholder struct {
		token string
		html  string
	}
	var links []placeholder
	replaced := inlineLinkRe.ReplaceAllStringFunc(segment, func(match string) string {
		m := inlineLinkRe.FindStringSubmatch(match)
		if len(m) != 3 {
			return match
		}
		label := m[1]
		rawURL := m[2]
		rewritten, external := RewriteLink(rawURL, srcRepoRel, rootPrefix, lctx)
		labelHTML := renderInlineEmphasis(stdhtml.EscapeString(label))
		var aTag string
		if external {
			aTag = fmt.Sprintf(`<a href="%s" target="_blank" rel="noopener">%s</a>`, stdhtml.EscapeString(rewritten), labelHTML)
		} else {
			aTag = fmt.Sprintf(`<a href="%s">%s</a>`, stdhtml.EscapeString(rewritten), labelHTML)
		}
		tok := fmt.Sprintf("\x00LINK%d\x00", len(links))
		links = append(links, placeholder{token: tok, html: aTag})
		return tok
	})

	escaped := stdhtml.EscapeString(replaced)
	escaped = renderInlineEmphasis(escaped)
	for _, p := range links {
		escaped = strings.ReplaceAll(escaped, p.token, p.html)
	}
	return escaped
}

func renderInlineEmphasis(escaped string) string {
	escaped = inlineBoldRe.ReplaceAllString(escaped, "<strong>$1</strong>")
	escaped = inlineItalicRe.ReplaceAllString(escaped, "<em>$1</em>")
	return escaped
}

func RewriteLink(rawURL, srcRepoRel, rootPrefix string, lctx LinkContext) (href string, external bool) {
	u := strings.TrimSpace(rawURL)
	if u == "" || strings.HasPrefix(u, "#") || strings.HasPrefix(u, "mailto:") {
		return u, false
	}
	if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		return u, true
	}

	target := u
	frag := ""
	if hash := strings.IndexByte(u, '#'); hash >= 0 {
		target = u[:hash]
		frag = u[hash:]
	}

	srcDir := path.Dir(srcRepoRel)
	if srcDir == "." {
		srcDir = ""
	}
	resolved := path.Clean(path.Join(srcDir, target))
	resolved = strings.TrimPrefix(resolved, "./")

	switch resolved {
	case "README.md":
		return rootPrefix + "index.html" + frag, false
	case "docs/adr/README.md":
		return rootPrefix + "adr/index.html" + frag, false
	case "openspec/architecture.yaml", "docs/c4.md", "docs/architecture/c4.md":
		return rootPrefix + "architecture/index.html" + frag, false
	case "openspec/README.md":
		return rootPrefix + "specs/index.html" + frag, false
	case "docs/agent.md":
		return rootPrefix + "cli/index.html" + frag, false
	}

	if strings.HasPrefix(resolved, "docs/adr/") {
		base := path.Base(resolved)
		if id, ok := lctx.ADRByFile[base]; ok {
			return rootPrefix + "adr/" + id + "/index.html" + frag, false
		}
	}

	if strings.HasPrefix(resolved, "openspec/specs/") && strings.HasSuffix(resolved, "/spec.md") {
		parts := strings.Split(resolved, "/")
		if len(parts) == 4 && lctx.SpecSet[parts[2]] {
			return rootPrefix + "specs/" + parts[2] + "/index.html" + frag, false
		}
	}

	cleanRepoPath := strings.TrimPrefix(resolved, "/")
	for strings.HasPrefix(cleanRepoPath, "../") {
		cleanRepoPath = strings.TrimPrefix(cleanRepoPath, "../")
	}
	return fmt.Sprintf("https://github.com/%s/blob/main/%s%s", lctx.GitHubRepo, cleanRepoPath, frag), true
}

func parseHeading(line string) (int, string, bool) {
	level := 0
	for level < len(line) && level < 6 && line[level] == '#' {
		level++
	}
	if level == 0 || level >= len(line) || line[level] != ' ' {
		return 0, "", false
	}
	return level, strings.TrimSpace(line[level+1:]), true
}

func isTableSeparator(line string) bool {
	trim := strings.TrimSpace(line)
	if !strings.HasPrefix(trim, "|") {
		return false
	}
	cells := splitTableRow(trim)
	if len(cells) == 0 {
		return false
	}
	for _, c := range cells {
		if !tableSepCellRe.MatchString(strings.TrimSpace(c)) {
			return false
		}
	}
	return true
}

func splitTableRow(line string) []string {
	trim := strings.TrimSpace(line)
	trim = strings.TrimPrefix(trim, "|")
	trim = strings.TrimSuffix(trim, "|")
	parts := strings.Split(trim, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func slugifyHeading(s string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevDash = false
		} else if r == ' ' || r == '-' || r == '_' || r == '/' {
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	res := strings.Trim(b.String(), "-")
	if res == "" {
		return "section"
	}
	return res
}
