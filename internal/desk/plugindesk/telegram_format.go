package plugindesk

import (
	"context"
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"vernier/internal/plugins"
)

var (
	mdBoldAsteriskRe = regexp.MustCompile(`\*\*([^\n*]+?)\*\*`)
	mdBoldUnderRe    = regexp.MustCompile(`(^|[^\w_])__([^\s_\n](?:[^\n_]*[^\s_\n])?)__([^\w_]|$)`)
	mdStrikeRe       = regexp.MustCompile(`~~([^\n~]+?)~~`)
	mdItalicRe       = regexp.MustCompile(`(^|[^\w*])\*([^\s*\n](?:[^\n*]*[^\s*\n])?)\*([^\w*]|$)`)
	mdLinkRe         = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^\s)]+)\)`)
	mdInlineCodeRe   = regexp.MustCompile("`([^`\n]+)`")

	errUnixPathRe      = regexp.MustCompile(`/(?:Users|home|var|tmp|etc|private|opt|srv|root|proc|sys|Volumes)/[^\s"'` + "`" + `,:;)\]}]+`)
	errWinPathRe       = regexp.MustCompile(`[A-Za-z]:\\[^\s"'` + "`" + `,:;)\]}]+`)
	errGoFileLineRe    = regexp.MustCompile(`\b[A-Za-z0-9_./-]+\.go:\d+(?::\d+)?\b`)
	errSQLStateRe      = regexp.MustCompile(`(?i)(?:ERROR:\s*.*\(SQLSTATE\s+[0-9A-Z]+\)|SQLSTATE\s+[0-9A-Z]+|(?:pgx|pq|sql):\s+[^;\n]+)`)
	errSQLQueryRe      = regexp.MustCompile(`(?i)\b(?:SELECT|INSERT\s+INTO|UPDATE\s+\w+\s+SET|DELETE\s+FROM)\b.*`)
	errGoInternalRe    = regexp.MustCompile(`(?i)(?:runtime error:.*|goroutine\s+\d+.*|panic:.*|dial\s+(?:tcp|unix)\s+[^\s:]+(?::\d+)?)`)
	errBridgePrefixRe  = regexp.MustCompile(`(?i)^(?:telegram bridge|plugins):\s*`)
	errNoRowsRe        = regexp.MustCompile(`(?i)\bno rows in result set\b`)
	errDuplicateRe     = regexp.MustCompile(`(?i)(?:plugins:\s*duplicate|\bduplicate\b.*(?:update|decision|ingress)|\bpersisted decision\b)`)
	errDeadlineRe      = regexp.MustCompile(`(?i)(?:context\s+)?deadline exceeded`)
	errCanceledRe      = regexp.MustCompile(`(?i)\bcontext canceled\b`)
	asciiDunderInnerRe = regexp.MustCompile(`^[A-Za-z0-9]+$`)
)

// RenderMarkdownToTelegramHTML converts common Markdown emitted by Chief/LLM replies
// into Telegram-safe HTML (supports fenced code blocks, inline code, headings, bold,
// italic, strikethrough, and http/https links with full HTML escaping).
func RenderMarkdownToTelegramHTML(md string) string {
	md = strings.ReplaceAll(md, "\r\n", "\n")
	md = strings.TrimSpace(md)
	if md == "" {
		return ""
	}
	lines := strings.Split(md, "\n")
	var out []string
	var codeLines []string
	inCode := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if !inCode {
				inCode = true
				codeLines = codeLines[:0]
			} else {
				out = append(out, "<pre><code>"+html.EscapeString(strings.Join(codeLines, "\n"))+"</code></pre>")
				inCode = false
				codeLines = nil
			}
			continue
		}
		if inCode {
			codeLines = append(codeLines, line)
			continue
		}
		out = append(out, renderMarkdownLineToTelegramHTML(line))
	}
	if inCode {
		out = append(out, "<pre><code>"+html.EscapeString(strings.Join(codeLines, "\n"))+"</code></pre>")
	}
	return strings.Join(out, "\n")
}

func renderMarkdownLineToTelegramHTML(line string) string {
	trimmed := strings.TrimLeft(line, " \t")
	if hashes := countLeadingHashes(trimmed); hashes > 0 && hashes <= 6 && len(trimmed) > hashes && trimmed[hashes] == ' ' {
		body := strings.TrimSpace(trimmed[hashes+1:])
		if body != "" {
			return "<b>" + renderMarkdownInlineToTelegramHTML(body) + "</b>"
		}
	}
	return renderMarkdownInlineToTelegramHTML(line)
}

func countLeadingHashes(s string) int {
	n := 0
	for n < len(s) && s[n] == '#' {
		n++
	}
	return n
}

func renderMarkdownInlineToTelegramHTML(raw string) string {
	raw = strings.ReplaceAll(raw, "\x00", "")
	var placeholders []string
	stash := func(rendered string) string {
		idx := len(placeholders)
		placeholders = append(placeholders, rendered)
		return "\x00TGPH" + strconv.Itoa(idx) + "\x00"
	}

	// Extract inline code spans first so formatting tokens inside code stay literal.
	withCode := mdInlineCodeRe.ReplaceAllStringFunc(raw, func(match string) string {
		inner := match[1 : len(match)-1]
		return stash("<code>" + html.EscapeString(inner) + "</code>")
	})

	// Extract safe http/https links before escaping so href stays intact.
	withLinks := mdLinkRe.ReplaceAllStringFunc(withCode, func(match string) string {
		sub := mdLinkRe.FindStringSubmatch(match)
		if len(sub) != 3 {
			return match
		}
		label := html.EscapeString(sub[1])
		href := html.EscapeString(sub[2])
		return stash(`<a href="` + href + `">` + label + `</a>`)
	})

	escaped := html.EscapeString(withLinks)
	escaped = mdBoldAsteriskRe.ReplaceAllString(escaped, "<b>$1</b>")
	escaped = mdBoldUnderRe.ReplaceAllStringFunc(escaped, func(match string) string {
		sub := mdBoldUnderRe.FindStringSubmatch(match)
		if len(sub) != 4 || asciiDunderInnerRe.MatchString(sub[2]) {
			return match
		}
		return sub[1] + "<b>" + sub[2] + "</b>" + sub[3]
	})
	escaped = mdStrikeRe.ReplaceAllString(escaped, "<s>$1</s>")
	escaped = mdItalicRe.ReplaceAllString(escaped, "${1}<i>${2}</i>${3}")

	// Restore in reverse order so nested placeholders (e.g. inline code inside links) unpack cleanly.
	for i := len(placeholders) - 1; i >= 0; i-- {
		token := "\x00TGPH" + strconv.Itoa(i) + "\x00"
		escaped = strings.ReplaceAll(escaped, token, placeholders[i])
	}
	return escaped
}

func sanitizeTelegramErrorForLog(err error) string {
	if err == nil {
		return ""
	}
	msg := sanitizeSingleLineText(err.Error(), maxTelegramErrorRunes)
	if msg == "" {
		return "unknown error"
	}
	if plugins.CheckOutboundCommentSafe(msg) != nil {
		return "error redacted by secret filter"
	}
	return msg
}

func sanitizeTelegramErrorForUser(raw string) string {
	msg := sanitizeSingleLineText(raw, 0)
	if msg == "" {
		return ""
	}
	switch {
	case errNoRowsRe.MatchString(msg):
		return "запись не найдена или уже обработана"
	case errDuplicateRe.MatchString(msg):
		return "запрос уже обработан ранее"
	case errDeadlineRe.MatchString(msg):
		return "превышено время ожидания ответа сервиса"
	case errCanceledRe.MatchString(msg):
		return "операция отменена"
	}
	msg = errUnixPathRe.ReplaceAllString(msg, "<path>")
	msg = errWinPathRe.ReplaceAllString(msg, "<path>")
	msg = errGoFileLineRe.ReplaceAllString(msg, "<src>")
	if errSQLStateRe.MatchString(msg) || errSQLQueryRe.MatchString(msg) {
		return "внутренняя ошибка базы данных"
	}
	if errGoInternalRe.MatchString(msg) {
		return "внутренняя ошибка сервиса"
	}
	msg = strings.TrimSpace(errBridgePrefixRe.ReplaceAllString(msg, ""))
	return sanitizeSingleLineText(msg, maxTelegramErrorRunes)
}

func chunkTelegramMessage(text, parseMode string, limit int) []string {
	if strings.EqualFold(strings.TrimSpace(parseMode), telegramParseModeHTML) {
		return chunkTelegramHTML(text, limit)
	}
	return chunkTelegramText(text, limit)
}

type htmlTagEntry struct {
	name string
	raw  string
}

type htmlTokKind uint8

const (
	htmlTokText htmlTokKind = iota
	htmlTokOpen
	htmlTokClose
)

type htmlToken struct {
	kind    htmlTokKind
	tagName string
	raw     string
	runes   int
}

type htmlChunkCheckpoint struct {
	valid    bool
	tokIdx   int
	bufBytes int
	stack    []htmlTagEntry
}

func chunkTelegramHTML(text string, limit int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if limit <= 0 || utf8.RuneCountInString(text) <= limit {
		return []string{text}
	}
	tokens := tokenizeTelegramHTML(text)
	var (
		chunks         []string
		stack          []htmlTagEntry
		buf            strings.Builder
		bufLen         int
		hasVis         bool
		paraCP, lineCP htmlChunkCheckpoint
	)
	resetChunk := func() {
		buf.Reset()
		bufLen = 0
		hasVis = false
		paraCP, lineCP = htmlChunkCheckpoint{}, htmlChunkCheckpoint{}
		for _, tag := range stack {
			buf.WriteString(tag.raw)
			bufLen += utf8.RuneCountInString(tag.raw)
		}
	}
	emitChunk := func(raw string, open []htmlTagEntry) {
		var out strings.Builder
		out.WriteString(raw)
		for i := len(open) - 1; i >= 0; i-- {
			out.WriteString("</" + open[i].name + ">")
		}
		if part := strings.TrimSpace(out.String()); part != "" {
			chunks = append(chunks, part)
		}
	}
	for i := 0; i < len(tokens); {
		tok := tokens[i]
		if !hasVis && tok.kind == htmlTokText && strings.TrimSpace(tok.raw) == "" {
			i++
			continue
		}
		nextCloseLen := htmlClosingLen(stack)
		if tok.kind == htmlTokOpen {
			nextCloseLen += len(tok.tagName) + 3
		}
		if bufLen+tok.runes+nextCloseLen > limit && hasVis {
			cp := paraCP
			if !cp.valid {
				cp = lineCP
			}
			if cp.valid {
				emitChunk(buf.String()[:cp.bufBytes], cp.stack)
				stack = append([]htmlTagEntry(nil), cp.stack...)
				resetChunk()
				i = cp.tokIdx + 1
				continue
			}
			emitChunk(buf.String(), stack)
			resetChunk()
			continue
		}
		buf.WriteString(tok.raw)
		bufLen += tok.runes
		switch tok.kind {
		case htmlTokOpen:
			stack = append(stack, htmlTagEntry{name: tok.tagName, raw: tok.raw})
		case htmlTokClose:
			stack = popHTMLTag(stack, tok.tagName)
		case htmlTokText:
			if !hasVis && strings.TrimSpace(tok.raw) != "" {
				hasVis = true
			}
			if hasVis && tok.raw == "\n" && bufLen >= limit/2 {
				cp := htmlChunkCheckpoint{
					valid:    true,
					tokIdx:   i,
					bufBytes: buf.Len(),
					stack:    append([]htmlTagEntry(nil), stack...),
				}
				if i > 0 && tokens[i-1].kind == htmlTokText && tokens[i-1].raw == "\n" {
					paraCP = cp
				} else {
					lineCP = cp
				}
			}
		}
		i++
	}
	if hasVis {
		emitChunk(buf.String(), stack)
	}
	return chunks
}

func tokenizeTelegramHTML(s string) []htmlToken {
	var out []htmlToken
	for i := 0; i < len(s); {
		if s[i] == '<' {
			if end := strings.IndexByte(s[i:], '>'); end > 1 {
				raw := s[i : i+end+1]
				if tok, ok := parseTelegramHTMLTag(raw); ok {
					out = append(out, tok)
					i += end + 1
					continue
				}
			}
		}
		if s[i] == '&' {
			if end := strings.IndexByte(s[i:min(len(s), i+16)], ';'); end > 1 {
				raw := s[i : i+end+1]
				out = append(out, htmlToken{kind: htmlTokText, raw: raw, runes: utf8.RuneCountInString(raw)})
				i += end + 1
				continue
			}
		}
		next := nextHTMLTextRunEnd(s, i)
		raw := s[i:next]
		out = append(out, htmlToken{kind: htmlTokText, raw: raw, runes: utf8.RuneCountInString(raw)})
		i = next
	}
	return out
}

func nextHTMLTextRunEnd(s string, start int) int {
	r, size := utf8.DecodeRuneInString(s[start:])
	i := start + size
	if r == '\n' {
		return i
	}
	isSpace := unicode.IsSpace(r)
	for i < len(s) && i-start < 64 {
		if s[i] == '<' || s[i] == '&' {
			break
		}
		nr, ns := utf8.DecodeRuneInString(s[i:])
		if nr == '\n' || unicode.IsSpace(nr) != isSpace {
			break
		}
		i += ns
	}
	return i
}

func parseTelegramHTMLTag(raw string) (htmlToken, bool) {
	inner := strings.TrimSpace(raw[1 : len(raw)-1])
	if inner == "" {
		return htmlToken{}, false
	}
	isClose := strings.HasPrefix(inner, "/")
	if isClose {
		inner = strings.TrimSpace(inner[1:])
	}
	nameEnd := strings.IndexAny(inner, " \t\n/")
	name := inner
	if nameEnd >= 0 {
		name = inner[:nameEnd]
	}
	name = strings.ToLower(strings.TrimSpace(name))
	switch name {
	case "b", "strong", "i", "em", "u", "ins", "s", "strike", "del", "code", "pre", "a", "blockquote", "tg-spoiler":
	default:
		return htmlToken{}, false
	}
	kind := htmlTokOpen
	if isClose {
		kind = htmlTokClose
	}
	return htmlToken{kind: kind, tagName: name, raw: raw, runes: utf8.RuneCountInString(raw)}, true
}

func popHTMLTag(stack []htmlTagEntry, name string) []htmlTagEntry {
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i].name == name {
			return append(stack[:i], stack[i+1:]...)
		}
	}
	return stack
}

func htmlClosingLen(stack []htmlTagEntry) int {
	total := 0
	for _, t := range stack {
		total += len(t.name) + 3
	}
	return total
}

func formatTelegramErrorReply(err error) string {
	msg := sanitizeTelegramErrorForLog(err)
	if msg == "" || msg == "error redacted by secret filter" {
		return "⚠️ Не удалось выполнить запрос."
	}
	clean := sanitizeTelegramErrorForUser(msg)
	if clean == "" {
		return "⚠️ Не удалось выполнить запрос."
	}
	return "⚠️ Ошибка: " + clean
}

type (
	telegramReplyCtxKey struct{}
	telegramReplyState  struct {
		text                 string
		parseMode            string
		awaitingReturnReason bool
	}
)

func setTelegramReplyState(ctx context.Context, text, parseMode string, awaitingReturnReason bool) {
	if dst, ok := ctx.Value(telegramReplyCtxKey{}).(*telegramReplyState); ok && dst != nil {
		dst.text = strings.TrimSpace(text)
		dst.parseMode = strings.TrimSpace(parseMode)
		dst.awaitingReturnReason = awaitingReturnReason
	}
}

func cloneIngressPolicy(p plugins.IngressPolicy) plugins.IngressPolicy {
	users := make(map[string]bool, len(p.AllowedUsers))
	for u, ok := range p.AllowedUsers {
		if ok && strings.TrimSpace(u) != "" {
			users[strings.TrimSpace(u)] = true
		}
	}
	return plugins.IngressPolicy{AllowedUsers: users, AllowedChannelID: strings.TrimSpace(p.AllowedChannelID), AllowRemoteDecisions: p.AllowRemoteDecisions, RequirePrivateChatForDecisions: true}
}
