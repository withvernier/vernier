package telegram

import (
	"context"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	CloseCommandName         = "close"
	CloseCallbackCommandName = "close_action"
	CloseCallbackPrefix      = "cl:"
	maxCloseReasonRunes      = 2000
)

// CloseBotCommand returns the Telegram command menu entry for /close.
func CloseBotCommand() BotCommand {
	return BotCommand{Command: CloseCommandName, Description: "Закрыть задачу: /close TASK-N [причина]"}
}

func parseCloseSlash(ev *InboundEvent, arg string, keyRe *regexp.Regexp) *InboundEvent {
	if keyRe == nil {
		keyRe = taskKeyRe
	}
	trimmed := strings.TrimSpace(arg)
	if trimmed == "" {
		return nil
	}
	rawKey, rawReason := splitSlashToken(trimmed)
	key := strings.ToUpper(strings.TrimSpace(rawKey))
	if !keyRe.MatchString(key) {
		return nil
	}
	reason := sanitizeMessageText(rawReason)
	if utf8.RuneCountInString(reason) > maxCloseReasonRunes {
		return nil
	}
	ev.Kind, ev.Command, ev.TaskKey, ev.Text = KindCommand, CloseCommandName, key, reason
	return ev
}

func (r *InboundRouter) allowCloseSlash(ctx context.Context, chatID string, msgID int64, chatType string) bool {
	if r.CanAcceptRemoteDecision(chatType) {
		return true
	}
	if r.bot != nil {
		_, _ = r.bot.SendMessage(ctx, SendMessageParams{
			ChatID:           chatID,
			Text:             "Удалённые решения отключены в настройках Vernier",
			ReplyToMessageID: msgID,
		})
	}
	return false
}

// ParseCloseCallback parses and validates inline callback_data for /close confirmation.
// Supported formats: "cl:<TASK-N>:confirm", "cl:<TASK-N>:cancel", and "cl:cancel".
func ParseCloseCallback(data string, customKeyRe ...*regexp.Regexp) (action, taskKey string, ok bool) {
	if len(data) == 0 || len(data) > maxCallbackDataBytes || !strings.HasPrefix(data, CloseCallbackPrefix) {
		return "", "", false
	}
	keyRe := taskKeyRe
	if len(customKeyRe) > 0 && customKeyRe[0] != nil {
		keyRe = customKeyRe[0]
	}
	rest := strings.TrimPrefix(data, CloseCallbackPrefix)
	if rest == "cancel" {
		return "cancel", "", true
	}
	parts := strings.Split(rest, ":")
	if len(parts) != 2 {
		return "", "", false
	}
	key := strings.ToUpper(parts[0])
	if !keyRe.MatchString(key) {
		return "", "", false
	}
	switch parts[1] {
	case "confirm", "cancel":
		return parts[1], key, true
	default:
		return "", "", false
	}
}

// BuildCloseConfirmKeyboard builds inline Confirm/Cancel buttons for /close TASK-N.
func BuildCloseConfirmKeyboard(taskKey string, customKeyRe ...*regexp.Regexp) *InlineKeyboardMarkup {
	keyRe := taskKeyRe
	if len(customKeyRe) > 0 && customKeyRe[0] != nil {
		keyRe = customKeyRe[0]
	}
	key := strings.ToUpper(strings.TrimSpace(taskKey))
	confirmData := CloseCallbackPrefix + key + ":confirm"
	if !keyRe.MatchString(key) || len(confirmData) > maxCallbackDataBytes {
		return nil
	}
	return &InlineKeyboardMarkup{
		InlineKeyboard: [][]InlineKeyboardButton{
			{
				{Text: "✅ Закрыть " + key, CallbackData: confirmData},
				{Text: "❌ Отмена", CallbackData: CloseCallbackPrefix + "cancel"},
			},
		},
	}
}

func (r *InboundRouter) routeCloseCallback(ctx context.Context, updateID int64, cb *CallbackQuery, chatID, userID string) (*InboundEvent, bool, error) {
	action, taskKey, ok := ParseCloseCallback(cb.Data, r.taskKeyRe)
	if !ok {
		return nil, false, nil
	}
	if !r.CanAcceptRemoteDecision(cb.Message.Chat.Type) {
		if r.bot != nil {
			_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, "Удалённые решения отключены в настройках Vernier")
		}
		return nil, true, nil
	}
	if !r.deferCallbackAck && r.bot != nil {
		_ = r.bot.ClearReplyMarkup(ctx, chatID, cb.Message.MessageID)
		ack := "Закрываю задачу…"
		if action == "cancel" {
			ack = "Закрытие отменено"
		}
		_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, ack)
	}
	text := action
	if taskKey != "" {
		text = taskKey + " " + action
	}
	return &InboundEvent{
		Kind:            KindCommand,
		UpdateID:        updateID,
		MessageID:       cb.Message.MessageID,
		CallbackQueryID: cb.ID,
		CallbackData:    cb.Data,
		UserID:          userID,
		ChatID:          chatID,
		ChatType:        cb.Message.Chat.Type,
		TaskKey:         taskKey,
		Command:         CloseCallbackCommandName,
		Action:          action,
		Text:            text,
	}, true, nil
}
