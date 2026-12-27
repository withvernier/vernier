package plugindesk

import (
	"context"
	"html"
	"regexp"
	"strings"

	"vernier/internal/plugins"
)

var (
	mdBoldAsteriskRe = regexp.MustCompile(`\*\*([^\n*]+?)\*\*`)
	mdBoldUnderRe    = regexp.MustCompile(`__([^\n_]+?)__`)
	mdStrikeRe       = regexp.MustCompile(`~~([^\n~]+?)~~`)
	mdItalicRe       = regexp.MustCompile(`(^|[^\w*])\*([^\s*\n](?:[^\n*]*[^\s*\n])?)\*([^\w*]|$)`)
	mdLinkRe         = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^\s)]+)\)`)
	mdInlineCodeRe   = regexp.MustCompile("`([^`\n]+)`")

	errUnixPathRe   = regexp.MustCompile(`/(?:Users|home|var|tmp|etc|private|opt|srv|root|proc|sys|Volumes)/[^\s"'` + "`" + `,:;)\]}]+`)
	errWinPathRe    = regexp.MustCompile(`[A-Za-z]:\\[^\s"'` + "`" + `,:;)\]}]+`)
	errGoFileLineRe = regexp.MustCompile(`\b[A-Za-z0-9_./-]+\.go:\d+(?::\d+)?\b`)
	errSQLStateRe   = regexp.MustCompile(`(?i)(?:ERROR:\s*.*\(SQLSTATE\s+[0-9A-Z]+\)|SQLSTATE\s+[0-9A-Z]+|(?:pgx|pq|sql):\s+[^;\n]+)`)
	errSQLQueryRe   = regexp.MustCompile(`(?i)\b(?:SELECT|INSERT\s+INTO|UPDATE\s+\w+\s+SET|DELETE\s+FROM)\b.*`)
	errGoInternalRe = regexp.MustCompile(`(?i)(?:runtime error:.*|goroutine\s+\d+.*|panic:.*|dial\s+(?:tcp|unix)\s+[^\s:]+(?::\d+)?)`)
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
	var placeholders []string
	stash := func(rendered string) string {
		idx := len(placeholders)
		placeholders = append(placeholders, rendered)
		return "\x00TGPH" + string(rune('A'+idx/26)) + string(rune('A'+idx%26)) + "\x00"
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
	escaped = mdBoldUnderRe.ReplaceAllString(escaped, "<b>$1</b>")
	escaped = mdStrikeRe.ReplaceAllString(escaped, "<s>$1</s>")
	escaped = mdItalicRe.ReplaceAllString(escaped, "${1}<i>${2}</i>${3}")

	for i, repl := range placeholders {
		token := "\x00TGPH" + string(rune('A'+i/26)) + string(rune('A'+i%26)) + "\x00"
		escaped = strings.ReplaceAll(escaped, token, repl)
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
	msg = errUnixPathRe.ReplaceAllString(msg, "<path>")
	msg = errWinPathRe.ReplaceAllString(msg, "<path>")
	msg = errGoFileLineRe.ReplaceAllString(msg, "<src>")
	if errSQLStateRe.MatchString(msg) || errSQLQueryRe.MatchString(msg) {
		return "внутренняя ошибка базы данных"
	}
	if errGoInternalRe.MatchString(msg) {
		return "внутренняя ошибка сервиса"
	}
	return sanitizeSingleLineText(msg, maxTelegramErrorRunes)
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
