package telegram

import (
	"bytes"
	"context"
	"strings"
	"unicode"
	"unicode/utf8"
)

type htmlTag struct {
	name    string
	openTag string
}

// SplitHTMLMessageChunks splits Telegram HTML text into <= maxRunes chunks
// without cutting inside HTML tags or entities, closing open tags at each
// chunk boundary and reopening them in the following chunk.
func SplitHTMLMessageChunks(text string, maxRunes int) []string {
	clean := sanitizeMessageText(text)
	if clean == "" {
		return nil
	}
	if maxRunes <= 0 {
		maxRunes = maxMessageRunes
	}
	if utf8.RuneCountInString(clean) <= maxRunes {
		if !hasVisibleHTMLContent(clean) {
			return nil
		}
		return []string{clean}
	}
	rem := clean
	var openStack []htmlTag
	var chunks []string
	for len(rem) > 0 {
		prefix := buildOpenTags(openStack)
		prefixRunes := utf8.RuneCountInString(prefix)
		if prefixRunes+utf8.RuneCountInString(rem) <= maxRunes {
			if chunk := prefix + rem; hasVisibleHTMLContent(chunk) {
				chunks = append(chunks, chunk)
			}
			break
		}
		if prefixRunes+closingTagsRunes(openStack) >= maxRunes {
			return SplitMessageChunks(stripHTMLFallback(clean), maxRunes)
		}
		cutBytes, splitOnSpace, cutStack := findHTMLChunkCut(rem, maxRunes, prefixRunes, openStack)
		if cutBytes <= 0 {
			return SplitMessageChunks(stripHTMLFallback(clean), maxRunes)
		}
		body := rem[:cutBytes]
		if splitOnSpace && !insidePreTag(cutStack) {
			body = strings.TrimRightFunc(body, unicode.IsSpace)
		}
		chunk := prefix + body + buildCloseTags(cutStack)
		if hasVisibleHTMLContent(chunk) {
			chunks = append(chunks, chunk)
		}
		openStack = cutStack
		rem = rem[cutBytes:]
		if splitOnSpace && !insidePreTag(openStack) {
			rem = strings.TrimLeftFunc(rem, unicode.IsSpace)
		}
	}
	return chunks
}

func findHTMLChunkCut(rem string, maxRunes, prefixRunes int, initialStack []htmlTag) (int, bool, []htmlTag) {
	stack := append([]htmlTag(nil), initialStack...)
	minCut := max(1, maxRunes/2)
	bodyRunes := 0

	bestNewline, bestSpace, bestAny := -1, -1, -1
	var newlineStack, spaceStack, anyStack []htmlTag

	for pos := 0; pos < len(rem); {
		tokLen, tokRunes, nextStack := scanHTMLToken(rem[pos:], stack)
		nextBodyRunes := bodyRunes + tokRunes
		closeRunes := closingTagsRunes(nextStack)
		if prefixRunes+nextBodyRunes+closeRunes > maxRunes {
			break
		}
		tok := rem[pos : pos+tokLen]
		pos += tokLen
		bodyRunes = nextBodyRunes
		stack = nextStack

		bestAny, anyStack = pos, cloneHTMLStack(stack)
		if tok == "\n" {
			bestNewline, newlineStack = pos, cloneHTMLStack(stack)
		} else if tok == " " || tok == "\t" {
			bestSpace, spaceStack = pos, cloneHTMLStack(stack)
		}
	}

	if bestNewline > 0 && prefixRunes+utf8.RuneCountInString(rem[:bestNewline]) >= minCut {
		return bestNewline, true, newlineStack
	}
	if bestSpace > 0 && prefixRunes+utf8.RuneCountInString(rem[:bestSpace]) >= minCut {
		return bestSpace, true, spaceStack
	}
	if bestNewline > 0 {
		return bestNewline, true, newlineStack
	}
	if bestSpace > 0 {
		return bestSpace, true, spaceStack
	}
	return bestAny, false, anyStack
}

func scanHTMLToken(s string, stack []htmlTag) (int, int, []htmlTag) {
	if s[0] == '<' {
		if loc := telegramHTMLTagRe.FindStringIndex(s); loc != nil && loc[0] == 0 {
			tagStr := s[:loc[1]]
			nextStack := applyHTMLTag(stack, tagStr)
			return loc[1], utf8.RuneCountInString(tagStr), nextStack
		}
	}
	if s[0] == '&' {
		if entLen := scanHTMLEntity(s); entLen > 0 {
			return entLen, entLen, stack
		}
	}
	_, size := utf8.DecodeRuneInString(s)
	return size, 1, stack
}

func scanHTMLEntity(s string) int {
	limit := min(len(s), 12)
	for i := 1; i < limit; i++ {
		c := s[i]
		if c == ';' && i >= 2 {
			return i + 1
		}
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '#') {
			return 0
		}
	}
	return 0
}

func hasVisibleHTMLContent(chunk string) bool {
	return strings.TrimSpace(telegramHTMLTagRe.ReplaceAllString(chunk, "")) != ""
}

func clampHTMLRunes(text string, maxRunes int) string {
	clean := sanitizeMessageText(text)
	if clean == "" || maxRunes <= 0 || utf8.RuneCountInString(clean) <= maxRunes {
		return clean
	}
	cutBytes, splitOnSpace, cutStack := findHTMLChunkCut(clean, maxRunes, 0, nil)
	if cutBytes <= 0 {
		return clampRunes(stripHTMLFallback(clean), maxRunes)
	}
	body := clean[:cutBytes]
	if splitOnSpace && !insidePreTag(cutStack) {
		body = strings.TrimRightFunc(body, unicode.IsSpace)
	}
	chunk := body + buildCloseTags(cutStack)
	if !hasVisibleHTMLContent(chunk) {
		return clampRunes(stripHTMLFallback(clean), maxRunes)
	}
	return chunk
}

func sanitizeOutboundText(raw, parseMode string, maxRunes int) string {
	clean := sanitizeMessageText(raw)
	if clean == "" {
		return ""
	}
	if parseMode == ParseModeHTML {
		if !hasVisibleHTMLContent(clean) {
			return ""
		}
		if maxRunes > 0 {
			return clampHTMLRunes(clean, maxRunes)
		}
		return clean
	}
	if maxRunes > 0 {
		return clampRunes(clean, maxRunes)
	}
	return clean
}

func replyToMessageID(msg *Message) int64 {
	if msg == nil || msg.ReplyToMessage == nil || msg.ReplyToMessage.MessageID <= 0 {
		return 0
	}
	return msg.ReplyToMessage.MessageID
}

func applyHTMLTag(stack []htmlTag, tagStr string) []htmlTag {
	if strings.HasPrefix(tagStr, "</") {
		name := parseHTMLTagName(tagStr[2:])
		for i := len(stack) - 1; i >= 0; i-- {
			if stack[i].name == name {
				next := make([]htmlTag, 0, len(stack)-1)
				next = append(next, stack[:i]...)
				next = append(next, stack[i+1:]...)
				return next
			}
		}
		return stack
	}
	name := parseHTMLTagName(tagStr[1:])
	if name == "" {
		return stack
	}
	next := cloneHTMLStack(stack)
	return append(next, htmlTag{name: name, openTag: tagStr})
}

func parseHTMLTagName(s string) string {
	end := 0
	for end < len(s) && s[end] != '>' && s[end] != ' ' && s[end] != '\t' && s[end] != '\n' && s[end] != '/' {
		end++
	}
	return strings.ToLower(s[:end])
}

func buildOpenTags(stack []htmlTag) string {
	var b strings.Builder
	for _, t := range stack {
		b.WriteString(t.openTag)
	}
	return b.String()
}

func buildCloseTags(stack []htmlTag) string {
	var b strings.Builder
	for i := len(stack) - 1; i >= 0; i-- {
		b.WriteString("</")
		b.WriteString(stack[i].name)
		b.WriteByte('>')
	}
	return b.String()
}

func closingTagsRunes(stack []htmlTag) int {
	n := 0
	for _, t := range stack {
		n += len(t.name) + 3 // "</" + name + ">"
	}
	return n
}

func insidePreTag(stack []htmlTag) bool {
	for _, t := range stack {
		if t.name == "pre" {
			return true
		}
	}
	return false
}

func cloneHTMLStack(stack []htmlTag) []htmlTag {
	if len(stack) == 0 {
		return nil
	}
	out := make([]htmlTag, len(stack))
	copy(out, stack)
	return out
}

func hasMediaAttachment(msg *Message) bool {
	if msg == nil {
		return false
	}
	for _, raw := range [][]byte{msg.Photo, msg.Document, msg.Voice, msg.Audio, msg.Video, msg.VideoNote, msg.Sticker, msg.Animation} {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) && !bytes.Equal(trimmed, []byte("[]")) {
			return true
		}
	}
	return false
}

func (r *InboundRouter) replyMediaUnsupported(ctx context.Context, chatID string, msg *Message) {
	if msg == nil || (!hasMediaAttachment(msg) && strings.TrimSpace(msg.Caption) == "") {
		return
	}
	if r.bot != nil {
		_, _ = r.bot.SendMessage(ctx, SendMessageParams{
			ChatID:           chatID,
			Text:             "Медиафайлы и вложения пока не поддерживаются. Отправьте текстовое сообщение или команду (/help).",
			ReplyToMessageID: msg.MessageID,
		})
	}
}

func (r *InboundRouter) replyInvalidSlash(ctx context.Context, chatID string, msgID int64, text string) bool {
	if !strings.HasPrefix(text, "/") {
		return false
	}
	cmd, _ := splitSlashToken(text)
	cmd, _, _ = strings.Cut(strings.ToLower(cmd), "@")
	hint := "Неизвестная команда. Используйте /help для списка команд."
	switch cmd {
	case "/stop":
		hint = "Укажите ключ задачи: /stop VRN-N"
	case "/task":
		hint = "Укажите описание задачи: /task <описание>"
	case "/" + ShowCommandName:
		hint = showInvalidHint(r.cfg.TaskPrefix)
	}
	if r.bot != nil {
		_, _ = r.bot.SendMessage(ctx, SendMessageParams{
			ChatID:           chatID,
			Text:             hint,
			ReplyToMessageID: msgID,
		})
	}
	return true
}
