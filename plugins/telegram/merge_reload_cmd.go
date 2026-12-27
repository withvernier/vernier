package telegram

import (
	"context"
	"strconv"
	"strings"
	"unicode"
)

const (
	MergeCommandName          = "merge"
	ReloadCommandName         = "reload"
	MergeCallbackCommandName  = "merge_action"
	ReloadCallbackCommandName = "reload_action"
	MergeCallbackPrefix       = "m:"
	ReloadCallbackPrefix      = "rel:"
)

// MergeCandidate describes a task ready for A4 merge rendered as an inline button.
type MergeCandidate struct {
	TaskKey string `json:"task_key"`
	Rev     int64  `json:"rev,omitempty"`
}

// MergeBotCommand returns the Telegram command menu entry for /merge.
func MergeBotCommand() BotCommand {
	return BotCommand{Command: MergeCommandName, Description: "Слияние готовых задач (A4)"}
}

// ReloadBotCommand returns the Telegram command menu entry for /reload.
func ReloadBotCommand() BotCommand {
	return BotCommand{Command: ReloadCommandName, Description: "Пересборка и перезапуск проекта"}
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

func splitSlashToken(text string) (string, string) {
	if idx := strings.IndexFunc(text, unicode.IsSpace); idx >= 0 {
		return strings.TrimSpace(text[:idx]), strings.TrimSpace(text[idx:])
	}
	return strings.TrimSpace(text), ""
}

func parseMergeReloadSlash(ev *InboundEvent, cmd, arg string) *InboundEvent {
	switch cmd {
	case "/merge":
		trimmed := strings.TrimSpace(arg)
		if trimmed == "" {
			ev.Kind, ev.Command = KindCommand, MergeCommandName
			return ev
		}
		if strings.EqualFold(trimmed, "all") {
			ev.Kind, ev.Command, ev.Text = KindCommand, MergeCommandName, "all"
			return ev
		}
		if key := strings.ToUpper(trimmed); taskKeyRe.MatchString(key) {
			ev.Kind, ev.Command, ev.TaskKey, ev.Text = KindCommand, MergeCommandName, key, key
			return ev
		}
		return nil
	case "/reload":
		// Fail-closed: /reload accepts no user-supplied arguments.
		if strings.TrimSpace(arg) != "" {
			return nil
		}
		ev.Kind, ev.Command = KindCommand, ReloadCommandName
		return ev
	default:
		return nil
	}
}

// ParseMergeCallback parses and validates inline callback_data for A4 merge buttons.
// Supported formats: "m:all", "m:VRN-N", and "m:VRN-N:<rev>".
func ParseMergeCallback(data string) (action, taskKey string, rev int64, ok bool) {
	if len(data) == 0 || len(data) > maxCallbackDataBytes || !strings.HasPrefix(data, MergeCallbackPrefix) {
		return "", "", 0, false
	}
	rest := strings.TrimPrefix(data, MergeCallbackPrefix)
	if rest == "all" {
		return "all", "", 0, true
	}
	parts := strings.Split(rest, ":")
	if len(parts) < 1 || len(parts) > 2 {
		return "", "", 0, false
	}
	key := strings.ToUpper(parts[0])
	if !taskKeyRe.MatchString(key) {
		return "", "", 0, false
	}
	if len(parts) == 2 {
		parsedRev, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || parsedRev <= 0 {
			return "", "", 0, false
		}
		rev = parsedRev
	}
	return "single", key, rev, true
}

// ParseReloadCallback parses and validates inline callback_data for /reload confirmation.
// Supported formats: "rel:confirm" and "rel:cancel".
func ParseReloadCallback(data string) (action string, ok bool) {
	if len(data) == 0 || len(data) > maxCallbackDataBytes || !strings.HasPrefix(data, ReloadCallbackPrefix) {
		return "", false
	}
	switch rest := strings.TrimPrefix(data, ReloadCallbackPrefix); rest {
	case "confirm", "cancel":
		return rest, true
	default:
		return "", false
	}
}

// BuildMergeKeyboard builds inline A4 merge buttons for ready tasks and an optional "Merge all" button.
func BuildMergeKeyboard(items []MergeCandidate, includeAll bool) *InlineKeyboardMarkup {
	rows := make([][]InlineKeyboardButton, 0, len(items)+1)
	for _, item := range items {
		key := strings.ToUpper(strings.TrimSpace(item.TaskKey))
		if !taskKeyRe.MatchString(key) {
			continue
		}
		cbData := MergeCallbackPrefix + key
		if item.Rev > 0 {
			cbData += ":" + strconv.FormatInt(item.Rev, 10)
		}
		if len(cbData) > maxCallbackDataBytes {
			continue
		}
		rows = append(rows, []InlineKeyboardButton{{Text: "🔀 Слить " + key, CallbackData: cbData}})
	}
	if includeAll && len(rows) > 0 {
		rows = append(rows, []InlineKeyboardButton{{Text: "🔀 Слить все", CallbackData: MergeCallbackPrefix + "all"}})
	}
	if len(rows) == 0 {
		return nil
	}
	return &InlineKeyboardMarkup{InlineKeyboard: rows}
}

// BuildReloadConfirmKeyboard builds inline Confirm/Cancel buttons for /reload.
func BuildReloadConfirmKeyboard() *InlineKeyboardMarkup {
	return &InlineKeyboardMarkup{
		InlineKeyboard: [][]InlineKeyboardButton{
			{
				{Text: "🔄 Пересобрать и перезапустить", CallbackData: ReloadCallbackPrefix + "confirm"},
				{Text: "❌ Отмена", CallbackData: ReloadCallbackPrefix + "cancel"},
			},
		},
	}
}

func (r *InboundRouter) routeMergeReloadCallback(ctx context.Context, updateID int64, cb *CallbackQuery, chatID, userID string) (*InboundEvent, bool, error) {
	if action, taskKey, rev, ok := ParseMergeCallback(cb.Data); ok {
		ev, err := r.routeMergeCallback(ctx, updateID, cb, chatID, userID, action, taskKey, rev)
		return ev, true, err
	}
	if action, ok := ParseReloadCallback(cb.Data); ok {
		ev, err := r.routeReloadCallback(ctx, updateID, cb, chatID, userID, action)
		return ev, true, err
	}
	return nil, false, nil
}

func (r *InboundRouter) routeMergeCallback(ctx context.Context, updateID int64, cb *CallbackQuery, chatID, userID, action, taskKey string, rev int64) (*InboundEvent, error) {
	if !r.CanAcceptRemoteDecision(cb.Message.Chat.Type) {
		if r.bot != nil {
			_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, "Удалённые решения отключены в настройках Vernier")
		}
		return nil, nil
	}
	if !r.deferCallbackAck && r.bot != nil {
		_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, "Выполняю слияние…")
	}
	text := action
	if action == "single" {
		text = taskKey
	}
	return &InboundEvent{
		Kind:            KindCommand,
		UpdateID:        updateID,
		MessageID:       cb.Message.MessageID,
		CallbackQueryID: cb.ID,
		UserID:          userID,
		ChatID:          chatID,
		ChatType:        cb.Message.Chat.Type,
		TaskKey:         taskKey,
		Rev:             rev,
		Command:         MergeCallbackCommandName,
		Action:          action,
		Text:            text,
	}, nil
}

func (r *InboundRouter) routeReloadCallback(ctx context.Context, updateID int64, cb *CallbackQuery, chatID, userID, action string) (*InboundEvent, error) {
	if !r.CanAcceptRemoteDecision(cb.Message.Chat.Type) {
		if r.bot != nil {
			_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, "Удалённые решения отключены в настройках Vernier")
		}
		return nil, nil
	}
	if !r.deferCallbackAck && r.bot != nil {
		_ = r.bot.ClearReplyMarkup(ctx, chatID, cb.Message.MessageID)
		ack := "Запускаю пересборку и перезапуск…"
		if action == "cancel" {
			ack = "Перезапуск отменён"
		}
		_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, ack)
	}
	return &InboundEvent{
		Kind:            KindCommand,
		UpdateID:        updateID,
		MessageID:       cb.Message.MessageID,
		CallbackQueryID: cb.ID,
		UserID:          userID,
		ChatID:          chatID,
		ChatType:        cb.Message.Chat.Type,
		Command:         ReloadCallbackCommandName,
		Action:          action,
		Text:            action,
	}, nil
}
