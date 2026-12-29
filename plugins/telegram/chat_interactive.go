package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"vernier/pkg/pluginapi"
)

var (
	chatMdBoldAsteriskRe = regexp.MustCompile(`\*\*([^\n*]+?)\*\*`)
	chatMdBoldUnderRe    = regexp.MustCompile(`__([^\n_]+?)__`)
	chatMdStrikeRe       = regexp.MustCompile(`~~([^\n~]+?)~~`)
	chatMdItalicRe       = regexp.MustCompile(`(^|[^\w*])\*([^\s*\n](?:[^\n*]*[^\s*\n])?)\*([^\w*]|$)`)
	chatMdLinkRe         = regexp.MustCompile(`\[([^\]]+)\]\(([^\s)]+)\)`)
	chatMdInlineCodeRe   = regexp.MustCompile("`([^`\n]+)`")
)

type chatValidatable interface{ Validate() error }

func (p *Plugin) registerChatInteractiveHandlers(srv *pluginapi.Server) error {
	for method, fn := range map[string]pluginapi.HandlerFunc{
		pluginapi.MethodChatPollOnce:    p.handleChatPollOnce,
		pluginapi.MethodChatReply:       p.handleChatReply,
		pluginapi.MethodChatEditMessage: p.handleChatEditMessage,
		pluginapi.MethodChatTyping:      p.handleChatTyping,
		pluginapi.MethodChatAckAction:   p.handleChatAckAction,
	} {
		if err := srv.Handle(method, fn); err != nil {
			return err
		}
	}
	return nil
}

// RenderChatTextToTelegram translates semantic chat.interactive text (plain or markdown)
// into Telegram message text and parse_mode. Vendor markup stays strictly inside the plugin.
func RenderChatTextToTelegram(text string, format pluginapi.ChatTextFormat) (string, string, error) {
	if err := format.Validate(); err != nil {
		return "", "", err
	}
	if format.Normalized() == pluginapi.ChatFormatMarkdown {
		if rendered := RenderMarkdownToTelegramHTML(text); rendered != "" {
			return rendered, ParseModeHTML, nil
		}
		return "", "", fmt.Errorf("%w: rendered text is empty", pluginapi.ErrInvalidChatInteractive)
	}
	if clean := sanitizeMessageText(text); clean != "" {
		return clean, "", nil
	}
	return "", "", fmt.Errorf("%w: text is required", pluginapi.ErrInvalidChatInteractive)
}

// RenderMarkdownToTelegramHTML safely converts semantic Markdown into Telegram HTML
// while escaping all raw HTML tags and unsafe URL schemes.
func RenderMarkdownToTelegramHTML(md string) string {
	clean := sanitizeMessageText(md)
	if clean == "" {
		return ""
	}
	lines := strings.Split(clean, "\n")
	out := make([]string, 0, len(lines))
	var codeLines []string
	inCode := false
	flushCode := func() {
		out = append(out, "<pre><code>"+html.EscapeString(strings.Join(codeLines, "\n"))+"</code></pre>")
		inCode, codeLines = false, nil
	}
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			if !inCode {
				inCode, codeLines = true, codeLines[:0]
			} else {
				flushCode()
			}
			continue
		}
		if inCode {
			codeLines = append(codeLines, line)
		} else {
			out = append(out, renderChatMarkdownLine(line))
		}
	}
	if inCode {
		flushCode()
	}
	return strings.Join(out, "\n")
}

func renderChatMarkdownLine(line string) string {
	trimmed := strings.TrimLeft(line, " \t")
	if hashes := len(trimmed) - len(strings.TrimLeft(trimmed, "#")); hashes > 0 && hashes <= 6 && len(trimmed) > hashes && trimmed[hashes] == ' ' {
		if body := strings.TrimSpace(trimmed[hashes+1:]); body != "" {
			return "<b>" + renderChatMarkdownInline(body) + "</b>"
		}
	}
	if body, ok := strings.CutPrefix(trimmed, "> "); ok && strings.TrimSpace(body) != "" {
		return "<blockquote>" + renderChatMarkdownInline(strings.TrimSpace(body)) + "</blockquote>"
	}
	return renderChatMarkdownInline(line)
}

func renderChatMarkdownInline(raw string) string {
	var placeholders []string
	stash := func(rendered string) string {
		token := "\x00CHPH" + strconv.Itoa(len(placeholders)) + "\x00"
		placeholders = append(placeholders, rendered)
		return token
	}
	withCode := chatMdInlineCodeRe.ReplaceAllStringFunc(raw, func(m string) string {
		return stash("<code>" + html.EscapeString(m[1:len(m)-1]) + "</code>")
	})
	withLinks := chatMdLinkRe.ReplaceAllStringFunc(withCode, func(m string) string {
		if sub := chatMdLinkRe.FindStringSubmatch(m); len(sub) == 3 {
			if safeHref := sanitizeChatHTTPURL(sub[2]); safeHref != "" {
				return stash(`<a href="` + html.EscapeString(safeHref) + `">` + html.EscapeString(sub[1]) + `</a>`)
			}
		}
		return m
	})
	escaped := chatMdBoldUnderRe.ReplaceAllString(chatMdBoldAsteriskRe.ReplaceAllString(html.EscapeString(withLinks), "<b>$1</b>"), "<b>$1</b>")
	escaped = chatMdItalicRe.ReplaceAllString(chatMdStrikeRe.ReplaceAllString(escaped, "<s>$1</s>"), "${1}<i>${2}</i>${3}")
	for i, repl := range placeholders {
		escaped = strings.ReplaceAll(escaped, "\x00CHPH"+strconv.Itoa(i)+"\x00", repl)
	}
	return escaped
}

func sanitizeChatHTTPURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n\x00") {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	return u.String()
}

// ConvertChatButtonsToTelegramMarkup validates semantic ChatButton rows and renders
// a Telegram InlineKeyboardMarkup (enforcing Telegram's 64-byte callback_data limit).
func ConvertChatButtonsToTelegramMarkup(rows [][]pluginapi.ChatButton) (*InlineKeyboardMarkup, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	if err := pluginapi.ValidateChatButtons(rows, maxCallbackDataBytes); err != nil {
		return nil, err
	}
	kb := make([][]InlineKeyboardButton, len(rows))
	for rIdx, row := range rows {
		tgRow := make([]InlineKeyboardButton, len(row))
		for cIdx, btn := range row {
			tgRow[cIdx] = InlineKeyboardButton{Text: strings.TrimSpace(btn.Label), CallbackData: btn.ActionData}
		}
		kb[rIdx] = tgRow
	}
	return &InlineKeyboardMarkup{InlineKeyboard: kb}, nil
}

// InboundEventToChatEvent maps a Telegram InboundEvent to a validated ChatInboundEvent.
func InboundEventToChatEvent(ev InboundEvent) (pluginapi.ChatInboundEvent, error) {
	return inboundEventToChatEvent(ev, "", 0, time.Time{})
}

func inboundEventToChatEvent(ev InboundEvent, rawActionData string, replyToMsgID int64, occurredAt time.Time) (pluginapi.ChatInboundEvent, error) {
	out := pluginapi.ChatInboundEvent{
		EventID: formatOptionalPositiveID(ev.UpdateID), MessageID: formatOptionalPositiveID(ev.MessageID),
		ReplyToMessageID: formatOptionalPositiveID(replyToMsgID), UserID: strings.TrimSpace(ev.UserID),
		ChannelID: strings.TrimSpace(ev.ChatID), ChannelScope: chatScopeFromTelegram(ev.ChatID, ev.ChatType),
		ActionEventID: strings.TrimSpace(ev.CallbackQueryID), TaskKey: strings.TrimSpace(ev.TaskKey),
		QuestionID: strings.TrimSpace(ev.QuestionID), ReviewID: strings.TrimSpace(ev.ReviewID),
		Rev: ev.Rev, Command: strings.TrimSpace(ev.Command), Text: ev.Text, OccurredAt: occurredAt,
	}
	switch ev.Kind {
	case KindDecisionCallback:
		out.Kind, out.Decision, out.ActionData = pluginapi.ChatEventKindDecision, strings.TrimSpace(ev.Action), resolveInboundActionData(ev, rawActionData)
	case KindQuestionCallback:
		out.Kind, out.ActionData = pluginapi.ChatEventKindAction, resolveInboundActionData(ev, rawActionData)
	case KindCommand:
		if out.ActionEventID != "" {
			out.Kind, out.ActionData = pluginapi.ChatEventKindAction, resolveInboundActionData(ev, rawActionData)
		} else {
			out.Kind = pluginapi.ChatEventKindCommand
		}
	case KindTaskPrompt:
		out.Kind = pluginapi.ChatEventKindCommand
		if out.Command == "" {
			out.Command = "task"
		}
	case KindReturnReason:
		out.Kind = pluginapi.ChatEventKindInput
	case KindReply:
		out.Kind = pluginapi.ChatEventKindReply
	case KindCoordinatorChat:
		out.Kind = pluginapi.ChatEventKindMessage
	default:
		return pluginapi.ChatInboundEvent{}, fmt.Errorf("%w: unsupported telegram event kind %q", pluginapi.ErrInvalidChatInteractive, ev.Kind)
	}
	return out, out.Validate()
}

// ChatEventToInboundEvent converts a validated ChatInboundEvent back into a Telegram InboundEvent.
func ChatEventToInboundEvent(ev pluginapi.ChatInboundEvent) (InboundEvent, error) {
	if err := ev.Validate(); err != nil {
		return InboundEvent{}, err
	}
	updateID, _ := strconv.ParseInt(strings.TrimSpace(ev.EventID), 10, 64)
	msgID, _ := strconv.ParseInt(strings.TrimSpace(ev.MessageID), 10, 64)
	out := InboundEvent{
		UpdateID: updateID, MessageID: msgID, CallbackQueryID: ev.ActionEventID,
		UserID: ev.UserID, ChatID: ev.ChannelID, ChatType: string(ev.ChannelScope),
		TaskKey: ev.TaskKey, QuestionID: ev.QuestionID, ReviewID: ev.ReviewID,
		Rev: ev.Rev, Command: ev.Command, Text: ev.Text,
	}
	switch ev.Kind {
	case pluginapi.ChatEventKindDecision:
		out.Kind, out.Action, out.AwaitingReason = KindDecisionCallback, ev.Decision, ev.Decision == pluginapi.ChatDecisionReturn
	case pluginapi.ChatEventKindCommand:
		out.Kind = KindCommand
		if ev.Command == "task" {
			out.Kind = KindTaskPrompt
		}
	case pluginapi.ChatEventKindAction:
		out.Kind, out.Action = KindCommand, ev.ActionData
		if ev.QuestionID != "" || strings.HasPrefix(ev.ActionData, QuestionCallbackPrefix) {
			out.Kind = KindQuestionCallback
		}
	case pluginapi.ChatEventKindInput:
		out.Kind = KindReturnReason
	case pluginapi.ChatEventKindReply:
		out.Kind = KindReply
	case pluginapi.ChatEventKindMessage:
		out.Kind = KindCoordinatorChat
	default:
		return InboundEvent{}, fmt.Errorf("%w: unsupported chat event kind %q", pluginapi.ErrInvalidChatInteractive, ev.Kind)
	}
	return out, nil
}

func resolveInboundActionData(ev InboundEvent, raw string) string {
	if data := strings.TrimSpace(raw); data != "" {
		return data
	}
	switch {
	case ev.Kind == KindDecisionCallback && ev.ReviewID != "" && ev.Rev > 0 && ev.Action != "":
		return CallbackPrefix + ev.ReviewID + ":" + strconv.FormatInt(ev.Rev, 10) + ":" + ev.Action
	case ev.Command == "decide_card" && ev.ReviewID != "" && ev.Action != "":
		return CardCallbackPrefix + ev.ReviewID + ":" + ev.Action
	case ev.Command == "decide_proposal" && ev.LetterID != "" && ev.Rev > 0 && ev.Action != "":
		return ProposalCallbackPrefix + ev.LetterID + ":" + strconv.FormatInt(ev.Rev, 10) + ":" + ev.Action
	case ev.Command == DeveloperCallbackCommandName && strings.HasPrefix(strings.TrimSpace(ev.Action), DeveloperCallbackPrefix):
		return strings.TrimSpace(ev.Action)
	case ev.Command == DeveloperCallbackCommandName && ev.Action != "":
		if target, ok := strings.CutPrefix(strings.TrimSpace(ev.Text), ev.Action+" "); ok && strings.TrimSpace(target) != "" {
			return DeveloperCallbackPrefix + ev.Action + ":" + strings.TrimSpace(target)
		}
		if key := strings.TrimSpace(ev.TaskKey); key != "" {
			return DeveloperCallbackPrefix + ev.Action + ":" + key
		}
		return DeveloperCallbackPrefix + ev.Action
	case ev.Command == WaveCallbackCommandName && ev.Action != "" && ev.Text != "":
		return WaveCallbackPrefix + ev.Action + ":" + ev.Text
	case ev.Command == WaveCallbackCommandName && ev.Action != "":
		return WaveCallbackPrefix + ev.Action
	case ev.Command == MergeCallbackCommandName && ev.Action == "all":
		return MergeCallbackPrefix + "all"
	case ev.Command == MergeCallbackCommandName && ev.TaskKey != "" && ev.Rev > 0:
		return MergeCallbackPrefix + ev.TaskKey + ":" + strconv.FormatInt(ev.Rev, 10)
	case ev.Command == MergeCallbackCommandName && ev.TaskKey != "":
		return MergeCallbackPrefix + ev.TaskKey
	case ev.Command == ReloadCallbackCommandName && ev.Action != "":
		return ReloadCallbackPrefix + ev.Action
	case strings.TrimSpace(ev.Action) != "":
		return strings.TrimSpace(ev.Action)
	default:
		return strings.TrimSpace(ev.Text)
	}
}

func chatScopeFromTelegram(chatID, chatType string) pluginapi.ChatChannelScope {
	if effectiveChatType(chatID, chatType) == "private" {
		return pluginapi.ChatChannelScopePrivate
	}
	return pluginapi.ChatChannelScopeGroup
}

func formatOptionalPositiveID(id int64) string {
	if id <= 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}

func unixTimeUTC(sec int64) time.Time {
	if sec <= 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0).UTC()
}

func parsePositiveChatIDField(field, raw string, required bool) (int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if required {
			return 0, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, field+" is required")
		}
		return 0, nil
	}
	if v, err := strconv.ParseInt(trimmed, 10, 64); err == nil && v > 0 {
		return v, nil
	}
	return 0, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, field+" must be a positive integer")
}

func decodeChatRPCParams(raw json.RawMessage, dst chatValidatable, method string, allowEmpty bool) error {
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && string(trimmed) != "null" {
		if decodeStrictRPC(raw, dst) != nil {
			return pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid "+method+" params")
		}
	} else if !allowEmpty {
		return pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid "+method+" params")
	}
	if err := dst.Validate(); err != nil {
		return pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
	}
	return nil
}

func (p *Plugin) requireChatChannelState(channelID string) (PluginConfig, *BotClient, *InboundRouter, error) {
	cfg, bot, router, err := p.requireState()
	if err != nil {
		return PluginConfig{}, nil, nil, err
	}
	if strings.TrimSpace(channelID) != cfg.ChatID {
		return PluginConfig{}, nil, nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "channel_id does not match configured chat_id")
	}
	return cfg, bot, router, nil
}

func rawJSONHasKey(raw json.RawMessage, key string) bool {
	var fields map[string]json.RawMessage
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || string(trimmed) == "null" || json.Unmarshal(trimmed, &fields) != nil {
		return false
	}
	_, ok := fields[key]
	return ok
}

func hasKnownTelegramCallbackPrefix(data string) bool {
	for _, p := range []string{CallbackPrefix, CardCallbackPrefix, ProposalCallbackPrefix, QuestionCallbackPrefix, WaveCallbackPrefix, MergeCallbackPrefix, ReloadCallbackPrefix, DeveloperCallbackPrefix} {
		if strings.HasPrefix(data, p) {
			return true
		}
	}
	return false
}

func extractTelegramUpdateMeta(upd TelegramUpdate) (string, int64, time.Time) {
	if cb := upd.CallbackQuery; cb != nil {
		var sec int64
		if cb.Message != nil {
			sec = cb.Message.Date
		}
		return cb.Data, 0, unixTimeUTC(sec)
	}
	if m := upd.Message; m != nil {
		var replyTo int64
		if m.ReplyToMessage != nil && m.ReplyToMessage.MessageID > 0 {
			replyTo = m.ReplyToMessage.MessageID
		}
		return "", replyTo, unixTimeUTC(m.Date)
	}
	return "", 0, time.Time{}
}

func buildGenericChatCallbackEvent(router *InboundRouter, upd TelegramUpdate) (*pluginapi.ChatInboundEvent, error) {
	cb := upd.CallbackQuery
	if cb == nil || cb.Message == nil {
		return nil, nil
	}
	data := strings.TrimSpace(cb.Data)
	chatID, userID := strconv.FormatInt(cb.Message.Chat.ID, 10), strconv.FormatInt(cb.From.ID, 10)
	if data == "" || hasKnownTelegramCallbackPrefix(data) || !router.isAuthorized(chatID, userID) || !router.CanAcceptRemoteDecision(cb.Message.Chat.Type) {
		return nil, nil
	}
	ev := pluginapi.ChatInboundEvent{
		Kind: pluginapi.ChatEventKindAction, EventID: formatOptionalPositiveID(upd.UpdateID),
		MessageID: formatOptionalPositiveID(cb.Message.MessageID), UserID: userID, ChannelID: chatID,
		ChannelScope: chatScopeFromTelegram(chatID, cb.Message.Chat.Type), ActionData: data,
		ActionEventID: strings.TrimSpace(cb.ID), OccurredAt: unixTimeUTC(cb.Message.Date),
	}
	return &ev, ev.Validate()
}

func (p *Plugin) handleChatPollOnce(ctx context.Context, raw json.RawMessage) (any, error) {
	var params pluginapi.ChatPollOnceParams
	if err := decodeChatRPCParams(raw, &params, pluginapi.MethodChatPollOnce, true); err != nil {
		return nil, err
	}
	cfg, bot, router, err := p.requireState()
	if err != nil {
		return nil, err
	}
	offset, err := parsePositiveChatIDField("cursor", params.Cursor, false)
	if err != nil {
		return nil, err
	}
	if offset <= 0 {
		offset = router.NextOffset()
	}
	timeoutSec := cfg.PollTimeoutSeconds
	if rawJSONHasKey(raw, "timeout_seconds") {
		timeoutSec = min(params.TimeoutSeconds, 50)
	}
	updates, err := bot.GetUpdates(ctx, offset, timeoutSec)
	if err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeUnavailable, err.Error())
	}
	limit := pluginapi.MaxChatPollLimit
	if params.Limit > 0 && params.Limit < limit {
		limit = params.Limit
	}
	events, err := routeUpdatesToChatEvents(ctx, router, updates, limit)
	if err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInternal, err.Error())
	}
	nextCursor := formatOptionalPositiveID(router.NextOffset())
	if nextCursor == "" {
		nextCursor = strings.TrimSpace(params.Cursor)
	}
	res := pluginapi.ChatPollOnceResult{Events: events, NextCursor: nextCursor}
	if err := res.Validate(); err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInternal, err.Error())
	}
	return res, nil
}

func routeUpdatesToChatEvents(ctx context.Context, router *InboundRouter, updates []TelegramUpdate, limit int) ([]pluginapi.ChatInboundEvent, error) {
	events := make([]pluginapi.ChatInboundEvent, 0, min(len(updates), limit))
	for _, upd := range updates {
		if len(events) >= limit {
			break
		}
		prevNext := router.NextOffset()
		ev, err := router.RouteUpdate(ctx, upd)
		if err != nil {
			return nil, err
		}
		if ev != nil {
			rawAction, replyToID, occurredAt := extractTelegramUpdateMeta(upd)
			chatEv, err := inboundEventToChatEvent(*ev, rawAction, replyToID, occurredAt)
			if err != nil {
				return nil, err
			}
			events = append(events, chatEv)
			continue
		}
		if upd.CallbackQuery != nil && (prevNext == 0 || upd.UpdateID >= prevNext) {
			if genEv, genErr := buildGenericChatCallbackEvent(router, upd); genErr == nil && genEv != nil {
				events = append(events, *genEv)
			}
		}
	}
	return events, nil
}

func (p *Plugin) handleChatReply(ctx context.Context, raw json.RawMessage) (any, error) {
	var params pluginapi.ChatReplyParams
	if err := decodeChatRPCParams(raw, &params, pluginapi.MethodChatReply, false); err != nil {
		return nil, err
	}
	cfg, bot, router, err := p.requireChatChannelState(params.ChannelID)
	if err != nil {
		return nil, err
	}
	replyToID, err := parsePositiveChatIDField("reply_to_message_id", params.ReplyToMessageID, false)
	if err != nil {
		return nil, err
	}
	renderedText, parseMode, markup, err := prepareChatOutboundPayload(params.Text, params.Format, params.Buttons, maxReplyTotalRunes)
	if err != nil {
		return nil, err
	}
	msgID, err := bot.SendMessage(ctx, SendMessageParams{
		ChatID: cfg.ChatID, Text: renderedText, ParseMode: parseMode,
		ReplyToMessageID: replyToID, ReplyMarkup: markup, DisableWebPagePreview: true,
	})
	if err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeUnavailable, err.Error())
	}
	trackChatReplyCorrelation(router, msgID, params)
	return pluginapi.ChatReplyResult{MessageID: strconv.FormatInt(msgID, 10), Delivered: true}, nil
}

func prepareChatOutboundPayload(text string, format pluginapi.ChatTextFormat, buttons [][]pluginapi.ChatButton, maxRunes int) (string, string, *InlineKeyboardMarkup, error) {
	renderedText, parseMode, err := RenderChatTextToTelegram(text, format)
	if err != nil {
		return "", "", nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
	}
	markup, err := ConvertChatButtonsToTelegramMarkup(buttons)
	if err != nil {
		return "", "", nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
	}
	return clampRunes(renderedText, maxRunes), parseMode, markup, nil
}

func trackChatReplyCorrelation(router *InboundRouter, msgID int64, params pluginapi.ChatReplyParams) {
	corrID, reviewID := sanitizeSingleLine(params.CorrelationID), sanitizeSingleLine(params.ReviewID)
	awaiting := strings.TrimSpace(params.AwaitingInputKind) != ""
	if corrID == "" && reviewID == "" && !awaiting {
		return
	}
	entry := CorrelationEntry{MessageID: msgID, ReviewID: reviewID, Rev: params.Rev, AwaitingReturnReason: awaiting}
	left, right, hasColon := strings.Cut(corrID, ":")
	switch {
	case taskKeyRe.MatchString(corrID):
		entry.TaskKey = strings.ToUpper(corrID)
	case hasColon && taskKeyRe.MatchString(left):
		entry.TaskKey, entry.QuestionID = strings.ToUpper(left), sanitizeSingleLine(right)
	case hasColon && left == "question":
		entry.QuestionID = sanitizeSingleLine(right)
	case corrID != "":
		entry.QuestionID = corrID
	}
	router.TrackMessage(entry)
}

func (p *Plugin) handleChatEditMessage(ctx context.Context, raw json.RawMessage) (any, error) {
	var params pluginapi.ChatEditMessageParams
	if err := decodeChatRPCParams(raw, &params, pluginapi.MethodChatEditMessage, false); err != nil {
		return nil, err
	}
	cfg, bot, _, err := p.requireChatChannelState(params.ChannelID)
	if err != nil {
		return nil, err
	}
	msgID, err := parsePositiveChatIDField("message_id", params.MessageID, true)
	if err != nil {
		return nil, err
	}
	renderedText, parseMode, markup, err := prepareChatOutboundPayload(params.Text, params.Format, params.Buttons, maxMessageRunes)
	if err != nil {
		return nil, err
	}
	notMod, err := bot.EditMessageText(ctx, cfg.ChatID, msgID, renderedText, parseMode, markup, true)
	if err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeUnavailable, err.Error())
	}
	return pluginapi.ChatEditMessageResult{MessageID: strconv.FormatInt(msgID, 10), Edited: !notMod}, nil
}

func (p *Plugin) handleChatTyping(ctx context.Context, raw json.RawMessage) (any, error) {
	var params pluginapi.ChatTypingParams
	if err := decodeChatRPCParams(raw, &params, pluginapi.MethodChatTyping, false); err != nil {
		return nil, err
	}
	cfg, bot, _, err := p.requireChatChannelState(params.ChannelID)
	if err != nil {
		return nil, err
	}
	if err := bot.SendChatAction(ctx, cfg.ChatID, params.EffectiveAction()); err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeUnavailable, err.Error())
	}
	return pluginapi.ChatTypingResult{OK: true}, nil
}

func (p *Plugin) handleChatAckAction(ctx context.Context, raw json.RawMessage) (any, error) {
	var params pluginapi.ChatAckActionParams
	if err := decodeChatRPCParams(raw, &params, pluginapi.MethodChatAckAction, false); err != nil {
		return nil, err
	}
	msgID, err := parsePositiveChatIDField("message_id", params.MessageID, false)
	if err != nil {
		return nil, err
	}
	_, _, router, err := p.requireState()
	if err != nil {
		return nil, err
	}
	router.AckCallback(ctx, TelegramAckCallbackParams{
		CallbackQueryID: params.ActionEventID, MessageID: msgID, DecisionKey: params.DecisionKey,
		Accepted: params.Accepted, AckText: params.AckText,
		AwaitingReason: strings.TrimSpace(params.AwaitingInputKind) != "",
		ReviewID:       params.ReviewID, Rev: params.Rev,
	})
	return pluginapi.ChatAckActionResult{OK: true}, nil
}
