package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"vernier/pkg/pluginapi"
)

const (
	MethodTelegramChatAction = "telegram/chat_action"
	ChatActionTyping         = "typing"
	ParseModeHTML            = "HTML"
	CardCallbackPrefix       = "c:"

	maxReplyTotalRunes   = 10 * maxMessageRunes
	setMyCommandsTimeout = 3 * time.Second
)

var (
	botCommandNameRe  = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
	cardIDRe          = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)
	telegramHTMLTagRe = regexp.MustCompile(`(?i)</?(?:b|strong|i|em|u|ins|s|strike|del|code|pre|blockquote|tg-spoiler|a)(?:\s+[^>]*)?>`)
	fallbackTaskRe    = regexp.MustCompile(`(?i)\b(VRN-[1-9][0-9]*)\b`)
	fallbackReviewRe  = regexp.MustCompile(`(?i)\breview\s*#([1-9][0-9]*)\b`)
	fallbackRevRe     = regexp.MustCompile(`(?i)\brev[:#\s]+([1-9][0-9]*)\b`)
	fallbackQuestRe   = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_])(?i:вопрос|question)\s*#([A-Za-z0-9._-]{1,32})`)
)

// BotCommand represents a Telegram Bot API slash command menu item.
type BotCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

// TelegramChatActionParams configures the telegram/chat_action JSON-RPC method.
type TelegramChatActionParams struct {
	Action string `json:"action"`
}

// TelegramChatActionResult reports completion of telegram/chat_action.
type TelegramChatActionResult struct {
	OK bool `json:"ok"`
}

// DefaultBotCommands returns the standard Vernier Telegram command menu.
func DefaultBotCommands() []BotCommand {
	return []BotCommand{
		{Command: "status", Description: "Статус смены и активных задач"},
		{Command: "pending", Description: "Ожидающие решения и вопросы"},
		{Command: "task", Description: "Создать задачу: /task <описание>"},
		{Command: "stop", Description: "Остановить задачу: /stop VRN-N"},
		{Command: "pause", Description: "Приостановить автозапуск новых задач"},
		{Command: "resume", Description: "Возобновить работу смены"},
		{Command: "help", Description: "Список команд и справка"},
	}
}

// SetMyCommands registers the bot command menu via Telegram setMyCommands.
func (c *BotClient) SetMyCommands(ctx context.Context, commands []BotCommand) error {
	if len(commands) == 0 {
		return &APIError{Message: "telegram: commands list must be non-empty"}
	}
	cleaned := make([]BotCommand, 0, len(commands))
	for _, cmd := range commands {
		name := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(cmd.Command)), "/")
		desc := clampRunes(sanitizeSingleLine(cmd.Description), 256)
		if !botCommandNameRe.MatchString(name) || desc == "" {
			return &APIError{Message: "telegram: invalid bot command name or description"}
		}
		cleaned = append(cleaned, BotCommand{Command: name, Description: desc})
	}
	return c.callJSON(ctx, "setMyCommands", map[string]any{"commands": cleaned}, nil, c.timeout)
}

// SendChatAction sends a Telegram chat indicator (e.g., "typing") via sendChatAction.
func (c *BotClient) SendChatAction(ctx context.Context, chatID, action string) error {
	cid := strings.TrimSpace(chatID)
	act, ok := normalizeChatAction(action)
	if cid == "" || !ok {
		return &APIError{Message: "telegram: valid chat_id and action are required"}
	}
	payload := map[string]any{"chat_id": cid, "action": act}
	return c.callJSON(ctx, "sendChatAction", payload, nil, c.timeout)
}

func (c *BotClient) sendMessageChunk(ctx context.Context, chatID, text, parseMode string, replyTo int64, markup *InlineKeyboardMarkup, disablePreview bool) (int64, error) {
	payload := map[string]any{"chat_id": chatID, "text": text}
	if parseMode != "" {
		payload["parse_mode"] = parseMode
	}
	if replyTo > 0 {
		payload["reply_to_message_id"] = replyTo
	}
	if markup != nil {
		payload["reply_markup"] = markup
	}
	if disablePreview {
		payload["disable_web_page_preview"] = true
	}
	var msg Message
	err := c.callJSON(ctx, "sendMessage", payload, &msg, c.timeout)
	if err != nil && parseMode == ParseModeHTML && isHTMLParseError(err) {
		delete(payload, "parse_mode")
		payload["text"] = stripHTMLFallback(text)
		msg = Message{}
		err = c.callJSON(ctx, "sendMessage", payload, &msg, c.timeout)
	}
	if err != nil {
		return 0, err
	}
	if msg.MessageID <= 0 {
		return 0, &APIError{Message: "telegram: sendMessage returned invalid message_id"}
	}
	return msg.MessageID, nil
}

// SplitMessageChunks splits sanitized text into <= maxRunes chunks on clean
// newline or whitespace boundaries without dropping content.
func SplitMessageChunks(text string, maxRunes int) []string {
	clean := sanitizeMessageText(text)
	if clean == "" {
		return nil
	}
	if maxRunes <= 0 {
		maxRunes = maxMessageRunes
	}
	rem := []rune(clean)
	if len(rem) <= maxRunes {
		return []string{clean}
	}
	var chunks []string
	minCut := max(1, maxRunes/2)
	for len(rem) > 0 {
		if len(rem) <= maxRunes {
			if tail := strings.TrimSpace(string(rem)); tail != "" {
				chunks = append(chunks, tail)
			}
			break
		}
		cut, splitOnSpace := findChunkCut(rem, maxRunes, minCut)
		part := strings.TrimSpace(string(rem[:cut]))
		if part != "" {
			chunks = append(chunks, part)
		}
		rem = rem[cut:]
		if splitOnSpace {
			rem = trimLeadingSpaces(rem)
		}
	}
	return chunks
}

func findChunkCut(rem []rune, maxRunes, minCut int) (int, bool) {
	for i := maxRunes; i >= minCut; i-- {
		if i < len(rem) && rem[i] == '\n' {
			return i, true
		}
	}
	for i := maxRunes; i >= minCut; i-- {
		if i < len(rem) && (rem[i] == ' ' || rem[i] == '\t') {
			return i, true
		}
	}
	return maxRunes, false
}

func trimLeadingSpaces(r []rune) []rune {
	i := 0
	for i < len(r) && unicode.IsSpace(r[i]) {
		i++
	}
	return r[i:]
}

// FormatHTMLNotifyMessage formats a Vernier notification with safely escaped
// Telegram HTML markup while respecting redaction_mode.
func FormatHTMLNotifyMessage(ev NotifyEvent, redactionMode string) string {
	if isCompletionNotifyEvent(ev) {
		return formatCompletionHTMLNotifyMessage(ev, redactionMode)
	}
	header := formatNotifyHTMLHeader(ev)
	linkLine := formatHTMLDeepLink(ev.DeepLinkURI)
	if strings.TrimSpace(redactionMode) == RedactionMetadataOnly {
		if linkLine == "" {
			return header
		}
		return header + "\n" + linkLine
	}
	lines := []string{header}
	title := sanitizeSingleLine(ev.Title)
	if title != "" {
		lines = append(lines, "<b>"+html.EscapeString(title)+"</b>")
	}
	if summary := sanitizeMessageText(ev.Summary); summary != "" && !isDuplicateNotifySummary(title, summary) {
		lines = append(lines, html.EscapeString(summary))
	}
	if linkLine != "" {
		lines = append(lines, linkLine)
	}
	return strings.Join(lines, "\n")
}

func isCompletionNotifyEvent(ev NotifyEvent) bool {
	if isActionCardEvent(ev) {
		return false
	}
	evType := strings.ToLower(strings.TrimSpace(ev.EventType))
	if evType == "shift.summary" || evType == "merge_completed" || evType == "merge.completed" {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(ev.GateLevel), "MERGE")
}

func formatCompletionHTMLNotifyMessage(ev NotifyEvent, redactionMode string) string {
	taskKey := sanitizeSingleLine(ev.TaskKey)
	linkLine := formatHTMLDeepLink(ev.DeepLinkURI)
	if strings.TrimSpace(redactionMode) == RedactionMetadataOnly {
		header := "✅ <b>Сводка смены</b>"
		if taskKey != "" {
			header = "✅ <b>" + html.EscapeString(taskKey) + "</b>"
		} else if !strings.EqualFold(strings.TrimSpace(ev.EventType), "shift.summary") {
			header = "✅ <b>Слияние завершено</b>"
		}
		if linkLine == "" {
			return header
		}
		return header + "\n" + linkLine
	}
	rawTitle := sanitizeSingleLine(ev.Title)
	displayTitle := trimCompletionTitlePrefix(rawTitle, taskKey)
	var header string
	switch {
	case taskKey != "" && displayTitle != "":
		header = "✅ <b>" + html.EscapeString(taskKey) + "</b> — " + html.EscapeString(displayTitle)
	case taskKey != "":
		header = "✅ <b>" + html.EscapeString(taskKey) + "</b>"
	case displayTitle != "":
		header = "✅ <b>" + html.EscapeString(displayTitle) + "</b>"
	default:
		header = "✅ <b>Сводка смены</b>"
	}
	lines := []string{header}
	summary := sanitizeMessageText(ev.Summary)
	if summary != "" && !isDuplicateNotifySummary(rawTitle, summary) && !isDuplicateNotifySummary(displayTitle, summary) {
		lines = append(lines, html.EscapeString(summary))
	}
	if linkLine != "" {
		lines = append(lines, linkLine)
	}
	return strings.Join(lines, "\n")
}

func trimCompletionTitlePrefix(title, taskKey string) string {
	t := strings.TrimSpace(strings.TrimPrefix(title, "✅"))
	if t == "" || taskKey == "" {
		return t
	}
	if len(t) >= len(taskKey) && strings.EqualFold(t[:len(taskKey)], taskKey) {
		rest := t[len(taskKey):]
		if rest == "" {
			return ""
		}
		if r := []rune(rest)[0]; unicode.IsSpace(r) || strings.ContainsRune(":-—–·", r) {
			t = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(rest), ":-—–·"))
		}
	}
	return t
}

func formatNotifyHTMLHeader(ev NotifyEvent) string {
	if isActionCardEvent(ev) {
		return formatActionCardHTMLHeader(ev)
	}
	var parts []string
	for _, s := range []string{ev.TaskKey, ev.EventType, ev.GateLevel} {
		if clean := sanitizeSingleLine(s); clean != "" {
			parts = append(parts, html.EscapeString(clean))
		}
	}
	if len(parts) == 0 {
		return "<b>[VRN]</b>"
	}
	return "<b>[VRN] " + strings.Join(parts, " · ") + "</b>"
}

func isActionCardEvent(ev NotifyEvent) bool {
	if strings.EqualFold(strings.TrimSpace(ev.GateLevel), "CARD") ||
		strings.EqualFold(strings.TrimSpace(ev.EventType), "coordinator.card") {
		return true
	}
	_, ok := extractActionCardID(ev)
	return ok
}

func isDuplicateNotifySummary(title, summary string) bool {
	return title != "" && summary != "" && strings.EqualFold(sanitizeSingleLine(summary), title)
}

func formatActionCardHTMLHeader(ev NotifyEvent) string {
	head := "<b>📋 Карточка Координатора</b>"
	if cardID, ok := extractActionCardID(ev); ok {
		head = "<b>📋 Карточка Координатора #" + html.EscapeString(cardID) + "</b>"
	}
	if taskKey := sanitizeSingleLine(ev.TaskKey); taskKey != "" {
		head += " · <code>" + html.EscapeString(taskKey) + "</code>"
	}
	return head
}

func formatActionCardPlainHeader(ev NotifyEvent) string {
	head := "📋 Карточка Координатора"
	if cardID, ok := extractActionCardID(ev); ok {
		head += " #" + cardID
	}
	if taskKey := sanitizeSingleLine(ev.TaskKey); taskKey != "" {
		head += " · " + taskKey
	}
	return head
}

func formatHTMLDeepLink(raw string) string {
	if safeURL := sanitizeHTTPSLink(raw); safeURL != "" {
		escaped := html.EscapeString(safeURL)
		return `<a href="` + escaped + `">` + escaped + `</a>`
	}
	if clean := sanitizeSingleLine(raw); clean != "" {
		return html.EscapeString(clean)
	}
	return ""
}

func normalizeParseMode(raw string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "":
		return "", true
	case ParseModeHTML:
		return ParseModeHTML, true
	default:
		return "", false
	}
}

func normalizeChatAction(raw string) (string, bool) {
	act := strings.ToLower(strings.TrimSpace(raw))
	if act == "" {
		return ChatActionTyping, true
	}
	switch act {
	case ChatActionTyping, "upload_photo", "record_video", "upload_video", "record_voice", "upload_voice", "upload_document", "choose_sticker", "find_location":
		return act, true
	default:
		return "", false
	}
}

func isHTMLParseError(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
		return false
	}
	lower := strings.ToLower(apiErr.Message)
	return strings.Contains(lower, "parse entities") ||
		strings.Contains(lower, "entity") ||
		strings.Contains(lower, "tag") ||
		strings.Contains(lower, "html")
}

func stripHTMLFallback(raw string) string {
	stripped := telegramHTMLTagRe.ReplaceAllString(raw, "")
	clean := sanitizeMessageText(html.UnescapeString(stripped))
	if clean == "" {
		return sanitizeMessageText(raw)
	}
	return clean
}

func parseSlashCommand(updateID, msgID int64, userID, chatID, text string) *InboundEvent {
	if !strings.HasPrefix(text, "/") {
		return nil
	}
	cmd, arg := splitSlashToken(text)
	cmd, _, _ = strings.Cut(strings.ToLower(cmd), "@")
	ev := &InboundEvent{UpdateID: updateID, MessageID: msgID, UserID: userID, ChatID: chatID}
	switch cmd {
	case "/start", "/help", "/status", "/pending", "/pause", "/resume":
		ev.Kind, ev.Command = KindCommand, strings.TrimPrefix(cmd, "/")
		return ev
	case "/stop":
		if key := strings.ToUpper(arg); taskKeyRe.MatchString(key) {
			ev.Kind, ev.Command, ev.TaskKey = KindCommand, "stop", key
			return ev
		}
	case "/task":
		if arg != "" {
			ev.Kind, ev.Text = KindTaskPrompt, arg
			return ev
		}
	}
	return nil
}

func splitSlashToken(text string) (string, string) {
	idx := strings.IndexFunc(text, unicode.IsSpace)
	if idx < 0 {
		return strings.TrimSpace(text), ""
	}
	return strings.TrimSpace(text[:idx]), strings.TrimSpace(text[idx:])
}

func extractFallbackCorrelation(replyText string) (CorrelationEntry, bool) {
	clean := sanitizeMessageText(replyText)
	if clean == "" {
		return CorrelationEntry{}, false
	}
	var entry CorrelationEntry
	if m := fallbackTaskRe.FindStringSubmatch(clean); len(m) == 2 {
		entry.TaskKey = strings.ToUpper(m[1])
	}
	if m := fallbackReviewRe.FindStringSubmatch(clean); len(m) == 2 {
		entry.ReviewID = m[1]
	}
	if m := fallbackRevRe.FindStringSubmatch(clean); len(m) == 2 {
		if rev, err := strconv.ParseInt(m[1], 10, 64); err == nil && rev > 0 {
			entry.Rev = rev
		}
	}
	if entry.ReviewID != "" && entry.Rev > 0 && isReturnReasonPrompt(clean) {
		entry.AwaitingReturnReason = true
		return entry, true
	}
	if entry.TaskKey != "" {
		if m := fallbackQuestRe.FindStringSubmatch(clean); len(m) == 2 {
			entry.QuestionID = m[1]
			return entry, true
		}
	}
	return CorrelationEntry{}, false
}

func isReturnReasonPrompt(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "возврат") ||
		strings.Contains(lower, "причин") ||
		strings.Contains(lower, "return reason") ||
		strings.Contains(lower, "reason for return")
}

func (p *Plugin) registerBotCommandsBestEffort(ctx context.Context, bot *BotClient) {
	if bot == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cmdCtx, cancel := context.WithTimeout(ctx, setMyCommandsTimeout)
	defer cancel()
	_ = bot.SetMyCommands(cmdCtx, DefaultBotCommands())
}

func (p *Plugin) handleTelegramChatAction(ctx context.Context, raw json.RawMessage) (any, error) {
	params := TelegramChatActionParams{Action: ChatActionTyping}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && string(trimmed) != "null" {
		if err := decodeStrictRPC(raw, &params); err != nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid telegram/chat_action params")
		}
	}
	action, ok := normalizeChatAction(params.Action)
	if !ok {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "unsupported chat action")
	}
	cfg, bot, _, err := p.requireState()
	if err != nil {
		return nil, err
	}
	if err := bot.SendChatAction(ctx, cfg.ChatID, action); err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeUnavailable, err.Error())
	}
	return TelegramChatActionResult{OK: true}, nil
}

func extractActionCardID(ev NotifyEvent) (string, bool) {
	rid := strings.TrimSpace(ev.ReviewID)
	if strings.HasPrefix(rid, "card:") {
		id := strings.TrimPrefix(rid, "card:")
		if cardIDRe.MatchString(id) {
			return id, true
		}
		return "", false
	}
	if (strings.EqualFold(strings.TrimSpace(ev.EventType), "coordinator.card") ||
		strings.EqualFold(strings.TrimSpace(ev.GateLevel), "CARD")) && cardIDRe.MatchString(rid) {
		return rid, true
	}
	return "", false
}

// BuildActionCardKeyboard builds opt-in inline Approve/Dismiss buttons for Coordinator Action Cards.
func BuildActionCardKeyboard(cardID, deepLinkURI string) *InlineKeyboardMarkup {
	id := strings.TrimSpace(cardID)
	if !cardIDRe.MatchString(id) {
		return nil
	}
	prefix := CardCallbackPrefix + id + ":"
	if len(prefix+"dismiss") > maxCallbackDataBytes {
		return nil
	}
	rows := [][]InlineKeyboardButton{
		{{Text: "✅ Принять", CallbackData: prefix + "approve"}, {Text: "❌ Отклонить", CallbackData: prefix + "dismiss"}},
	}
	if safeURL := sanitizeHTTPSLink(deepLinkURI); safeURL != "" {
		rows = append(rows, []InlineKeyboardButton{{Text: "Открыть в Vernier", URL: safeURL}})
	}
	return &InlineKeyboardMarkup{InlineKeyboard: rows}
}

func parseCardCallback(data string) (string, string, bool) {
	if !strings.HasPrefix(data, CardCallbackPrefix) {
		return "", "", false
	}
	parts := strings.Split(strings.TrimPrefix(data, CardCallbackPrefix), ":")
	if len(parts) != 2 || !cardIDRe.MatchString(parts[0]) || (parts[1] != "approve" && parts[1] != "dismiss") {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func (r *InboundRouter) routeCardCallback(ctx context.Context, updateID int64, cb *CallbackQuery, chatID, userID, cardID, action string) (*InboundEvent, error) {
	if !r.CanAcceptRemoteDecision(cb.Message.Chat.Type) {
		if r.bot != nil {
			_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, "Удалённые решения отключены в настройках Vernier")
		}
		return nil, nil
	}
	key := "card:" + cardID
	r.mu.Lock()
	if _, seen := r.seenDecisions[key]; seen {
		r.mu.Unlock()
		if r.bot != nil {
			_ = r.bot.ClearReplyMarkup(ctx, chatID, cb.Message.MessageID)
			_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, "Решение уже обработано")
		}
		return nil, nil
	}
	if len(r.seenOrder) >= defaultSeenDecisionsCap {
		delete(r.seenDecisions, r.seenOrder[0])
		r.seenOrder = r.seenOrder[1:]
	}
	r.seenOrder, r.seenDecisions[key] = append(r.seenOrder, key), struct{}{}
	corr := r.corrMap[cb.Message.MessageID]
	r.mu.Unlock()
	if r.bot != nil {
		_ = r.bot.ClearReplyMarkup(ctx, chatID, cb.Message.MessageID)
		ack := "Принято"
		if action == "dismiss" {
			ack = "Отклонено"
		}
		_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, ack)
	}
	return &InboundEvent{
		Kind:      KindCommand,
		UpdateID:  updateID,
		MessageID: cb.Message.MessageID,
		UserID:    userID,
		ChatID:    chatID,
		TaskKey:   corr.TaskKey,
		ReviewID:  cardID,
		Action:    action,
		Command:   "decide_card",
		Text:      action,
	}, nil
}
