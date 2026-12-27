package telegram

import (
	"context"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
)

const (
	// KindQuestionCallback is the InboundEvent kind for inline A1 question option callbacks.
	KindQuestionCallback = "question_callback"
	// QuestionCallbackPrefix is the callback_data prefix for A1 question option buttons.
	QuestionCallbackPrefix = "q:"

	questionAnswerCommand  = "answer_question"
	questionSwipeHint      = "↩️ Свайп-ответ для своего текста"
	maxQuestionOptions     = 8
	maxQuestionOptionRunes = 120
	maxQuestionButtonRunes = 48
	maxQuestionBodyRunes   = 1500
)

var (
	questionDisplayIDRe  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,32}$`)
	questionCallbackIDRe = regexp.MustCompile(`^[1-9][0-9]*$`)
)

func isQuestionNotifyEvent(ev NotifyEvent) bool {
	if isActionCardEvent(ev) || isCompletionNotifyEvent(ev) {
		return false
	}
	if strings.TrimSpace(ev.ReviewID) != "" {
		return false
	}
	return questionDisplayIDRe.MatchString(strings.TrimSpace(ev.QuestionID))
}

func sanitizeQuestionOptions(raw []string, recommended int) ([]string, int) {
	if len(raw) == 0 {
		return nil, 0
	}
	opts := make([]string, 0, min(len(raw), maxQuestionOptions))
	mappedRec := 0
	for i, item := range raw {
		if len(opts) >= maxQuestionOptions {
			break
		}
		clean := clampRunes(sanitizeSingleLine(item), maxQuestionOptionRunes)
		if clean == "" {
			continue
		}
		opts = append(opts, clean)
		if recommended == i+1 {
			mappedRec = len(opts)
		}
	}
	if len(opts) == 0 {
		return nil, 0
	}
	return opts, mappedRec
}

func formatQuestionHeader(ev NotifyEvent, asHTML bool) string {
	qid := strings.TrimSpace(ev.QuestionID)
	taskKey := sanitizeSingleLine(ev.TaskKey)
	if !asHTML {
		head := "💬 Вопрос #" + qid
		if taskKey != "" {
			return head + " · " + taskKey
		}
		return head
	}
	out := "💬 <b>Вопрос #" + html.EscapeString(qid) + "</b>"
	if taskKey != "" {
		out += " · <code>" + html.EscapeString(taskKey) + "</code>"
	}
	return out
}

func formatQuestionHTMLNotifyMessage(ev NotifyEvent, redactionMode string) string {
	header := formatQuestionHeader(ev, true)
	hintLine := "<i>" + questionSwipeHint + "</i>"
	linkLine := formatHTMLDeepLink(ev.DeepLinkURI)
	if strings.TrimSpace(redactionMode) == RedactionMetadataOnly {
		return joinNonEmptyLines(header, hintLine, linkLine)
	}
	lines := []string{header}
	title := sanitizeSingleLine(ev.Title)
	if title != "" {
		lines = append(lines, "<b>"+html.EscapeString(title)+"</b>")
	}
	if body := clampRunes(sanitizeMessageText(ev.Summary), maxQuestionBodyRunes); body != "" && !isDuplicateNotifySummary(title, body) {
		lines = append(lines, html.EscapeString(body))
	}
	if opts, rec := sanitizeQuestionOptions(ev.Options, ev.Recommended); len(opts) > 0 {
		optLines := make([]string, 0, len(opts))
		for i, opt := range opts {
			idx := i + 1
			escaped := html.EscapeString(opt)
			if idx == rec {
				optLines = append(optLines, fmt.Sprintf("%d. ⭐ <b>%s</b> <i>(рекомендуется)</i>", idx, escaped))
			} else {
				optLines = append(optLines, fmt.Sprintf("%d. %s", idx, escaped))
			}
		}
		lines = append(lines, strings.Join(optLines, "\n"))
	}
	lines = append(lines, hintLine, linkLine)
	return joinNonEmptyLines(lines...)
}

func formatQuestionPlainNotifyMessage(ev NotifyEvent, redactionMode string) string {
	header := formatQuestionHeader(ev, false)
	deepLink := sanitizeSingleLine(ev.DeepLinkURI)
	if strings.TrimSpace(redactionMode) == RedactionMetadataOnly {
		return clampRunes(joinNonEmptyLines(header, questionSwipeHint, deepLink), maxMessageRunes)
	}
	lines := []string{header}
	title := sanitizeSingleLine(ev.Title)
	if title != "" {
		lines = append(lines, title)
	}
	if body := clampRunes(sanitizeMessageText(ev.Summary), maxQuestionBodyRunes); body != "" && !isDuplicateNotifySummary(title, body) {
		lines = append(lines, body)
	}
	if opts, rec := sanitizeQuestionOptions(ev.Options, ev.Recommended); len(opts) > 0 {
		optLines := make([]string, 0, len(opts))
		for i, opt := range opts {
			idx := i + 1
			if idx == rec {
				optLines = append(optLines, fmt.Sprintf("%d. ⭐ %s (рекомендуется)", idx, opt))
			} else {
				optLines = append(optLines, fmt.Sprintf("%d. %s", idx, opt))
			}
		}
		lines = append(lines, strings.Join(optLines, "\n"))
	}
	lines = append(lines, questionSwipeHint, deepLink)
	return clampRunes(joinNonEmptyLines(lines...), maxMessageRunes)
}

// BuildQuestionOptionsKeyboard builds inline option buttons for an A1 question
// while strictly enforcing Telegram's 64-byte callback_data limit.
func BuildQuestionOptionsKeyboard(questionID string, options []string, recommended int, deepLinkURI string) *InlineKeyboardMarkup {
	qid := strings.TrimSpace(questionID)
	if !questionCallbackIDRe.MatchString(qid) {
		return nil
	}
	opts, rec := sanitizeQuestionOptions(options, recommended)
	if len(opts) == 0 {
		return nil
	}
	rows := make([][]InlineKeyboardButton, 0, len(opts)+1)
	for i, opt := range opts {
		idx := i + 1
		cbData := QuestionCallbackPrefix + qid + ":" + strconv.Itoa(idx)
		if len(cbData) > maxCallbackDataBytes {
			return nil
		}
		label := formatQuestionButtonLabel(idx, opt, idx == rec)
		rows = append(rows, []InlineKeyboardButton{{Text: label, CallbackData: cbData}})
	}
	if safeURL := sanitizeHTTPSLink(deepLinkURI); safeURL != "" {
		rows = append(rows, []InlineKeyboardButton{{Text: "Открыть в Vernier", URL: safeURL}})
	}
	return &InlineKeyboardMarkup{InlineKeyboard: rows}
}

func formatQuestionButtonLabel(idx int, opt string, recommended bool) string {
	prefix := fmt.Sprintf("%d. ", idx)
	if recommended {
		prefix = fmt.Sprintf("⭐ %d. ", idx)
	}
	runes := []rune(opt)
	budget := maxQuestionButtonRunes - len([]rune(prefix))
	if budget < 4 {
		budget = 4
	}
	if len(runes) > budget {
		return prefix + strings.TrimSpace(string(runes[:budget-1])) + "…"
	}
	return prefix + opt
}

// ParseQuestionCallback parses callback_data of the form q:<question_id>:<idx>,
// enforcing the 64-byte Telegram callback_data limit and valid 1..8 option index.
func ParseQuestionCallback(data string) (string, int, bool) {
	if len(data) > maxCallbackDataBytes || !strings.HasPrefix(data, QuestionCallbackPrefix) {
		return "", 0, false
	}
	parts := strings.Split(strings.TrimPrefix(data, QuestionCallbackPrefix), ":")
	if len(parts) != 2 || !questionCallbackIDRe.MatchString(parts[0]) {
		return "", 0, false
	}
	if len(parts[1]) == 0 || parts[1][0] == '0' {
		return "", 0, false
	}
	idx, err := strconv.Atoi(parts[1])
	if err != nil || idx < 1 || idx > maxQuestionOptions {
		return "", 0, false
	}
	return parts[0], idx, true
}

func effectiveChatType(chatID, explicit string) string {
	if strings.HasPrefix(strings.TrimSpace(chatID), "-") {
		return "group"
	}
	if t := strings.TrimSpace(explicit); t != "" {
		return t
	}
	return "private"
}

func selectNotifyKeyboard(ev NotifyEvent, cfg PluginConfig, router *InboundRouter) *InlineKeyboardMarkup {
	if !router.CanAcceptRemoteDecision(effectiveChatType(cfg.ChatID, ev.ChatType)) {
		return nil
	}
	if cardID, ok := extractActionCardID(ev); ok {
		return BuildActionCardKeyboard(cardID, ev.DeepLinkURI)
	}
	if isQuestionNotifyEvent(ev) {
		if strings.TrimSpace(cfg.RedactionMode) == RedactionMetadataOnly {
			return nil
		}
		return BuildQuestionOptionsKeyboard(ev.QuestionID, ev.Options, ev.Recommended, ev.DeepLinkURI)
	}
	if ev.EventType == "decision.blocked" && ev.ReviewID != "" && ev.Rev > 0 {
		return BuildDecisionKeyboard(ev.ReviewID, ev.Rev, ev.DeepLinkURI)
	}
	return nil
}

func (r *InboundRouter) routeQuestionCallback(ctx context.Context, updateID int64, cb *CallbackQuery, chatID, userID, questionID string, optionIdx int) (*InboundEvent, error) {
	if !r.CanAcceptRemoteDecision(cb.Message.Chat.Type) {
		if r.bot != nil {
			_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, "Удалённые решения отключены в настройках Vernier")
		}
		return nil, nil
	}
	key := QuestionCallbackPrefix + questionID
	r.mu.Lock()
	if _, seen := r.seenDecisions[key]; seen {
		r.mu.Unlock()
		if r.bot != nil {
			_ = r.bot.ClearReplyMarkup(ctx, chatID, cb.Message.MessageID)
			_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, "Ответ уже отправлен")
		}
		return nil, nil
	}
	if !r.deferCallbackAck {
		r.markDecisionSeenLocked(key)
	}
	corr := r.corrMap[cb.Message.MessageID]
	r.mu.Unlock()
	taskKey := corr.TaskKey
	if taskKey == "" && cb.Message.Text != "" {
		if fb, ok := extractFallbackCorrelation(cb.Message.Text); ok {
			taskKey = fb.TaskKey
		}
	}
	if !r.deferCallbackAck && r.bot != nil {
		_ = r.bot.ClearReplyMarkup(ctx, chatID, cb.Message.MessageID)
		_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, "Ответ принят")
	}
	payload := fmt.Sprintf("%s%s:%d", QuestionCallbackPrefix, questionID, optionIdx)
	return &InboundEvent{
		Kind:            KindQuestionCallback,
		UpdateID:        updateID,
		MessageID:       cb.Message.MessageID,
		CallbackQueryID: cb.ID,
		UserID:          userID,
		ChatID:          chatID,
		ChatType:        cb.Message.Chat.Type,
		TaskKey:         taskKey,
		QuestionID:      questionID,
		Action:          payload,
		Command:         questionAnswerCommand,
		Text:            payload,
	}, nil
}
