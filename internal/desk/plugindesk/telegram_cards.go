package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

const (
	telegramActionCardCmd = "decide_card"
	maxPendingA1Questions = 5
	telegramA1SwipeHint   = "↩️ Чтобы ответить на вопрос A1, сделайте свайп-ответ на сообщение агента (или напишите: ответ #<id> <текст>)."
)

var quickQuestionAnswerRe = regexp.MustCompile(`(?is)^ответ\s+#([1-9][0-9]*)\s+(.+)$`)

// TelegramActionCard describes a pending Coordinator Action Card surfaced to Telegram.
type TelegramActionCard struct {
	ID              int64
	Kind            string
	RiskLevel       string
	TaskKey         string
	Part            string
	Title           string
	Summary         string
	Confidentiality string
}

// TelegramCardDeskActions is an optional extension of TelegramDeskActions
// providing pending Coordinator Action Card listing and remote decisions.
type TelegramCardDeskActions interface {
	ListPendingCards(ctx context.Context) ([]TelegramActionCard, error)
	DecideActionCard(ctx context.Context, cardID int64, decision string) (string, error)
}

// NotifyActionCard dispatches a single public Coordinator Action Card to Telegram
// with inline Approve/Dismiss buttons. Private cards are dropped fail-closed.
func (b *TelegramBridge) NotifyActionCard(ctx context.Context, card TelegramActionCard, dedupeSuffix string) error {
	if b == nil || card.ID <= 0 {
		return nil
	}
	conf := cmp.Or(strings.TrimSpace(card.Confidentiality), string(plugins.NotifyVisibilityPublic))
	if strings.EqualFold(conf, string(plugins.NotifyVisibilityPrivate)) {
		return nil
	}
	ev := b.buildActionCardNotifyEvent(card, "private", dedupeSuffix)
	return b.Notify(ctx, ev, conf)
}

func (b *TelegramBridge) collectPendingCards(ctx context.Context, cmd pluginapi.IngressCommand) ([]string, error) {
	cardActions, ok := b.actions.(TelegramCardDeskActions)
	if !ok {
		return nil, nil
	}
	cards, err := cardActions.ListPendingCards(ctx)
	if err != nil {
		return nil, err
	}
	chatType := cmp.Or(strings.ToLower(strings.TrimSpace(cmd.ChatType)), "private")
	lines := make([]string, 0, len(cards))
	for i, card := range cards {
		if card.ID <= 0 {
			continue
		}
		conf := cmp.Or(strings.TrimSpace(card.Confidentiality), string(plugins.NotifyVisibilityPublic))
		if strings.EqualFold(conf, string(plugins.NotifyVisibilityPrivate)) {
			continue
		}
		suffix := fmt.Sprintf("pending:%s:%d", strings.TrimSpace(cmd.UpdateID), i)
		ev := b.buildActionCardNotifyEvent(card, chatType, suffix)
		if nErr := b.Notify(ctx, ev, conf); nErr != nil {
			log.Printf("telegram bridge: pending card notify failed (#%d): %v", card.ID, sanitizeTelegramErrorForLog(nErr))
		}
		lines = append(lines, formatActionCardSummaryLine(card))
	}
	return lines, nil
}

func (b *TelegramBridge) buildActionCardNotifyEvent(card TelegramActionCard, chatType, dedupeSuffix string) pluginapi.NotifyEvent {
	attrs := map[string]string{
		"gate_level": "CARD",
		"chat_type":  cmp.Or(strings.TrimSpace(chatType), "private"),
		"review_id":  fmt.Sprintf("card:%d", card.ID),
	}
	if kind := sanitizeSingleLineText(card.Kind, 64); kind != "" {
		attrs["card_kind"] = kind
	}
	taskKey := strings.TrimSpace(card.TaskKey)
	title := formatActionCardNotifyTitle(card)
	summary := strings.TrimSpace(cmp.Or(card.Summary, card.Title, title))
	dedupeKey := fmt.Sprintf("card:%d", card.ID)
	if s := strings.TrimSpace(dedupeSuffix); s != "" {
		dedupeKey += ":" + s
	}
	return pluginapi.NotifyEvent{
		SchemaVersion: pluginapi.NotifySchemaVersion,
		Kind:          pluginapi.NotifyEventDecisionBlocked,
		Priority:      pluginapi.NotifyPriorityP0,
		RiskLevel:     pluginapi.NotifyRiskHigh,
		RedactionMode: b.redactionMode,
		TaskKey:       taskKey,
		DedupeKey:     dedupeKey,
		OccurredAt:    b.now().UTC(),
		Title:         title,
		Summary:       summary,
		Attributes:    attrs,
	}
}

func formatActionCardNotifyTitle(card TelegramActionCard) string {
	ref := strings.TrimSpace(card.TaskKey)
	if part := strings.TrimSpace(card.Part); part != "" {
		if ref != "" {
			ref += " " + part
		} else {
			ref = part
		}
	}
	title := sanitizeSingleLineText(cmp.Or(card.Title, card.Summary), 140)
	switch {
	case ref != "" && title != "":
		return fmt.Sprintf("[Карточка #%d] %s — %s", card.ID, ref, title)
	case title != "":
		return fmt.Sprintf("[Карточка #%d] %s", card.ID, title)
	case ref != "":
		return fmt.Sprintf("[Карточка #%d] %s", card.ID, ref)
	default:
		return fmt.Sprintf("[Карточка #%d]", card.ID)
	}
}

func formatActionCardSummaryLine(card TelegramActionCard) string {
	ref := strings.TrimSpace(card.TaskKey)
	if part := strings.TrimSpace(card.Part); part != "" {
		if ref != "" {
			ref += " (" + part + ")"
		} else {
			ref = part
		}
	}
	title := sanitizeSingleLineText(cmp.Or(card.Title, card.Summary), 120)
	switch {
	case ref != "" && title != "":
		return fmt.Sprintf("• [Карточка #%d] %s — %s", card.ID, ref, title)
	case title != "":
		return fmt.Sprintf("• [Карточка #%d] %s", card.ID, title)
	case ref != "":
		return fmt.Sprintf("• [Карточка #%d] %s", card.ID, ref)
	default:
		return fmt.Sprintf("• [Карточка #%d]", card.ID)
	}
}

func (b *TelegramBridge) handleDecideCardCommand(ctx context.Context, cmd pluginapi.IngressCommand) (string, error) {
	chatType := strings.ToLower(strings.TrimSpace(cmd.ChatType))
	if !b.policy.AllowRemoteDecisions || len(b.policy.AllowedUsers) != 1 || chatType != "private" {
		return "", fmt.Errorf("%w: action card decisions require allow_remote_decisions=true, single allowed user, and private chat", plugins.ErrIngressDecisionForbidden)
	}
	ev, _ := ctx.Value(telegramEventCtxKey{}).(TelegramInboundEvent)
	cardID := cmd.ReviewID
	if cardID <= 0 {
		rawID := strings.TrimPrefix(strings.TrimSpace(ev.ReviewID), "card:")
		if parsed, err := strconv.ParseInt(rawID, 10, 64); err == nil && parsed > 0 {
			cardID = parsed
		}
	}
	decision := strings.ToLower(strings.TrimSpace(cmp.Or(ev.Action, cmd.Text)))
	if cardID <= 0 || (decision != "approve" && decision != "dismiss") {
		return "", errors.New("telegram bridge: decide_card requires positive card_id and action approve|dismiss")
	}
	cardActions, ok := b.actions.(TelegramCardDeskActions)
	if !ok {
		return "", errors.New("управление карточками Координатора недоступно")
	}
	reply, err := cardActions.DecideActionCard(ctx, cardID, decision)
	if err != nil {
		return "", err
	}
	if text := strings.TrimSpace(reply); text != "" {
		return text, nil
	}
	if decision == "approve" {
		return fmt.Sprintf("✅ Карточка #%d принята.", cardID), nil
	}
	return fmt.Sprintf("❌ Карточка #%d отклонена.", cardID), nil
}

func limitPendingA1Questions(items []TelegramPendingItem, maxA1 int) ([]TelegramPendingItem, bool) {
	if maxA1 <= 0 {
		maxA1 = maxPendingA1Questions
	}
	var other []TelegramPendingItem
	var a1Public []TelegramPendingItem
	for _, item := range items {
		gate := cmp.Or(strings.ToUpper(strings.TrimSpace(item.GateLevel)), "A2")
		conf := cmp.Or(strings.TrimSpace(item.Confidentiality), string(plugins.NotifyVisibilityPublic))
		if gate == "A1" && !strings.EqualFold(conf, string(plugins.NotifyVisibilityPrivate)) {
			a1Public = append(a1Public, item)
			continue
		}
		other = append(other, item)
	}
	if len(a1Public) > 1 {
		slices.SortStableFunc(a1Public, func(a, b TelegramPendingItem) int {
			idA, _ := strconv.ParseInt(strings.TrimSpace(a.QuestionID), 10, 64)
			idB, _ := strconv.ParseInt(strings.TrimSpace(b.QuestionID), 10, 64)
			return cmp.Compare(idB, idA)
		})
	}
	if len(a1Public) > maxA1 {
		a1Public = a1Public[:maxA1]
	}
	out := make([]TelegramPendingItem, 0, len(other)+len(a1Public))
	out = append(out, other...)
	out = append(out, a1Public...)
	return out, len(a1Public) > 0
}

func parseQuickQuestionAnswer(text string) (string, string, bool) {
	m := quickQuestionAnswerRe.FindStringSubmatch(strings.TrimSpace(text))
	if len(m) != 3 {
		return "", "", false
	}
	answer := strings.TrimSpace(m[2])
	if answer == "" {
		return "", "", false
	}
	return m[1], answer, true
}
