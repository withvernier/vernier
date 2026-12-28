package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/plugins"
	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

const (
	telegramActionCardCmd     = "decide_card"
	telegramProposalCmd       = "decide_proposal"
	telegramMethodAckCallback = "telegram/ack_callback"
	maxPendingA1Questions     = 5
	telegramA1SwipeHint       = "↩️ Чтобы ответить на вопрос A1, сделайте свайп-ответ на сообщение агента (или напишите: ответ #ID текст)."
)

// TelegramAckCallbackParams finalizes an inline callback query in vrn-plugin-telegram
// only after Desk has processed the decision.
type TelegramAckCallbackParams struct {
	CallbackQueryID string `json:"callback_query_id"`
	MessageID       int64  `json:"message_id,omitempty"`
	DecisionKey     string `json:"decision_key,omitempty"`
	Accepted        bool   `json:"accepted"`
	AckText         string `json:"ack_text,omitempty"`
	AwaitingReason  bool   `json:"awaiting_reason,omitempty"`
	ReviewID        string `json:"review_id,omitempty"`
	Rev             int64  `json:"rev,omitempty"`
}

// TelegramCallbackAckClient is an optional extension of TelegramPluginClient
// for finalizing deferred inline button callbacks after Desk executes them.
type TelegramCallbackAckClient interface {
	AckCallback(ctx context.Context, pluginID string, params TelegramAckCallbackParams) error
}

// AckCallback invokes telegram/ack_callback on vrn-plugin-telegram.
func (c *registryTelegramClient) AckCallback(ctx context.Context, pluginID string, params TelegramAckCallbackParams) error {
	var out any
	return c.callRPC(ctx, pluginID, telegramMethodAckCallback, params, &out)
}

func (b *TelegramBridge) ackCallbackResult(ctx context.Context, ev TelegramInboundEvent, accepted bool, handleErr error) {
	cbID := strings.TrimSpace(ev.CallbackQueryID)
	if cbID == "" {
		return
	}
	ackClient, ok := b.client.(TelegramCallbackAckClient)
	if !ok {
		return
	}
	decisionKey := ""
	if strings.EqualFold(strings.TrimSpace(ev.Command), telegramActionCardCmd) {
		if id := strings.TrimPrefix(strings.TrimSpace(ev.ReviewID), "card:"); id != "" {
			decisionKey = "card:" + id
		}
	} else if strings.EqualFold(strings.TrimSpace(ev.Command), telegramProposalCmd) {
		if lid := strings.TrimSpace(ev.LetterID); lid != "" {
			decisionKey = "p:" + lid
		}
	} else if qKey := questionCallbackDecisionKey(ev); qKey != "" {
		decisionKey = qKey
	} else if rid := strings.TrimSpace(ev.ReviewID); rid != "" && ev.Rev > 0 {
		decisionKey = rid + ":" + strconv.FormatInt(ev.Rev, 10)
	}
	ackText := "Принято"
	awaitingReason := accepted && ev.AwaitingReason
	if errors.Is(handleErr, plugins.ErrIngressReplay) {
		accepted = true
		awaitingReason = false
		ackText = "Уже обработано ранее"
	} else if accepted {
		if strings.EqualFold(strings.TrimSpace(ev.Command), telegramActionCardCmd) && strings.EqualFold(strings.TrimSpace(ev.Action), "dismiss") {
			ackText = "Отклонено"
		} else if strings.EqualFold(strings.TrimSpace(ev.Command), telegramProposalCmd) {
			ackText = map[bool]string{true: "Отклонено", false: "Принято в работу"}[strings.EqualFold(strings.TrimSpace(ev.Action), "dismiss")]
		} else if isQuestionCallbackEvent(ev) {
			ackText = "Ответ принят"
		} else if strings.EqualFold(strings.TrimSpace(ev.Action), "return") && ev.AwaitingReason {
			ackText = "Ответьте на сообщение с причиной возврата"
		}
	} else {
		ackText = formatTelegramErrorReply(handleErr)
	}
	_ = ackClient.AckCallback(ctx, b.pluginID, TelegramAckCallbackParams{
		CallbackQueryID: cbID,
		MessageID:       ev.MessageID,
		DecisionKey:     decisionKey,
		Accepted:        accepted,
		AckText:         ackText,
		AwaitingReason:  awaitingReason,
		ReviewID:        strings.TrimSpace(ev.ReviewID),
		Rev:             ev.Rev,
	})
}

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

// TelegramProposalDeskActions is an optional extension of TelegramDeskActions
// providing remote take/dismiss decisions on pending proposal letters.
type TelegramProposalDeskActions interface {
	DecideProposal(ctx context.Context, letterID, rev int64, action string) (string, error)
}

type telegramFlatNotifyEvent struct {
	EventType   string   `json:"event_type"`
	TaskKey     string   `json:"task_key,omitempty"`
	GateLevel   string   `json:"gate_level,omitempty"`
	Title       string   `json:"title,omitempty"`
	Summary     string   `json:"summary,omitempty"`
	Options     []string `json:"options,omitempty"`
	Recommended int      `json:"recommended,omitempty"`
	DeepLinkURI string   `json:"deep_link_uri,omitempty"`
	ReviewID    string   `json:"review_id,omitempty"`
	LetterID    string   `json:"letter_id,omitempty"`
	Rev         int64    `json:"rev,omitempty"`
	QuestionID  string   `json:"question_id,omitempty"`
	ChatType    string   `json:"chat_type,omitempty"`
}

func buildTelegramFlatNotifyEvent(ev pluginapi.NotifyEvent) telegramFlatNotifyEvent {
	rev, _ := strconv.ParseInt(strings.TrimSpace(ev.Attributes["rev"]), 10, 64)
	flat := telegramFlatNotifyEvent{
		EventType:   string(ev.Kind),
		TaskKey:     strings.TrimSpace(ev.TaskKey),
		GateLevel:   strings.TrimSpace(ev.Attributes["gate_level"]),
		DeepLinkURI: strings.TrimSpace(ev.DeepLink),
		ReviewID:    strings.TrimSpace(ev.Attributes["review_id"]),
		LetterID:    strings.TrimSpace(ev.Attributes["letter_id"]),
		Rev:         max(rev, 0),
		QuestionID:  strings.TrimSpace(ev.Attributes["question_id"]),
		ChatType:    strings.TrimSpace(ev.Attributes["chat_type"]),
	}
	if ev.RedactionMode == pluginapi.NotifyRedactionMetadataOnly {
		return flat
	}
	flat.Title = ev.Title
	flat.Summary = ev.Summary
	flat.Options, flat.Recommended = extractQuestionOptionsFromAttributes(ev.Attributes)
	return flat
}

func isConfidentialityPrivate(raw string) bool {
	clean, _ := security.StripIngressUnicode(raw)
	vis := strings.TrimSpace(clean)
	return vis != "" && !strings.EqualFold(vis, string(plugins.NotifyVisibilityPublic))
}

// NotifyActionCard dispatches a single public Coordinator Action Card to Telegram
// with inline Approve/Dismiss buttons. Private cards are dropped fail-closed.
func (b *TelegramBridge) NotifyActionCard(ctx context.Context, card TelegramActionCard, dedupeSuffix string) error {
	if b == nil || card.ID <= 0 || isConfidentialityPrivate(card.Confidentiality) {
		return nil
	}
	ev := b.buildActionCardNotifyEvent(card, "private", dedupeSuffix)
	return b.Notify(ctx, ev, string(plugins.NotifyVisibilityPublic))
}

func (b *TelegramBridge) collectPendingCards(ctx context.Context) ([]string, error) {
	cardActions, ok := b.actions.(TelegramCardDeskActions)
	if !ok {
		return nil, nil
	}
	cards, err := cardActions.ListPendingCards(ctx)
	if err != nil {
		return nil, err
	}
	lines := make([]string, 0, len(cards))
	for _, card := range cards {
		if card.ID <= 0 || isConfidentialityPrivate(card.Confidentiality) {
			continue
		}
		lines = append(lines, formatActionCardPendingHTML(card, b.redactionMode))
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
	summary := actionCardNotifySummary(card, title)
	priority, risk := actionCardPriorityAndRisk(card.RiskLevel)
	dedupeKey := fmt.Sprintf("card:%d", card.ID)
	if s := strings.TrimSpace(dedupeSuffix); s != "" {
		dedupeKey += ":" + s
	}
	return pluginapi.NotifyEvent{
		SchemaVersion: pluginapi.NotifySchemaVersion,
		Kind:          pluginapi.NotifyEventDecisionBlocked,
		Priority:      priority,
		RiskLevel:     risk,
		RedactionMode: b.redactionMode,
		TaskKey:       taskKey,
		DedupeKey:     dedupeKey,
		OccurredAt:    b.now().UTC(),
		Title:         title,
		Summary:       summary,
		Attributes:    attrs,
	}
}

func actionCardPriorityAndRisk(riskLevel string) (pluginapi.NotifyPriority, pluginapi.NotifyRiskLevel) {
	switch strings.ToLower(strings.TrimSpace(riskLevel)) {
	case "critical":
		return pluginapi.NotifyPriorityP0, pluginapi.NotifyRiskHigh
	case string(pluginapi.NotifyRiskHigh):
		return pluginapi.NotifyPriorityP1, pluginapi.NotifyRiskHigh
	case string(pluginapi.NotifyRiskMedium):
		return pluginapi.NotifyPriorityP1, pluginapi.NotifyRiskMedium
	case string(pluginapi.NotifyRiskLow):
		return pluginapi.NotifyPriorityP2, pluginapi.NotifyRiskLow
	default:
		return pluginapi.NotifyPriorityP2, ""
	}
}

func actionCardNotifySummary(card TelegramActionCard, formattedTitle string) string {
	summary := strings.TrimSpace(card.Summary)
	if summary == "" {
		return ""
	}
	normSummary := sanitizeSingleLineText(summary, 0)
	if normSummary == "" {
		return ""
	}
	normTitle := sanitizeSingleLineText(card.Title, 0)
	if normTitle == "" {
		if sanitizeSingleLineText(summary, 140) == normSummary {
			return ""
		}
		return summary
	}
	if strings.EqualFold(normSummary, normTitle) || strings.EqualFold(normSummary, sanitizeSingleLineText(formattedTitle, 0)) {
		return ""
	}
	return summary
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
		if strings.HasPrefix(title, ref) {
			return title
		}
		return fmt.Sprintf("%s — %s", ref, title)
	case title != "":
		return title
	case ref != "":
		return ref
	default:
		return fmt.Sprintf("Карточка #%d", card.ID)
	}
}

func formatActionCardPendingHTML(card TelegramActionCard, redaction pluginapi.NotifyRedactionMode) string {
	ref := formatPendingTaskRef(card.TaskKey, card.Part)
	title := ""
	if redaction != pluginapi.NotifyRedactionMetadataOnly {
		title = sanitizeSingleLineText(cmp.Or(card.Title, card.Summary), 120)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "• <b>Карточка #%d</b>", card.ID)
	if ref != "" {
		fmt.Fprintf(&b, " · <code>%s</code>", html.EscapeString(ref))
	}
	if title != "" {
		fmt.Fprintf(&b, " — %s", html.EscapeString(title))
	}
	return b.String()
}

func formatPendingTaskRef(taskKey, part string) string {
	ref := sanitizeSingleLineText(taskKey, 64)
	if p := sanitizeSingleLineText(part, 32); p != "" {
		if ref != "" {
			return ref + " " + p
		}
		return p
	}
	return ref
}

func formatPendingItemHTML(item TelegramPendingItem, redaction pluginapi.NotifyRedactionMode) string {
	ref := cmp.Or(formatPendingTaskRef(item.TaskKey, item.Part), "Vernier")
	detail := ""
	switch {
	case item.ReviewID > 0:
		detail = fmt.Sprintf("review #%d", item.ReviewID)
	case strings.TrimSpace(item.QuestionID) != "":
		detail = "#" + sanitizeSingleLineText(item.QuestionID, 32)
	}
	title := ""
	if redaction != pluginapi.NotifyRedactionMetadataOnly {
		title = sanitizeSingleLineText(cmp.Or(item.Title, item.Summary), 120)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "• <code>%s</code>", html.EscapeString(ref))
	if detail != "" {
		fmt.Fprintf(&b, " · %s", html.EscapeString(detail))
	}
	if title != "" {
		fmt.Fprintf(&b, " — %s", html.EscapeString(title))
	}
	return b.String()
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

func (b *TelegramBridge) handleDecideProposalCommand(ctx context.Context, cmd pluginapi.IngressCommand) (string, error) {
	chatType := strings.ToLower(strings.TrimSpace(cmd.ChatType))
	if !b.policy.AllowRemoteDecisions || len(b.policy.AllowedUsers) != 1 || chatType != "private" {
		return "", fmt.Errorf("%w: proposal decisions require allow_remote_decisions=true, single allowed user, and private chat", plugins.ErrIngressDecisionForbidden)
	}
	ev, _ := ctx.Value(telegramEventCtxKey{}).(TelegramInboundEvent)
	letterID, err := strconv.ParseInt(strings.TrimSpace(ev.LetterID), 10, 64)
	if err != nil || letterID <= 0 {
		return "", errors.New("telegram bridge: decide_proposal requires positive letter_id")
	}
	rev := cmp.Or(ev.Rev, cmd.Rev)
	action := strings.ToLower(strings.TrimSpace(cmp.Or(ev.Action, cmd.Text)))
	if rev <= 0 || (action != "take" && action != "dismiss") {
		return "", errors.New("telegram bridge: decide_proposal requires positive rev and action take|dismiss")
	}
	propActions, ok := b.actions.(TelegramProposalDeskActions)
	if !ok {
		return "", errors.New("управление предложениями недоступно")
	}
	reply, err := propActions.DecideProposal(ctx, letterID, rev, action)
	if err != nil {
		return "", err
	}
	if text := strings.TrimSpace(reply); text != "" {
		return text, nil
	}
	if action == "take" {
		return fmt.Sprintf("✅ Предложение #%d принято в работу.", letterID), nil
	}
	return fmt.Sprintf("❌ Предложение #%d отклонено.", letterID), nil
}

func partitionPublicPendingItems(items []TelegramPendingItem, maxA1 int) (a4, a3, a2, a1 []TelegramPendingItem, totalA1 int) {
	if maxA1 <= 0 {
		maxA1 = maxPendingA1Questions
	}
	for _, item := range items {
		if isConfidentialityPrivate(item.Confidentiality) {
			continue
		}
		gate := cmp.Or(strings.ToUpper(strings.TrimSpace(item.GateLevel)), "A2")
		switch gate {
		case "A4":
			a4 = append(a4, item)
		case "A3":
			a3 = append(a3, item)
		case "A1":
			a1 = append(a1, item)
		default:
			a2 = append(a2, item)
		}
	}
	totalA1 = len(a1)
	if len(a1) > 1 {
		slices.SortStableFunc(a1, func(a, b TelegramPendingItem) int {
			idA, _ := strconv.ParseInt(strings.TrimSpace(a.QuestionID), 10, 64)
			idB, _ := strconv.ParseInt(strings.TrimSpace(b.QuestionID), 10, 64)
			return cmp.Compare(idB, idA)
		})
	}
	if len(a1) > maxA1 {
		a1 = a1[:maxA1]
	}
	return a4, a3, a2, a1, totalA1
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
