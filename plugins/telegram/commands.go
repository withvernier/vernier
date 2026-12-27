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
	MethodTelegramChatAction  = "telegram/chat_action"
	MethodTelegramAckCallback = "telegram/ack_callback"
	ChatActionTyping          = "typing"
	ParseModeHTML             = "HTML"
	CardCallbackPrefix        = "c:"

	maxReplyTotalRunes   = 10 * maxMessageRunes
	setMyCommandsTimeout = 3 * time.Second
)

type (
	// TelegramAckCallbackParams carries parameters for telegram/ack_callback.
	TelegramAckCallbackParams struct {
		CallbackQueryID string `json:"callback_query_id"`
		MessageID       int64  `json:"message_id,omitempty"`
		DecisionKey     string `json:"decision_key,omitempty"`
		Accepted        bool   `json:"accepted"`
		AckText         string `json:"ack_text,omitempty"`
		AwaitingReason  bool   `json:"awaiting_reason,omitempty"`
		ReviewID        string `json:"review_id,omitempty"`
		Rev             int64  `json:"rev,omitempty"`
	}
	// TelegramAckCallbackResult reports completion of telegram/ack_callback.
	TelegramAckCallbackResult struct {
		OK bool `json:"ok"`
	}
	// BotCommand represents a Telegram Bot API slash command menu item.
	BotCommand struct {
		Command     string `json:"command"`
		Description string `json:"description"`
	}
	// TelegramChatActionParams configures the telegram/chat_action JSON-RPC method.
	TelegramChatActionParams struct {
		Action string `json:"action"`
	}
	// TelegramChatActionResult reports completion of telegram/chat_action.
	TelegramChatActionResult struct {
		OK bool `json:"ok"`
	}
)

var (
	botCommandNameRe  = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
	cardIDRe          = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)
	telegramHTMLTagRe = regexp.MustCompile(`(?i)</?(?:b|strong|i|em|u|ins|s|strike|del|code|pre|blockquote|tg-spoiler|a)(?:\s+[^>]*)?>`)
	watchTaskKeyRe    = regexp.MustCompile(`^[A-Z][A-Z0-9]*-[1-9][0-9]*$`)
	fallbackReviewRe  = regexp.MustCompile(`(?i)\breview\s*#([1-9][0-9]*)\b`)
	fallbackRevRe     = regexp.MustCompile(`(?i)\brev[:#\s]+([1-9][0-9]*)\b`)
	fallbackQuestRe   = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_])(?i:вопрос|question)\s*#([A-Za-z0-9._-]{1,32})`)
)

// DefaultBotCommands returns the standard Vernier Telegram command menu.
func DefaultBotCommands() []BotCommand {
	return []BotCommand{
		{Command: "status", Description: "Статус смены и активных задач"}, {Command: "pending", Description: "Ожидающие решения и вопросы"},
		WaveBotCommand(), MergeBotCommand(), ReloadBotCommand(), DeveloperBotCommand(),
		{Command: "task", Description: "Создать задачу: /task <описание>"}, {Command: "watch", Description: "Подписаться на задачу: /watch [TASK-N]"},
		{Command: "unwatch", Description: "Отписаться от задачи: /unwatch TASK-N"}, {Command: "stop", Description: "Остановить задачу: /stop TASK-N"},
		{Command: "pause", Description: "Приостановить автозапуск новых задач"}, {Command: "resume", Description: "Возобновить работу смены"},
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
	return c.callJSON(ctx, "sendChatAction", map[string]any{"chat_id": cid, "action": act}, nil, c.timeout)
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
		payload["text"], msg = stripHTMLFallback(text), Message{}
		err = c.callJSON(ctx, "sendMessage", payload, &msg, c.timeout)
	}
	if err != nil || msg.MessageID <= 0 {
		if err != nil {
			return 0, err
		}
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
	for minCut := max(1, maxRunes/2); len(rem) > 0; {
		if len(rem) <= maxRunes {
			if tail := strings.TrimSpace(string(rem)); tail != "" {
				chunks = append(chunks, tail)
			}
			break
		}
		cut, splitOnSpace := findChunkCut(rem, maxRunes, minCut)
		if part := strings.TrimSpace(string(rem[:cut])); part != "" {
			chunks = append(chunks, part)
		}
		for rem = rem[cut:]; splitOnSpace && len(rem) > 0 && unicode.IsSpace(rem[0]); rem = rem[1:] {
		}
	}
	return chunks
}

func findChunkCut(rem []rune, maxRunes, minCut int) (int, bool) {
	spaceCut := -1
	for i := min(maxRunes, len(rem)-1); i >= minCut; i-- {
		if rem[i] == '\n' {
			return i, true
		}
		if spaceCut < 0 && (rem[i] == ' ' || rem[i] == '\t') {
			spaceCut = i
		}
	}
	if spaceCut >= 0 {
		return spaceCut, true
	}
	return maxRunes, false
}

// FormatHTMLNotifyMessage formats a Vernier notification with safely escaped
// Telegram HTML markup while respecting redaction_mode.
func FormatHTMLNotifyMessage(ev NotifyEvent, redactionMode string) string {
	return FormatHTMLNotifyPayload(NotifySendPayload{NotifyEvent: ev}, redactionMode)
}
func joinNonEmptyLines(parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "\n")
}
func isCompletionNotifyEvent(ev NotifyEvent) bool {
	if isActionCardEvent(ev) {
		return false
	}
	evType := strings.ToLower(strings.TrimSpace(ev.EventType))
	return evType == "shift.summary" || evType == "merge_completed" || evType == "merge.completed" || strings.EqualFold(strings.TrimSpace(ev.GateLevel), "MERGE")
}
func formatCompletionHTMLNotifyMessage(ev NotifyEvent, details NotifyDetails, redactionMode string) string {
	taskKey, linkLine := sanitizeSingleLine(ev.TaskKey), formatHTMLDeepLink(ev.DeepLinkURI)
	if strings.TrimSpace(redactionMode) == RedactionMetadataOnly {
		header := "✅ <b>Сводка смены</b>"
		if taskKey != "" {
			header = "✅ <b>" + html.EscapeString(taskKey) + "</b>"
		} else if !strings.EqualFold(strings.TrimSpace(ev.EventType), "shift.summary") {
			header = "✅ <b>Слияние завершено</b>"
		}
		return joinNonEmptyLines(header, linkLine)
	}
	rawTitle := sanitizeSingleLine(ev.Title)
	displayTitle := trimCompletionTitlePrefix(rawTitle, taskKey)
	header := "✅ <b>Сводка смены</b>"
	switch {
	case taskKey != "" && displayTitle != "":
		header = "✅ <b>" + html.EscapeString(taskKey) + "</b> — " + html.EscapeString(displayTitle)
	case taskKey != "":
		header = "✅ <b>" + html.EscapeString(taskKey) + "</b>"
	case displayTitle != "":
		header = "✅ <b>" + html.EscapeString(displayTitle) + "</b>"
	}
	lines, summary := []string{header}, sanitizeMessageText(ev.Summary)
	if summary != "" && !isDuplicateNotifySummary(rawTitle, summary) && !isDuplicateNotifySummary(displayTitle, summary) {
		lines = append(lines, html.EscapeString(summary))
	}
	return joinNonEmptyLines(append(append(lines, formatNotifyDetailLinesHTML(rawTitle, summary, details)...), linkLine)...)
}
func trimCompletionTitlePrefix(title, taskKey string) string {
	t := strings.TrimSpace(strings.TrimPrefix(title, "✅"))
	if t == "" || taskKey == "" || len(t) < len(taskKey) || !strings.EqualFold(t[:len(taskKey)], taskKey) {
		return t
	}
	rest := t[len(taskKey):]
	if rest == "" {
		return ""
	}
	if r := []rune(rest)[0]; unicode.IsSpace(r) || strings.ContainsRune(":-—–·", r) {
		return strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(rest), ":-—–·"))
	}
	return t
}
func formatNotifyHTMLHeader(ev NotifyEvent) string {
	if isActionCardEvent(ev) {
		return formatActionCardHTMLHeader(ev)
	}
	if clean, ok := formatCleanA2Header(ev, true); ok {
		return clean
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
	if strings.EqualFold(strings.TrimSpace(ev.GateLevel), "CARD") || strings.EqualFold(strings.TrimSpace(ev.EventType), "coordinator.card") {
		return true
	}
	_, ok := extractActionCardID(ev)
	return ok
}
func isDuplicateNotifySummary(title, summary string) bool {
	return title != "" && summary != "" && strings.EqualFold(sanitizeSingleLine(summary), title)
}
func formatActionCardHeader(ev NotifyEvent, asHTML bool) string {
	head := "📋 Карточка Координатора"
	if cardID, ok := extractActionCardID(ev); ok {
		head += " #" + cardID
	}
	taskKey := sanitizeSingleLine(ev.TaskKey)
	if !asHTML {
		if taskKey != "" {
			return head + " · " + taskKey
		}
		return head
	}
	if taskKey != "" {
		return "<b>" + html.EscapeString(head) + "</b> · <code>" + html.EscapeString(taskKey) + "</code>"
	}
	return "<b>" + html.EscapeString(head) + "</b>"
}
func formatActionCardHTMLHeader(ev NotifyEvent) string  { return formatActionCardHeader(ev, true) }
func formatActionCardPlainHeader(ev NotifyEvent) string { return formatActionCardHeader(ev, false) }
func formatHTMLDeepLink(raw string) string {
	if escaped := html.EscapeString(sanitizeHTTPSLink(raw)); escaped != "" {
		return `<a href="` + escaped + `">` + escaped + `</a>`
	}
	return html.EscapeString(sanitizeSingleLine(raw))
}
func normalizeParseMode(raw string) (string, bool) {
	mode := strings.ToUpper(strings.TrimSpace(raw))
	return mode, mode == "" || mode == ParseModeHTML
}
func normalizeChatAction(raw string) (string, bool) {
	switch act := strings.ToLower(strings.TrimSpace(raw)); act {
	case "":
		return ChatActionTyping, true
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
	return strings.Contains(lower, "parse entities") || strings.Contains(lower, "entity") || strings.Contains(lower, "tag") || strings.Contains(lower, "html")
}
func stripHTMLFallback(raw string) string {
	if clean := sanitizeMessageText(html.UnescapeString(telegramHTMLTagRe.ReplaceAllString(raw, ""))); clean != "" {
		return clean
	}
	return sanitizeMessageText(raw)
}

func parseSlashCommand(updateID, msgID int64, userID, chatID, text string, customKeyRe ...*regexp.Regexp) *InboundEvent {
	if !strings.HasPrefix(text, "/") {
		return nil
	}
	keyRe := taskKeyRe
	if len(customKeyRe) > 0 && customKeyRe[0] != nil {
		keyRe = customKeyRe[0]
	}
	cmd, arg := splitSlashToken(text)
	cmd, _, _ = strings.Cut(strings.ToLower(cmd), "@")
	ev := &InboundEvent{UpdateID: updateID, MessageID: msgID, UserID: userID, ChatID: chatID}
	switch cmd {
	case "/start", "/help", "/status", "/pending", "/wave", "/pause", "/resume":
		ev.Kind, ev.Command, ev.Text = KindCommand, strings.TrimPrefix(cmd, "/"), arg
		return ev
	case "/stop":
		if key := strings.ToUpper(arg); keyRe.MatchString(key) {
			ev.Kind, ev.Command, ev.TaskKey = KindCommand, "stop", key
			return ev
		}
	case "/task":
		if arg != "" {
			ev.Kind, ev.Command, ev.Text = KindTaskPrompt, "task", arg
			if key := strings.ToUpper(arg); keyRe.MatchString(key) {
				ev.TaskKey = key
			}
			return ev
		}
	case "/watch", "/unwatch":
		return parseWatchSlash(ev, strings.TrimPrefix(cmd, "/"), arg, cmd == "/watch")
	case "/merge", "/reload":
		return parseMergeReloadSlash(ev, cmd, arg)
	case "/developer":
		return parseDeveloperSlash(ev, arg)
	}
	return nil
}
func parseWatchSlash(ev *InboundEvent, command, arg string, allowEmpty bool) *InboundEvent {
	trimmed := strings.TrimSpace(arg)
	if trimmed == "" && allowEmpty {
		ev.Kind, ev.Command = KindCommand, command
		return ev
	}
	if key := strings.ToUpper(trimmed); watchTaskKeyRe.MatchString(key) {
		ev.Kind, ev.Command, ev.TaskKey = KindCommand, command, key
		return ev
	}
	return nil
}
func extractFallbackCorrelation(replyText string, customTaskRe ...*regexp.Regexp) (CorrelationEntry, bool) {
	clean := sanitizeMessageText(replyText)
	if clean == "" {
		return CorrelationEntry{}, false
	}
	taskRe := fallbackTaskRe
	if len(customTaskRe) > 0 && customTaskRe[0] != nil {
		taskRe = customTaskRe[0]
	}
	var entry CorrelationEntry
	if m := taskRe.FindStringSubmatch(clean); len(m) == 2 {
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
	if m := fallbackQuestRe.FindStringSubmatch(clean); entry.TaskKey != "" && len(m) == 2 {
		entry.QuestionID = m[1]
		return entry, true
	}
	return CorrelationEntry{}, false
}

func isReturnReasonPrompt(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "возврат") || strings.Contains(lower, "причин") || strings.Contains(lower, "return reason") || strings.Contains(lower, "reason for return")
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
	if id, ok := strings.CutPrefix(rid, "card:"); ok {
		return id, cardIDRe.MatchString(id)
	}
	if (strings.EqualFold(strings.TrimSpace(ev.EventType), "coordinator.card") || strings.EqualFold(strings.TrimSpace(ev.GateLevel), "CARD")) && cardIDRe.MatchString(rid) {
		return rid, true
	}
	return "", false
}

// BuildActionCardKeyboard builds opt-in inline Approve/Dismiss buttons for Coordinator Action Cards.
func BuildActionCardKeyboard(cardID, deepLinkURI string) *InlineKeyboardMarkup {
	id := strings.TrimSpace(cardID)
	prefix := CardCallbackPrefix + id + ":"
	if !cardIDRe.MatchString(id) || len(prefix+"dismiss") > maxCallbackDataBytes {
		return nil
	}
	rows := [][]InlineKeyboardButton{{{Text: "✅ Принять", CallbackData: prefix + "approve"}, {Text: "❌ Отклонить", CallbackData: prefix + "dismiss"}}}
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
func (r *InboundRouter) markDecisionSeenLocked(key string) {
	if _, exists := r.seenDecisions[key]; key == "" || exists {
		return
	}
	if len(r.seenOrder) >= defaultSeenDecisionsCap {
		delete(r.seenDecisions, r.seenOrder[0])
		r.seenOrder = r.seenOrder[1:]
	}
	r.seenOrder, r.seenDecisions[key] = append(r.seenOrder, key), struct{}{}
}
func parseProposalCallback(data string) (string, int64, string, bool) {
	if len(data) > maxCallbackDataBytes || !strings.HasPrefix(data, ProposalCallbackPrefix) {
		return "", 0, "", false
	}
	parts := strings.Split(strings.TrimPrefix(data, ProposalCallbackPrefix), ":")
	if len(parts) != 3 || !cardIDRe.MatchString(parts[0]) || (parts[2] != "take" && parts[2] != "dismiss") {
		return "", 0, "", false
	}
	rev, err := strconv.ParseInt(parts[1], 10, 64)
	return parts[0], rev, parts[2], err == nil && rev > 0
}
func selectNotifyKeyboardWithProposal(ev NotifyEvent, cfg PluginConfig, router *InboundRouter) *InlineKeyboardMarkup {
	if kb := selectNotifyKeyboard(ev, cfg, router); kb != nil {
		return kb
	}
	if !router.CanAcceptRemoteDecision(effectiveChatType(cfg.ChatID, ev.ChatType)) || !isProposalNotifyEvent(ev) || ev.Rev <= 0 {
		return nil
	}
	return BuildProposalKeyboard(ev.LetterID, ev.Rev, ev.DeepLinkURI)
}
func (r *InboundRouter) routeRemoteActionCallback(ctx context.Context, cb *CallbackQuery, chatID, key, ack string) (CorrelationEntry, bool) {
	if !r.CanAcceptRemoteDecision(cb.Message.Chat.Type) {
		if r.bot != nil {
			_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, "Удалённые решения отключены в настройках Vernier")
		}
		return CorrelationEntry{}, false
	}
	r.mu.Lock()
	if _, seen := r.seenDecisions[key]; seen {
		r.mu.Unlock()
		if r.bot != nil {
			_ = r.bot.ClearReplyMarkup(ctx, chatID, cb.Message.MessageID)
			_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, "Решение уже обработано")
		}
		return CorrelationEntry{}, false
	}
	if !r.deferCallbackAck {
		r.markDecisionSeenLocked(key)
	}
	corr := r.corrMap[cb.Message.MessageID]
	r.mu.Unlock()
	if !r.deferCallbackAck && r.bot != nil {
		_ = r.bot.ClearReplyMarkup(ctx, chatID, cb.Message.MessageID)
		_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, ack)
	}
	return corr, true
}
func (r *InboundRouter) routeCardCallback(ctx context.Context, updateID int64, cb *CallbackQuery, chatID, userID, cardID, action string) (*InboundEvent, error) {
	ack := map[bool]string{true: "Отклонено", false: "Принято"}[action == "dismiss"]
	corr, ok := r.routeRemoteActionCallback(ctx, cb, chatID, "card:"+cardID, ack)
	if !ok {
		return nil, nil
	}
	return &InboundEvent{Kind: KindCommand, UpdateID: updateID, MessageID: cb.Message.MessageID, CallbackQueryID: cb.ID, UserID: userID, ChatID: chatID, ChatType: cb.Message.Chat.Type, TaskKey: corr.TaskKey, ReviewID: cardID, Action: action, Command: "decide_card", Text: action}, nil
}
func (r *InboundRouter) routeProposalCallback(ctx context.Context, updateID int64, cb *CallbackQuery, chatID, userID, letterID string, rev int64, action string) (*InboundEvent, error) {
	ack := map[bool]string{true: "Отклонено", false: "Принято в работу"}[action == "dismiss"]
	corr, ok := r.routeRemoteActionCallback(ctx, cb, chatID, ProposalCallbackPrefix+letterID, ack)
	if !ok {
		return nil, nil
	}
	return &InboundEvent{Kind: KindCommand, UpdateID: updateID, MessageID: cb.Message.MessageID, CallbackQueryID: cb.ID, CallbackData: cb.Data, UserID: userID, ChatID: chatID, ChatType: cb.Message.Chat.Type, TaskKey: corr.TaskKey, LetterID: letterID, Rev: rev, Action: action, Command: "decide_proposal", Text: action}, nil
}

// AckCallback finalizes a deferred callback query after Desk responds.
func (r *InboundRouter) AckCallback(ctx context.Context, p TelegramAckCallbackParams) {
	if r == nil {
		return
	}
	cbID, ack := strings.TrimSpace(p.CallbackQueryID), strings.TrimSpace(p.AckText)
	if !p.Accepted {
		if r.bot != nil && cbID != "" {
			if ack == "" {
				ack = "Не удалось применить решение"
			}
			_ = r.bot.AnswerCallbackQuery(ctx, cbID, ack)
		}
		return
	}
	decisionKey := strings.TrimSpace(p.DecisionKey)
	r.mu.Lock()
	r.markDecisionSeenLocked(decisionKey)
	if p.AwaitingReason && p.MessageID > 0 {
		corr := r.corrMap[p.MessageID]
		corr.MessageID, corr.ReviewID, corr.Rev, corr.AwaitingReturnReason = p.MessageID, strings.TrimSpace(p.ReviewID), p.Rev, true
		r.trackMessageLocked(corr)
		r.pendingReturnMsgID = p.MessageID
	}
	r.mu.Unlock()
	if r.bot != nil {
		if p.MessageID > 0 && (decisionKey != "" || p.AwaitingReason) {
			_ = r.bot.ClearReplyMarkup(ctx, r.cfg.ChatID, p.MessageID)
		}
		if cbID != "" {
			_ = r.bot.AnswerCallbackQuery(ctx, cbID, ack)
		}
	}
}
func (p *Plugin) handleTelegramAckCallback(ctx context.Context, raw json.RawMessage) (any, error) {
	var params TelegramAckCallbackParams
	if err := decodeStrictRPC(raw, &params); err != nil || strings.TrimSpace(params.CallbackQueryID) == "" {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid telegram/ack_callback params")
	}
	_, _, router, err := p.requireState()
	if err != nil {
		return nil, err
	}
	router.AckCallback(ctx, params)
	return TelegramAckCallbackResult{OK: true}, nil
}
