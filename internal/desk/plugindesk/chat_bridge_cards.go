package plugindesk

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

const (
	chatNotifyTaskKeyMaxRunes   = 64
	chatNotifyDedupeKeyMaxRunes = 128
	chatNotifyCardKindMaxRunes  = 64
)

var chatRiskTable = map[string][2]string{
	"critical": {"P0", "high"},
	"high":     {"P1", "high"},
	"medium":   {"P1", "medium"},
	"low":      {"P2", "low"},
}

// NotifyActionCard dispatches a single public Coordinator Action Card via ChatBridge.
// Private cards and non-positive card IDs are dropped fail-closed.
func (b *ChatBridge) NotifyActionCard(ctx context.Context, card ChatActionCard, dedupeSuffix string) error {
	if b == nil || card.ID <= 0 || chatIsConfidentialityPrivate(card.Confidentiality) {
		return nil
	}
	return b.Notify(ctx, b.buildActionCardNotifyEvent(card, dedupeSuffix), string(plugins.NotifyVisibilityPublic))
}

func (b *ChatBridge) buildActionCardNotifyEvent(card ChatActionCard, dedupeSuffix string) pluginapi.NotifyEvent {
	attrs := map[string]string{
		"gate_level": "CARD",
		"chat_type":  string(pluginapi.ChatChannelScopePrivate),
		"review_id":  fmt.Sprintf("card:%d", card.ID),
	}
	if kind := chatSanitizeSingleLine(card.Kind, chatNotifyCardKindMaxRunes); kind != "" {
		attrs["card_kind"] = kind
	}
	ri := chatRiskTable[strings.ToLower(strings.TrimSpace(card.RiskLevel))]
	taskKey := chatSanitizeSingleLine(card.TaskKey, chatNotifyTaskKeyMaxRunes)
	return pluginapi.NotifyEvent{
		SchemaVersion: pluginapi.NotifySchemaVersion,
		Kind:          pluginapi.NotifyEventDecisionBlocked,
		Priority:      cmp.Or(pluginapi.NotifyPriority(ri[0]), pluginapi.NotifyPriorityP2),
		RiskLevel:     pluginapi.NotifyRiskLevel(ri[1]),
		RedactionMode: b.redactionMode,
		TaskKey:       taskKey,
		DedupeKey:     chatActionCardDedupeKey(card.ID, dedupeSuffix),
		OccurredAt:    b.now().UTC(),
		Title:         chatActionCardTitle(card, taskKey),
		Summary:       chatClampNotifySummary(card.Summary, pluginapi.MaxNotifySummaryRunes),
		Attributes:    attrs,
	}
}

func chatActionCardTitle(card ChatActionCard, taskKey string) string {
	ref := chatFormatTaskRef(taskKey, card.Part)
	body := cmp.Or(
		chatSanitizeSingleLine(card.Title, pluginapi.MaxNotifyTitleRunes),
		chatSanitizeSingleLine(card.Summary, pluginapi.MaxNotifyTitleRunes),
	)
	var raw string
	switch {
	case ref != "" && body != "":
		raw = fmt.Sprintf("[Карточка #%d] %s — %s", card.ID, ref, body)
	case body != "":
		raw = fmt.Sprintf("[Карточка #%d] %s", card.ID, body)
	case ref != "":
		raw = fmt.Sprintf("[Карточка #%d] %s", card.ID, ref)
	default:
		raw = fmt.Sprintf("[Карточка #%d]", card.ID)
	}
	return chatSanitizeSingleLine(raw, pluginapi.MaxNotifyTitleRunes)
}

func chatActionCardDedupeKey(cardID int64, dedupeSuffix string) string {
	base := fmt.Sprintf("card:%d", cardID)
	if suffix := chatSanitizeSingleLine(dedupeSuffix, chatNotifyDedupeKeyMaxRunes); suffix != "" {
		base += ":" + suffix
	}
	return chatSanitizeSingleLine(base, chatNotifyDedupeKeyMaxRunes)
}

func chatClampNotifySummary(raw string, maxRunes int) string {
	if raw == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if r == 0 || r == '\r' || !utf8.ValidRune(r) {
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if maxRunes > 0 && utf8.RuneCountInString(out) > maxRunes {
		if maxRunes == 1 {
			return "…"
		}
		return strings.TrimSpace(string([]rune(out)[:maxRunes-1])) + "…"
	}
	return out
}

func (b *ChatBridge) logNotifyDispatchOutcome(ev pluginapi.NotifyEvent, res plugins.NotifyDispatchResult, err error) {
	if b == nil {
		return
	}
	switch res.Status {
	case plugins.NotifyStatusSuppressedCooldown,
		plugins.NotifyStatusDeferredDigest,
		plugins.NotifyStatusBlockedSecret,
		plugins.NotifyStatusRejectedInvalid,
		plugins.NotifyStatusFailed:
	default:
		return
	}
	args := []any{
		"plugin_id", b.pluginID,
		"status", string(res.Status),
		"kind", string(ev.Kind),
		"dedupe_key", ev.DedupeKey,
		"task_key", ev.TaskKey,
	}
	if reason := strings.TrimSpace(res.BudgetDecision.Reason); reason != "" {
		args = append(args, "reason", reason)
	}
	if err != nil {
		args = append(args, "error", chatSanitizeErrLog(err))
	}
	slog.Warn("chat bridge: notify dispatch not sent", args...)
}
