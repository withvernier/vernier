package confluence

import (
	"fmt"
	"html"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	xhtmlScriptStyleRe = regexp.MustCompile(`(?is)<(?:script|style)\b[^>]*>.*?</(?:script|style)>`)
	xhtmlCommentRe     = regexp.MustCompile(`(?s)<!--.*?-->`)
	xhtmlDoctypeRe     = regexp.MustCompile(`(?is)<!doctype[^>]*>`)
	xhtmlCodeMacroRe   = regexp.MustCompile(`(?is)<ac:structured-macro\b[^>]*ac:name=["']code["'][^>]*>.*?<ac:plain-text-body><!\[CDATA\[(.*?)\]\]></ac:plain-text-body>.*?</ac:structured-macro>`)
	xhtmlPreRe         = regexp.MustCompile(`(?is)<pre\b[^>]*>(.*?)</pre>`)
	xhtmlHeadingRe     = regexp.MustCompile(`(?is)<h([1-6])\b[^>]*>(.*?)</h[1-6]>`)
	xhtmlLinkRe        = regexp.MustCompile(`(?is)<a\b[^>]*href=["']([^"']+)["'][^>]*>(.*?)</a>`)
	xhtmlInlineCodeRe  = regexp.MustCompile(`(?is)<code\b[^>]*>(.*?)</code>`)
	xhtmlStrongRe      = regexp.MustCompile(`(?is)<(?:strong|b)\b[^>]*>(.*?)</(?:strong|b)>`)
	xhtmlEmRe          = regexp.MustCompile(`(?is)<(?:em|i)\b[^>]*>(.*?)</(?:em|i)>`)
	xhtmlBreakRe       = regexp.MustCompile(`(?is)<br\s*/?>`)
	xhtmlListItemRe    = regexp.MustCompile(`(?is)<li\b[^>]*>(.*?)</li>`)
	xhtmlBlockquoteRe  = regexp.MustCompile(`(?is)<blockquote\b[^>]*>(.*?)</blockquote>`)
	xhtmlTableCellRe   = regexp.MustCompile(`(?is)<t[hd]\b[^>]*>(.*?)</t[hd]>`)
	xhtmlTableRowRe    = regexp.MustCompile(`(?is)<tr\b[^>]*>(.*?)</tr>`)
	xhtmlParaCloseRe   = regexp.MustCompile(`(?is)</(?:p|div|table|ul|ol|section|article|header|footer)>`)
	xhtmlAnyTagRe      = regexp.MustCompile(`(?s)</?[a-zA-Z!/?][^>]*>`)
	xhtmlTagPrefixRe   = regexp.MustCompile(`<([a-zA-Z/!?])`)
	multiSpaceRe       = regexp.MustCompile(`[ \t]{2,}`)
	multiNewlineRe     = regexp.MustCompile(`\n{3,}`)
)

// StorageXHTMLToMarkdown converts Confluence Server/DC storage XHTML into readable,
// sanitized Markdown suitable for RAG indexing and agent tool output.
func StorageXHTMLToMarkdown(raw string) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = xhtmlScriptStyleRe.ReplaceAllString(s, " ")
	s = xhtmlCommentRe.ReplaceAllString(s, " ")
	s = xhtmlDoctypeRe.ReplaceAllString(s, " ")

	s = xhtmlCodeMacroRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := xhtmlCodeMacroRe.FindStringSubmatch(m)
		if len(sub) < 2 {
			return ""
		}
		return "\n```\n" + strings.TrimSpace(sub[1]) + "\n```\n"
	})
	s = xhtmlPreRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := xhtmlPreRe.FindStringSubmatch(m)
		if len(sub) < 2 {
			return ""
		}
		code := html.UnescapeString(xhtmlAnyTagRe.ReplaceAllString(sub[1], ""))
		return "\n```\n" + strings.TrimSpace(code) + "\n```\n"
	})
	s = xhtmlHeadingRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := xhtmlHeadingRe.FindStringSubmatch(m)
		if len(sub) < 3 {
			return ""
		}
		level := int(sub[1][0] - '0')
		if level < 1 || level > 6 {
			level = 2
		}
		text := strings.TrimSpace(stripTags(sub[2]))
		return "\n" + strings.Repeat("#", level) + " " + text + "\n\n"
	})
	s = xhtmlLinkRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := xhtmlLinkRe.FindStringSubmatch(m)
		if len(sub) < 3 {
			return ""
		}
		href := strings.TrimSpace(html.UnescapeString(sub[1]))
		label := strings.TrimSpace(stripTags(sub[2]))
		if label == "" {
			return href
		}
		if strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") || strings.HasPrefix(href, "/") {
			return fmt.Sprintf("[%s](%s)", label, href)
		}
		return label
	})
	s = xhtmlInlineCodeRe.ReplaceAllString(s, "`$1`")
	s = xhtmlStrongRe.ReplaceAllString(s, "**$1**")
	s = xhtmlEmRe.ReplaceAllString(s, "*$1*")
	s = xhtmlBreakRe.ReplaceAllString(s, "\n")
	s = xhtmlListItemRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := xhtmlListItemRe.FindStringSubmatch(m)
		if len(sub) < 2 {
			return ""
		}
		return "\n- " + strings.TrimSpace(stripTags(sub[1]))
	})
	s = xhtmlBlockquoteRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := xhtmlBlockquoteRe.FindStringSubmatch(m)
		if len(sub) < 2 {
			return ""
		}
		return "\n> " + strings.TrimSpace(stripTags(sub[1])) + "\n"
	})
	s = xhtmlTableRowRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := xhtmlTableRowRe.FindStringSubmatch(m)
		if len(sub) < 2 {
			return ""
		}
		cells := xhtmlTableCellRe.FindAllStringSubmatch(sub[1], -1)
		if len(cells) == 0 {
			return "\n"
		}
		parts := make([]string, 0, len(cells))
		for _, c := range cells {
			parts = append(parts, strings.TrimSpace(stripTags(c[1])))
		}
		return "\n| " + strings.Join(parts, " | ") + " |"
	})
	s = xhtmlParaCloseRe.ReplaceAllString(s, "\n\n")
	s = xhtmlAnyTagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = sanitizeControlChars(s)
	return normalizeBlankLines(s)
}

// TextToStorageXHTML safely converts plain UTF-8 text into Confluence storage XHTML paragraphs.
func TextToStorageXHTML(text string) string {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	paragraphs := strings.Split(strings.TrimSpace(normalized), "\n\n")
	var b strings.Builder
	for _, p := range paragraphs {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		escaped := html.EscapeString(trimmed)
		escaped = strings.ReplaceAll(escaped, "\n", "<br/>")
		b.WriteString("<p>")
		b.WriteString(escaped)
		b.WriteString("</p>")
	}
	if b.Len() == 0 {
		return "<p></p>"
	}
	return b.String()
}

func stripTags(s string) string {
	s = xhtmlScriptStyleRe.ReplaceAllString(s, " ")
	s = xhtmlCommentRe.ReplaceAllString(s, " ")
	s = xhtmlAnyTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.TrimSpace(multiSpaceRe.ReplaceAllString(s, " "))
}

func sanitizePlainText(raw string) string {
	s := StorageXHTMLToMarkdown(raw)
	s = xhtmlAnyTagRe.ReplaceAllString(s, " ")
	s = xhtmlTagPrefixRe.ReplaceAllString(s, " $1")
	return normalizeBlankLines(sanitizeControlChars(s))
}

func sanitizeSingleLine(raw string) string {
	s := sanitizePlainText(raw)
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	return strings.TrimSpace(multiSpaceRe.ReplaceAllString(s, " "))
}

func sanitizeControlChars(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == 0 || !utf8.ValidRune(r) {
			continue
		}
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func normalizeBlankLines(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " \t")
	}
	cleaned := strings.Join(lines, "\n")
	cleaned = multiNewlineRe.ReplaceAllString(cleaned, "\n\n")
	return strings.TrimSpace(cleaned)
}
