package telegram

import (
	"context"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
)

const (
	WaveCallbackPrefix      = "w:"
	WaveCommandName         = "wave"
	WaveCallbackCommandName = "wave_action"
)

var (
	waveParallelNumRe = regexp.MustCompile(`^[1-9][0-9]?$`)
	waveBudgetNumRe   = regexp.MustCompile(`^(0|[1-9][0-9]{0,2})$`)
)

// WaveControlState describes the current Coordinator wave settings rendered in /wave.
type WaveControlState struct {
	Mode         string `json:"mode"`
	MaxParallel  int    `json:"max_parallel"`
	WaveBudget   int    `json:"wave_budget"`
	ActiveRuns   int    `json:"active_runs,omitempty"`
	PendingCards int    `json:"pending_cards,omitempty"`
}

// WaveBotCommand returns the Telegram command menu entry for /wave.
func WaveBotCommand() BotCommand {
	return BotCommand{Command: WaveCommandName, Description: "Управление волной, режимом и лимитами"}
}

// EditMessageText updates an existing Telegram message in place for live streaming or panel refreshes.
// Telegram's "message is not modified" 400 error is treated as an idempotent no-op (notModified=true, err=nil).
func (c *BotClient) EditMessageText(ctx context.Context, chatID string, messageID int64, text, parseMode string, markup *InlineKeyboardMarkup, disablePreview bool) (bool, error) {
	cid := strings.TrimSpace(chatID)
	pm, ok := normalizeParseMode(parseMode)
	if cid == "" || messageID <= 0 || !ok {
		return false, &APIError{Message: "telegram: valid chat_id, message_id, and parse_mode are required"}
	}
	var chunks []string
	if pm == ParseModeHTML {
		chunks = SplitHTMLMessageChunks(text, maxMessageRunes)
	} else {
		chunks = SplitMessageChunks(text, maxMessageRunes)
	}
	if len(chunks) == 0 {
		return false, &APIError{Message: "telegram: text is required"}
	}
	body := chunks[0]
	payload := map[string]any{
		"chat_id":    cid,
		"message_id": messageID,
		"text":       body,
	}
	if pm != "" {
		payload["parse_mode"] = pm
	}
	if markup != nil {
		payload["reply_markup"] = markup
	}
	if disablePreview {
		payload["disable_web_page_preview"] = true
	}
	err := c.callJSON(ctx, "editMessageText", payload, nil, c.timeout)
	if err != nil && isMessageNotModifiedError(err) {
		return true, nil
	}
	if err != nil && pm == ParseModeHTML && isHTMLParseError(err) {
		delete(payload, "parse_mode")
		payload["text"] = stripHTMLFallback(body)
		err = c.callJSON(ctx, "editMessageText", payload, nil, c.timeout)
		if err != nil && isMessageNotModifiedError(err) {
			return true, nil
		}
	}
	if err != nil {
		return false, err
	}
	return false, nil
}

func isMessageNotModifiedError(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.StatusCode == 400 && strings.Contains(strings.ToLower(apiErr.Message), "message is not modified")
}

// BuildWaveControlKeyboard builds inline control buttons for /wave (mode, max_parallel, wave_budget).
func BuildWaveControlKeyboard(state WaveControlState) *InlineKeyboardMarkup {
	mode := strings.ToLower(strings.TrimSpace(state.Mode))
	modeLabel := func(target, base string) string {
		if mode == target {
			return "• " + base
		}
		return base
	}
	budgetVal := "∞"
	if state.WaveBudget > 0 {
		budgetVal = strconv.Itoa(state.WaveBudget)
	}
	parallelVal := strconv.Itoa(max(state.MaxParallel, 1))
	rows := [][]InlineKeyboardButton{
		{
			{Text: modeLabel("armed", "🟢 Armed"), CallbackData: WaveCallbackPrefix + "mode:armed"},
			{Text: modeLabel("suggest", "🟡 Suggest"), CallbackData: WaveCallbackPrefix + "mode:suggest"},
			{Text: modeLabel("paused", "⏸ Paused"), CallbackData: WaveCallbackPrefix + "mode:paused"},
		},
		{
			{Text: "➖ Параллель", CallbackData: WaveCallbackPrefix + "parallel:dec"},
			{Text: "⚡ " + parallelVal, CallbackData: WaveCallbackPrefix + "refresh"},
			{Text: "➕ Параллель", CallbackData: WaveCallbackPrefix + "parallel:inc"},
		},
		{
			{Text: "➖ Бюджет", CallbackData: WaveCallbackPrefix + "budget:dec"},
			{Text: "🎯 " + budgetVal, CallbackData: WaveCallbackPrefix + "budget:unlim"},
			{Text: "➕ Бюджет", CallbackData: WaveCallbackPrefix + "budget:inc"},
		},
	}
	return &InlineKeyboardMarkup{InlineKeyboard: rows}
}

// FormatWaveControlHTML formats the /wave status panel using safe Telegram HTML.
func FormatWaveControlHTML(state WaveControlState) string {
	mode := strings.ToLower(strings.TrimSpace(state.Mode))
	if mode == "" {
		mode = "unknown"
	}
	budget := "без лимита (∞)"
	if state.WaveBudget > 0 {
		budget = strconv.Itoa(state.WaveBudget)
	}
	lines := []string{
		"<b>🌊 Управление волной Vernier</b>",
		fmt.Sprintf("• Режим: <code>%s</code>", html.EscapeString(mode)),
		fmt.Sprintf("• Параллельность (<code>max_parallel</code>): <b>%d</b>", max(state.MaxParallel, 1)),
		fmt.Sprintf("• Бюджет волны (<code>wave_budget</code>): <b>%s</b>", html.EscapeString(budget)),
	}
	if state.ActiveRuns > 0 || state.PendingCards > 0 {
		lines = append(lines, fmt.Sprintf("• Активных запусков: <b>%d</b> · Карточек: <b>%d</b>", state.ActiveRuns, state.PendingCards))
	}
	return strings.Join(lines, "\n")
}

// ParseWaveCallback parses and validates inline callback_data for /wave controls.
func ParseWaveCallback(data string) (action, value string, ok bool) {
	if len(data) == 0 || len(data) > maxCallbackDataBytes || !strings.HasPrefix(data, WaveCallbackPrefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(data, WaveCallbackPrefix)
	if rest == "refresh" {
		return "refresh", "", true
	}
	parts := strings.Split(rest, ":")
	if len(parts) != 2 {
		return "", "", false
	}
	field, val := parts[0], parts[1]
	switch field {
	case "mode":
		if val == "armed" || val == "suggest" || val == "paused" {
			return field, val, true
		}
	case "parallel":
		if val == "dec" || val == "inc" || waveParallelNumRe.MatchString(val) {
			return field, val, true
		}
	case "budget":
		if val == "dec" || val == "inc" || val == "unlim" || waveBudgetNumRe.MatchString(val) {
			return field, val, true
		}
	}
	return "", "", false
}

func (r *InboundRouter) routeWaveCallback(ctx context.Context, updateID int64, cb *CallbackQuery, chatID, userID, action, value string) (*InboundEvent, error) {
	if !r.CanAcceptRemoteDecision(cb.Message.Chat.Type) {
		if r.bot != nil {
			_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, "Удалённые решения отключены в настройках Vernier")
		}
		return nil, nil
	}
	if !r.deferCallbackAck && r.bot != nil {
		_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, "Применяю…")
	}
	return &InboundEvent{
		Kind:            KindCommand,
		UpdateID:        updateID,
		MessageID:       cb.Message.MessageID,
		CallbackQueryID: cb.ID,
		UserID:          userID,
		ChatID:          chatID,
		ChatType:        cb.Message.Chat.Type,
		Command:         WaveCallbackCommandName,
		Action:          action,
		Text:            value,
	}, nil
}
