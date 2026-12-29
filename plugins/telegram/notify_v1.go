package telegram

import (
	"context"
	"encoding/json"
	"maps"
	"strconv"
	"strings"

	"vernier/pkg/pluginapi"
)

const notifyProviderID = "vrn-plugin-telegram"

// isCanonicalNotifySendParams reports whether raw JSON targets the canonical
// ADR-0064 notify.v1 envelope ({"event": {...}, ...}) rather than the legacy
// flat NotifySendPayload ({"event_type": "..."}).
func isCanonicalNotifySendParams(raw json.RawMessage) bool {
	return rawJSONHasKey(raw, "event")
}

func (p *Plugin) handleNotifySendV1(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := pluginapi.ParseNotifySendParams(raw)
	if err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
	}
	cfg, bot, router, err := p.requireState()
	if err != nil {
		return nil, err
	}
	effectiveMode := effectiveNotifyRedactionMode(cfg.RedactionMode, params.Event.RedactionMode)
	effectiveCfg := cfg
	effectiveCfg.RedactionMode = effectiveMode

	payload := notifyPayloadFromV1(params.Event, effectiveMode)
	ev := payload.NotifyEvent
	kb := selectNotifyKeyboardV1(ev, effectiveCfg, router)

	msgID, err := bot.SendMessage(ctx, SendMessageParams{
		ChatID:                cfg.ChatID,
		Text:                  FormatHTMLNotifyPayload(payload, effectiveMode),
		ParseMode:             ParseModeHTML,
		ReplyMarkup:           kb,
		DisableWebPagePreview: true,
	})
	if err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeUnavailable, err.Error())
	}
	router.TrackMessage(CorrelationEntry{
		MessageID:  msgID,
		TaskKey:    sanitizeSingleLine(ev.TaskKey),
		QuestionID: sanitizeSingleLine(ev.QuestionID),
		ReviewID:   sanitizeSingleLine(ev.ReviewID),
		Rev:        ev.Rev,
	})
	return pluginapi.NotifySendResult{
		Delivered: true,
		MessageID: strconv.FormatInt(msgID, 10),
		Provider:  notifyProviderID,
	}, nil
}

func effectiveNotifyRedactionMode(cfgMode string, eventMode pluginapi.NotifyRedactionMode) string {
	if strings.TrimSpace(cfgMode) == RedactionMetadataOnly || eventMode == pluginapi.NotifyRedactionMetadataOnly {
		return RedactionMetadataOnly
	}
	return RedactionSummary
}

func notifyPayloadFromV1(ev pluginapi.NotifyEvent, effectiveMode string) NotifySendPayload {
	attrs := maps.Clone(ev.Attributes)
	eventType := sanitizeSingleLine(firstNonEmpty(lookupNotifyAttr(attrs, "event_type"), string(ev.Kind)))
	gateLevel := sanitizeSingleLine(lookupNotifyAttr(attrs, "gate_level"))
	cardKind := sanitizeSingleLine(lookupNotifyAttr(attrs, "card_kind"))
	if gateLevel == "" && cardKind != "" {
		gateLevel = "CARD"
	}
	reviewID := sanitizeSingleLine(firstNonEmpty(lookupNotifyAttr(attrs, "review_id"), lookupNotifyAttr(attrs, "card_id")))
	questionID := sanitizeSingleLine(lookupNotifyAttr(attrs, "question_id"))
	letterID := sanitizeSingleLine(firstNonEmpty(lookupNotifyAttr(attrs, "letter_id"), lookupNotifyAttr(attrs, "proposal_id")))
	chatType := sanitizeSingleLine(lookupNotifyAttr(attrs, "chat_type"))
	rev := parsePositiveInt64(lookupNotifyAttr(attrs, "rev"))
	if rev <= 0 {
		rev = parseStateDigestRev(ev.StateDigest)
	}
	options, recommended := extractNotifyOptions(attrs)

	summary := ev.Summary
	if strings.TrimSpace(summary) == "" && effectiveMode != RedactionMetadataOnly && len(ev.DigestItems) > 0 {
		summary = formatNotifyDigestSummary(ev.DigestItems)
	}

	return NotifySendPayload{
		NotifyEvent: NotifyEvent{
			EventType:   eventType,
			TaskKey:     sanitizeSingleLine(ev.TaskKey),
			GateLevel:   gateLevel,
			Title:       ev.Title,
			Summary:     summary,
			Options:     options,
			Recommended: recommended,
			DeepLinkURI: sanitizeSingleLine(ev.DeepLink),
			ReviewID:    reviewID,
			LetterID:    letterID,
			Rev:         rev,
			QuestionID:  questionID,
			ChatType:    chatType,
		},
		NotifyDetails: NotifyDetails{
			Attributes: attrs,
		},
	}
}

func selectNotifyKeyboardV1(ev NotifyEvent, cfg PluginConfig, router *InboundRouter) *InlineKeyboardMarkup {
	if kb := selectNotifyKeyboardWithProposal(ev, cfg, router); kb != nil {
		return kb
	}
	if !router.CanAcceptRemoteDecision(effectiveChatType(cfg.ChatID, ev.ChatType)) {
		return nil
	}
	if !strings.EqualFold(strings.TrimSpace(ev.EventType), string(pluginapi.NotifyEventDecisionBlocked)) ||
		!strings.EqualFold(strings.TrimSpace(ev.GateLevel), "A4") ||
		strings.TrimSpace(ev.ReviewID) != "" ||
		strings.TrimSpace(ev.QuestionID) != "" ||
		strings.TrimSpace(ev.LetterID) != "" ||
		strings.TrimSpace(ev.TaskKey) == "" {
		return nil
	}
	kb := BuildMergeKeyboard([]MergeCandidate{{TaskKey: ev.TaskKey, Rev: ev.Rev}}, false)
	if kb == nil {
		return nil
	}
	if safeURL := sanitizeHTTPSLink(ev.DeepLinkURI); safeURL != "" {
		kb.InlineKeyboard = append(kb.InlineKeyboard, []InlineKeyboardButton{{Text: "Открыть в Vernier", URL: safeURL}})
	}
	return kb
}

func extractNotifyOptions(attrs map[string]string) ([]string, int) {
	if len(attrs) == 0 {
		return nil, 0
	}
	rawRec, _ := strconv.Atoi(strings.TrimSpace(lookupNotifyAttr(attrs, "recommended_idx", "recommended")))
	opts := make([]string, 0, maxQuestionOptions)
	mappedRec := 0
	for i := 1; i <= maxQuestionOptions; i++ {
		if v := strings.TrimSpace(lookupNotifyAttr(attrs, "option_"+strconv.Itoa(i))); v != "" {
			opts = append(opts, v)
			if i == rawRec {
				mappedRec = len(opts)
			}
		}
	}
	if len(opts) == 0 {
		return nil, 0
	}
	return opts, mappedRec
}

func parsePositiveInt64(raw string) int64 {
	v, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || v <= 0 {
		return 0
	}
	return v
}

func parseStateDigestRev(digest string) int64 {
	rest, ok := strings.CutPrefix(strings.TrimSpace(digest), "rev-")
	if !ok {
		return 0
	}
	return parsePositiveInt64(rest)
}

func formatNotifyDigestSummary(items []pluginapi.NotifyDigestItem) string {
	lines := make([]string, 0, len(items))
	for _, item := range items {
		var parts []string
		if tk := sanitizeSingleLine(item.TaskKey); tk != "" {
			parts = append(parts, tk)
		}
		if title := sanitizeSingleLine(item.Title); title != "" {
			parts = append(parts, title)
		} else if kind := sanitizeSingleLine(string(item.Kind)); kind != "" {
			parts = append(parts, kind)
		}
		if len(parts) > 0 {
			lines = append(lines, "• "+strings.Join(parts, " — "))
		}
	}
	return strings.Join(lines, "\n")
}
