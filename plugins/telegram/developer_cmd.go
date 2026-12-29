package telegram

import (
	"context"
	"html"
	"regexp"
	"strings"
)

const (
	DeveloperCommandName         = "developer"
	DeveloperCallbackCommandName = "developer_action"
	DeveloperCallbackPrefix      = "dev:"
)

var developerTargetIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,48}$`)

// NotifyDetails carries structured result and diagnostic metadata rendered as
// readable HTML in normal-mode notifications (without hiding behind developer_mode),
// while still respecting redaction_mode=metadata_only.
type NotifyDetails struct {
	Part        string            `json:"part,omitempty"`
	Checks      string            `json:"checks,omitempty"`
	CommitSHA   string            `json:"commit_sha,omitempty"`
	ErrorReason string            `json:"error_reason,omitempty"`
	Details     string            `json:"details,omitempty"`
	Attributes  map[string]string `json:"attributes,omitempty"`
}

// NotifySendPayload extends NotifyEvent with optional structured notification
// details and attributes accepted by notify/send.
type NotifySendPayload struct {
	NotifyEvent
	NotifyDetails
}

// DeveloperBotCommand returns the Telegram command menu entry for /developer.
func DeveloperBotCommand() BotCommand {
	return BotCommand{Command: DeveloperCommandName, Description: "Режим разработчика и пульт Desk"}
}

func parseDeveloperSlash(ev *InboundEvent, arg string) *InboundEvent {
	trimmed := strings.TrimSpace(arg)
	if trimmed == "" {
		ev.Kind, ev.Command = KindCommand, DeveloperCommandName
		return ev
	}
	fields := strings.Fields(trimmed)
	if len(fields) > 2 {
		return nil
	}
	sub := strings.ToLower(fields[0])
	switch sub {
	case "on", "off", "fleet", "doctor", "git", "breaker", "prune", "cleanup":
		if len(fields) != 1 {
			return nil
		}
		ev.Kind, ev.Command, ev.Action, ev.Text = KindCommand, DeveloperCommandName, sub, sub
		return ev
	case "logs", "retry":
		if len(fields) == 1 {
			ev.Kind, ev.Command, ev.Action, ev.Text = KindCommand, DeveloperCommandName, sub, sub
			return ev
		}
		target, taskKey, ok := normalizeDeveloperTarget(fields[1])
		if !ok {
			return nil
		}
		ev.Kind, ev.Command, ev.Action, ev.TaskKey, ev.Text = KindCommand, DeveloperCommandName, sub, taskKey, sub+" "+target
		return ev
	default:
		return nil
	}
}

func normalizeDeveloperTarget(raw string) (target, taskKey string, ok bool) {
	id := strings.TrimSpace(raw)
	if id == "" || strings.HasPrefix(id, "-") || strings.Contains(id, "..") || !developerTargetIDRe.MatchString(id) {
		return "", "", false
	}
	upper := strings.ToUpper(id)
	if strings.HasPrefix(upper, "VRN-") {
		if !taskKeyRe.MatchString(upper) {
			return "", "", false
		}
		return upper, upper, true
	}
	return id, "", true
}

// ParseDeveloperCallback parses and validates inline callback_data for /developer
// controls while strictly enforcing Telegram's 64-byte callback_data limit.
func ParseDeveloperCallback(data string) (action, target string, ok bool) {
	if len(data) == 0 || len(data) > maxCallbackDataBytes || !strings.HasPrefix(data, DeveloperCallbackPrefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(data, DeveloperCallbackPrefix)
	if rest == "" {
		return "", "", false
	}
	parts := strings.Split(rest, ":")
	if len(parts) > 2 {
		return "", "", false
	}
	switch parts[0] {
	case "toggle", "on", "off", "fleet", "doctor", "git", "breaker":
		if len(parts) != 1 {
			return "", "", false
		}
		return parts[0], "", true
	case "logs", "retry":
		if len(parts) == 1 {
			return parts[0], "", true
		}
		id, _, valid := normalizeDeveloperTarget(parts[1])
		if !valid {
			return "", "", false
		}
		return parts[0], id, true
	case "prune", "cleanup":
		if len(parts) == 1 {
			return parts[0], "", true
		}
		if parts[1] == "confirm" || parts[1] == "cancel" {
			return parts[0] + ":" + parts[1], "", true
		}
		return "", "", false
	default:
		return "", "", false
	}
}

// BuildDeveloperPanelKeyboard builds inline Desk engineer panel buttons for /developer.
func BuildDeveloperPanelKeyboard(enabled bool) *InlineKeyboardMarkup {
	toggleLabel := "🛠 Dev mode: OFF"
	if enabled {
		toggleLabel = "🛠 Dev mode: ON"
	}
	return &InlineKeyboardMarkup{
		InlineKeyboard: [][]InlineKeyboardButton{
			{
				{Text: toggleLabel, CallbackData: DeveloperCallbackPrefix + "toggle"},
				{Text: "🟢 Вкл", CallbackData: DeveloperCallbackPrefix + "on"},
				{Text: "⚪ Выкл", CallbackData: DeveloperCallbackPrefix + "off"},
			},
			{
				{Text: "🚢 Fleet", CallbackData: DeveloperCallbackPrefix + "fleet"},
				{Text: "📜 Logs", CallbackData: DeveloperCallbackPrefix + "logs"},
				{Text: "🩺 Doctor", CallbackData: DeveloperCallbackPrefix + "doctor"},
			},
			{
				{Text: "🌿 Git", CallbackData: DeveloperCallbackPrefix + "git"},
				{Text: "⚡ Breaker", CallbackData: DeveloperCallbackPrefix + "breaker"},
				{Text: "🔁 Retry", CallbackData: DeveloperCallbackPrefix + "retry"},
			},
			{
				{Text: "🧹 Prune worktrees", CallbackData: DeveloperCallbackPrefix + "prune"},
				{Text: "🧼 Cleanup", CallbackData: DeveloperCallbackPrefix + "cleanup"},
			},
		},
	}
}

// BuildDeveloperPruneConfirmKeyboard builds inline Confirm/Cancel buttons for worktree prune.
func BuildDeveloperPruneConfirmKeyboard() *InlineKeyboardMarkup {
	return &InlineKeyboardMarkup{
		InlineKeyboard: [][]InlineKeyboardButton{
			{
				{Text: "✅ Подтвердить prune", CallbackData: DeveloperCallbackPrefix + "prune:confirm"},
				{Text: "❌ Отмена", CallbackData: DeveloperCallbackPrefix + "prune:cancel"},
			},
		},
	}
}

// BuildDeveloperCleanupConfirmKeyboard builds inline Confirm/Cancel buttons for disk cleanup.
func BuildDeveloperCleanupConfirmKeyboard() *InlineKeyboardMarkup {
	return &InlineKeyboardMarkup{
		InlineKeyboard: [][]InlineKeyboardButton{
			{
				{Text: "✅ Подтвердить cleanup", CallbackData: DeveloperCallbackPrefix + "cleanup:confirm"},
				{Text: "❌ Отмена", CallbackData: DeveloperCallbackPrefix + "cleanup:cancel"},
			},
		},
	}
}

func (r *InboundRouter) routeDeveloperCallback(ctx context.Context, updateID int64, cb *CallbackQuery, chatID, userID string) (*InboundEvent, bool, error) {
	action, target, ok := ParseDeveloperCallback(cb.Data)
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
		if action == "prune:confirm" || action == "prune:cancel" || action == "cleanup:confirm" || action == "cleanup:cancel" {
			_ = r.bot.ClearReplyMarkup(ctx, chatID, cb.Message.MessageID)
		}
		_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, developerCallbackAckText(action))
	}
	text := action
	taskKey := ""
	if target != "" {
		text = action + " " + target
		if taskKeyRe.MatchString(target) {
			taskKey = strings.ToUpper(target)
		}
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
		Command:         DeveloperCallbackCommandName,
		Action:          action,
		Text:            text,
	}, true, nil
}

func developerCallbackAckText(action string) string {
	switch action {
	case "prune:cancel":
		return "Очистка worktree отменена"
	case "prune:confirm":
		return "Выполняю очистку worktree…"
	case "cleanup:cancel":
		return "Очистка диска отменена"
	case "cleanup:confirm":
		return "Выполняю очистку диска…"
	case "on":
		return "Включаю режим разработчика…"
	case "off":
		return "Выключаю режим разработчика…"
	default:
		return "Выполняю команду…"
	}
}

// FormatHTMLNotifyPayload formats a Vernier notification with full normal-mode
// structured details and results while strictly respecting redaction_mode.
func FormatHTMLNotifyPayload(payload NotifySendPayload, redactionMode string) string {
	ev := payload.NotifyEvent
	if isQuestionNotifyEvent(ev) {
		return formatQuestionNotifyPayloadHTML(ev, payload.NotifyDetails, redactionMode)
	}
	if isCompletionNotifyEvent(ev) {
		return formatCompletionHTMLNotifyMessage(ev, payload.NotifyDetails, redactionMode)
	}
	header, linkLine := formatNotifyHTMLHeader(ev), formatHTMLDeepLink(ev.DeepLinkURI)
	if strings.TrimSpace(redactionMode) == RedactionMetadataOnly {
		return joinNonEmptyLines(header, linkLine)
	}
	lines := []string{header}
	title := sanitizeSingleLine(ev.Title)
	if title != "" {
		lines = append(lines, "<b>"+html.EscapeString(title)+"</b>")
	}
	summary := sanitizeMessageText(ev.Summary)
	if summary != "" && !isDuplicateNotifySummary(title, summary) {
		lines = append(lines, html.EscapeString(summary))
	}
	lines = append(lines, formatNotifyDetailLinesHTML(title, summary, payload.NotifyDetails)...)
	return joinNonEmptyLines(append(lines, linkLine)...)
}

func formatQuestionNotifyPayloadHTML(ev NotifyEvent, details NotifyDetails, redactionMode string) string {
	base := formatQuestionHTMLNotifyMessage(ev, redactionMode)
	if strings.TrimSpace(redactionMode) == RedactionMetadataOnly {
		return base
	}
	extra := formatNotifyDetailLinesHTML(sanitizeSingleLine(ev.Title), sanitizeMessageText(ev.Summary), details)
	if len(extra) == 0 {
		return base
	}
	hintTag := "<i>" + questionSwipeHint + "</i>"
	if idx := strings.Index(base, hintTag); idx > 0 {
		before := strings.TrimRight(base[:idx], "\n")
		after := base[idx:]
		return clampRunes(joinNonEmptyLines(append([]string{before}, append(extra, after)...)...), maxMessageRunes)
	}
	return clampRunes(joinNonEmptyLines(append([]string{base}, extra...)...), maxMessageRunes)
}

func formatNotifyDetailLinesHTML(title, summary string, details NotifyDetails) []string {
	attrs := details.Attributes
	part := sanitizeSingleLine(firstNonEmpty(details.Part, lookupNotifyAttr(attrs, "part", "part_key")))
	checks := sanitizeSingleLine(firstNonEmpty(details.Checks, lookupNotifyAttr(attrs, "checks", "checks_status", "test_status")))
	commitSHA := sanitizeSingleLine(firstNonEmpty(details.CommitSHA, lookupNotifyAttr(attrs, "commit_sha", "sha", "head_sha")))
	errReason := sanitizeMessageText(firstNonEmpty(details.ErrorReason, lookupNotifyAttr(attrs, "error_reason", "reason", "error", "diagnostics")))
	extraBody := sanitizeMessageText(firstNonEmpty(details.Details, lookupNotifyAttr(attrs, "details", "result", "result_summary")))

	var lines []string
	if part != "" && !summaryContainsLabeledDetail(summary, "Часть", part) {
		lines = append(lines, "• Часть: <code>"+html.EscapeString(part)+"</code>")
	}
	if checks != "" && !summaryContainsLabeledDetail(summary, "Проверки", checks) {
		lines = append(lines, "• Проверки: "+html.EscapeString(checks))
	}
	if commitSHA != "" && !summaryContainsLabeledDetail(summary, "Коммит", commitSHA) {
		lines = append(lines, "• Коммит: <code>"+html.EscapeString(commitSHA)+"</code>")
	}
	if errReason != "" && !summaryContainsLabeledDetail(summary, "Причина", errReason) && !isDuplicateNotifyBlock(summary, errReason) {
		lines = append(lines, "• Причина: "+html.EscapeString(errReason))
	}
	if extraBody != "" && !isDuplicateNotifyBlock(title, extraBody) && !isDuplicateNotifyBlock(summary, extraBody) {
		lines = append(lines, html.EscapeString(extraBody))
	}
	if isDeveloperModeEnabled(attrs) {
		if tech := formatDeveloperTechLineHTML(attrs); tech != "" {
			lines = append(lines, tech)
		}
	}
	return lines
}

func formatDeveloperTechLineHTML(attrs map[string]string) string {
	type techField struct {
		label string
		keys  []string
	}
	fields := []techField{
		{label: "rev", keys: []string{"rev"}},
		{label: "run", keys: []string{"run_id"}},
		{label: "dispatch", keys: []string{"dispatch_id"}},
		{label: "tree", keys: []string{"tree_sha"}},
	}
	var parts []string
	for _, f := range fields {
		if val := sanitizeSingleLine(lookupNotifyAttr(attrs, f.keys...)); val != "" {
			parts = append(parts, f.label+"="+val)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "🔧 <code>" + html.EscapeString(strings.Join(parts, " · ")) + "</code>"
}

func isDeveloperModeEnabled(attrs map[string]string) bool {
	v := strings.ToLower(strings.TrimSpace(lookupNotifyAttr(attrs, "developer_mode", "dev_mode")))
	return v == "true" || v == "1" || v == "on"
}

func lookupNotifyAttr(attrs map[string]string, keys ...string) string {
	if len(attrs) == 0 {
		return ""
	}
	for _, key := range keys {
		if v, ok := attrs[key]; ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	for _, key := range keys {
		for k, v := range attrs {
			if strings.EqualFold(strings.TrimSpace(k), key) && strings.TrimSpace(v) != "" {
				return v
			}
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func isDuplicateNotifyBlock(existing, candidate string) bool {
	a, b := sanitizeSingleLine(existing), sanitizeSingleLine(candidate)
	return a != "" && b != "" && strings.EqualFold(a, b)
}

func summaryContainsLabeledDetail(summary, label, value string) bool {
	if summary == "" || value == "" {
		return false
	}
	target := strings.ToLower(label + ": " + sanitizeSingleLine(value))
	for _, line := range strings.Split(summary, "\n") {
		clean := strings.ToLower(strings.TrimLeft(sanitizeSingleLine(line), "•-* "))
		if clean == target {
			return true
		}
	}
	return false
}
