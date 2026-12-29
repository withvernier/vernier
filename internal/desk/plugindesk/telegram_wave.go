package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

const (
	telegramMethodEditMessage = "telegram/edit_message"
	telegramWaveCommand       = "wave"
	telegramWaveActionCmd     = "wave_action"
	telegramWavePrefix        = "w:"
)

var (
	telegramStreamEditInterval = 1200 * time.Millisecond
	waveParallelValueRe        = regexp.MustCompile(`^[1-9][0-9]?$`)
	waveBudgetValueRe          = regexp.MustCompile(`^(0|[1-9][0-9]{0,2})$`)
)

// TelegramInlineButton matches Telegram Bot API InlineKeyboardButton JSON shape.
type TelegramInlineButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data,omitempty"`
}

// TelegramInlineKeyboardMarkup matches Telegram Bot API InlineKeyboardMarkup JSON shape.
type TelegramInlineKeyboardMarkup struct {
	InlineKeyboard [][]TelegramInlineButton `json:"inline_keyboard"`
}

// TelegramEditMessageParams carries parameters for telegram/edit_message.
type TelegramEditMessageParams struct {
	MessageID             int64                         `json:"message_id"`
	Text                  string                        `json:"text"`
	ParseMode             string                        `json:"parse_mode,omitempty"`
	ReplyMarkup           *TelegramInlineKeyboardMarkup `json:"reply_markup,omitempty"`
	DisableWebPagePreview bool                          `json:"disable_web_page_preview,omitempty"`
}

// TelegramEditMessageResult carries the result of telegram/edit_message.
type TelegramEditMessageResult struct {
	MessageID   int64 `json:"message_id"`
	NotModified bool  `json:"not_modified,omitempty"`
}

// TelegramEditMessageClient is an optional extension of TelegramPluginClient for in-place edits.
type TelegramEditMessageClient interface {
	EditMessage(ctx context.Context, pluginID string, params TelegramEditMessageParams) (TelegramEditMessageResult, error)
}

// TelegramWaveState describes current Coordinator wave settings for /wave controls.
type TelegramWaveState struct {
	Mode         string `json:"mode"`
	MaxParallel  int    `json:"max_parallel"`
	WaveBudget   int    `json:"wave_budget"`
	ActiveRuns   int    `json:"active_runs,omitempty"`
	PendingCards int    `json:"pending_cards,omitempty"`
}

// TelegramWaveDeskActions is an optional extension of TelegramDeskActions for /wave controls.
type TelegramWaveDeskActions interface {
	GetWaveState(ctx context.Context) (TelegramWaveState, error)
	UpdateWaveControl(ctx context.Context, action, value string) (TelegramWaveState, error)
}

// TelegramStreamingDeskActions is an optional extension of TelegramDeskActions for live Chief streaming.
type TelegramStreamingDeskActions interface {
	SendCoordinatorPromptStream(ctx context.Context, text string, onDelta func(delta string)) (reply string, err error)
}

// EditMessage invokes telegram/edit_message on vrn-plugin-telegram after checking outbound safety.
func (c *registryTelegramClient) EditMessage(ctx context.Context, pluginID string, params TelegramEditMessageParams) (TelegramEditMessageResult, error) {
	var res TelegramEditMessageResult
	if params.MessageID <= 0 {
		return res, errors.New("telegram bridge: positive message_id is required for edit_message")
	}
	if err := plugins.CheckOutboundCommentSafe(params.Text); err != nil {
		return res, err
	}
	return res, c.callRPC(ctx, pluginID, telegramMethodEditMessage, params, &res)
}

// BuildWaveControlKeyboard builds the inline keyboard for /wave controls.
func BuildWaveControlKeyboard(state TelegramWaveState) *TelegramInlineKeyboardMarkup {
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
	return &TelegramInlineKeyboardMarkup{
		InlineKeyboard: [][]TelegramInlineButton{
			{
				{Text: modeLabel("armed", "🟢 Armed"), CallbackData: telegramWavePrefix + "mode:armed"},
				{Text: modeLabel("suggest", "🟡 Suggest"), CallbackData: telegramWavePrefix + "mode:suggest"},
				{Text: modeLabel("paused", "⏸ Paused"), CallbackData: telegramWavePrefix + "mode:paused"},
			},
			{
				{Text: "➖ Параллель", CallbackData: telegramWavePrefix + "parallel:dec"},
				{Text: "⚡ " + parallelVal, CallbackData: telegramWavePrefix + "refresh"},
				{Text: "➕ Параллель", CallbackData: telegramWavePrefix + "parallel:inc"},
			},
			{
				{Text: "➖ Бюджет", CallbackData: telegramWavePrefix + "budget:dec"},
				{Text: "🎯 " + budgetVal, CallbackData: telegramWavePrefix + "budget:unlim"},
				{Text: "➕ Бюджет", CallbackData: telegramWavePrefix + "budget:inc"},
			},
		},
	}
}

// FormatWaveControlHTML renders the /wave control panel in Telegram HTML.
func FormatWaveControlHTML(state TelegramWaveState) string {
	mode := cmp.Or(strings.ToLower(strings.TrimSpace(state.Mode)), "unknown")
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

func validateWaveControlAction(action, value string) (string, string, error) {
	act := strings.ToLower(strings.TrimSpace(action))
	val := strings.ToLower(strings.TrimSpace(value))
	switch act {
	case "refresh":
		return act, "", nil
	case "mode":
		if val == "armed" || val == "suggest" || val == "paused" {
			return act, val, nil
		}
	case "parallel":
		if val == "dec" || val == "inc" || waveParallelValueRe.MatchString(val) {
			return act, val, nil
		}
	case "budget":
		if val == "dec" || val == "inc" || val == "unlim" || waveBudgetValueRe.MatchString(val) {
			return act, val, nil
		}
	}
	return "", "", fmt.Errorf("telegram bridge: invalid wave action %q:%q", action, value)
}

func (b *TelegramBridge) handleWaveCommand(ctx context.Context) error {
	waveActions, ok := b.actions.(TelegramWaveDeskActions)
	if !ok {
		return errors.New("управление волной недоступно")
	}
	st, err := waveActions.GetWaveState(ctx)
	if err != nil {
		return err
	}
	var markup any
	if b.policy.AllowRemoteDecisions && len(b.policy.AllowedUsers) == 1 {
		markup = BuildWaveControlKeyboard(st)
	}
	setTelegramReplyFull(ctx, FormatWaveControlHTML(st), telegramParseModeHTML, false, markup)
	return nil
}

func (b *TelegramBridge) handleWaveActionCommand(ctx context.Context, cmd pluginapi.IngressCommand) error {
	chatType := strings.ToLower(strings.TrimSpace(cmd.ChatType))
	if !b.policy.AllowRemoteDecisions || len(b.policy.AllowedUsers) != 1 || chatType != "private" {
		return fmt.Errorf("%w: wave controls require allow_remote_decisions=true, single allowed user, and private chat", plugins.ErrIngressDecisionForbidden)
	}
	ev, _ := ctx.Value(telegramEventCtxKey{}).(TelegramInboundEvent)
	action, value, err := validateWaveControlAction(ev.Action, cmp.Or(ev.Text, cmd.Text))
	if err != nil {
		return err
	}
	waveActions, ok := b.actions.(TelegramWaveDeskActions)
	if !ok {
		return errors.New("управление волной недоступно")
	}
	st, err := waveActions.UpdateWaveControl(ctx, action, value)
	if err != nil {
		return err
	}
	panel := FormatWaveControlHTML(st)
	kb := BuildWaveControlKeyboard(st)
	if editClient, canEdit := b.client.(TelegramEditMessageClient); canEdit && ev.MessageID > 0 {
		if _, editErr := editClient.EditMessage(ctx, b.pluginID, TelegramEditMessageParams{
			MessageID:             ev.MessageID,
			Text:                  panel,
			ParseMode:             telegramParseModeHTML,
			ReplyMarkup:           kb,
			DisableWebPagePreview: true,
		}); editErr == nil {
			return nil
		} else {
			slog.Warn(fmt.Sprintf("telegram bridge: wave panel edit failed: %v", sanitizeTelegramErrorForLog(editErr)))
		}
	}
	setTelegramReplyFull(ctx, panel, telegramParseModeHTML, false, kb)
	return nil
}

type (
	telegramReplyMarkupCtxKey struct{}
	telegramReplyMarkupState  struct {
		markup any
	}
)

func setTelegramReplyFull(ctx context.Context, text, parseMode string, awaitingReturnReason bool, replyMarkup any) {
	setTelegramReplyState(ctx, text, parseMode, awaitingReturnReason)
	if dst, ok := ctx.Value(telegramReplyMarkupCtxKey{}).(*telegramReplyMarkupState); ok && dst != nil {
		dst.markup = replyMarkup
	}
}

type telegramStreamSession struct {
	bridge     *TelegramBridge
	ev         TelegramInboundEvent
	editClient TelegramEditMessageClient
	stopTyping func()
	interval   time.Duration

	mu       sync.Mutex
	buf      strings.Builder
	lastSent string
	lastEdit time.Time

	sendMu sync.Mutex
	msgID  int64
}

func (s *telegramStreamSession) appendDelta(ctx context.Context, delta string) {
	if delta == "" || ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	s.buf.WriteString(delta)
	s.mu.Unlock()
	s.flushPreview(ctx, false)
}

func (s *telegramStreamSession) flushPreview(ctx context.Context, force bool) {
	s.mu.Lock()
	now := s.bridge.now()
	if !force && !s.lastEdit.IsZero() && now.Sub(s.lastEdit) < s.interval {
		s.mu.Unlock()
		return
	}
	raw := strings.TrimSpace(s.buf.String())
	if raw == "" || raw == s.lastSent || plugins.CheckOutboundCommentSafe(raw) != nil {
		s.mu.Unlock()
		return
	}
	preview := RenderMarkdownToTelegramHTML(raw)
	if plugins.CheckOutboundCommentSafe(preview) != nil {
		s.mu.Unlock()
		return
	}
	chunks := chunkTelegramMessage(preview, telegramParseModeHTML, maxTelegramReplyRunes)
	if len(chunks) == 0 {
		s.mu.Unlock()
		return
	}
	s.lastEdit = now
	s.mu.Unlock()

	justCreated, sent := s.sendPreviewChunk(ctx, chunks[0])
	if justCreated {
		s.stopTyping()
	}
	if sent {
		s.mu.Lock()
		s.lastSent = raw
		s.mu.Unlock()
	}
}

func (s *telegramStreamSession) sendPreviewChunk(ctx context.Context, chunk string) (justCreated, sent bool) {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	if ctx.Err() != nil {
		return false, false
	}
	if s.msgID == 0 {
		if id := s.bridge.sendStreamInitialReply(ctx, s.ev, chunk); id > 0 {
			s.msgID = id
			return true, true
		}
		return false, false
	}
	if _, err := s.editClient.EditMessage(ctx, s.bridge.pluginID, TelegramEditMessageParams{
		MessageID:             s.msgID,
		Text:                  chunk,
		ParseMode:             telegramParseModeHTML,
		DisableWebPagePreview: true,
	}); err != nil {
		return false, false
	}
	return false, true
}

func (s *telegramStreamSession) currentState() (msgID int64, buffered string) {
	s.sendMu.Lock()
	msgID = s.msgID
	s.sendMu.Unlock()
	s.mu.Lock()
	buffered = strings.TrimSpace(s.buf.String())
	s.mu.Unlock()
	return msgID, buffered
}

func (b *TelegramBridge) sendStreamInitialReply(ctx context.Context, ev TelegramInboundEvent, text string) int64 {
	res, err := b.client.Reply(ctx, b.pluginID, TelegramReplyParams{
		Text:                  text,
		ParseMode:             telegramParseModeHTML,
		ReplyToMessageID:      ev.MessageID,
		TaskKey:               strings.TrimSpace(ev.TaskKey),
		QuestionID:            strings.TrimSpace(ev.QuestionID),
		ReviewID:              strings.TrimSpace(ev.ReviewID),
		Rev:                   ev.Rev,
		DisableWebPagePreview: true,
	})
	if err != nil {
		slog.Warn(fmt.Sprintf("telegram bridge: streaming initial reply failed: %v", sanitizeTelegramErrorForLog(err)))
		return 0
	}
	return res.MessageID
}

func (b *TelegramBridge) deliverStreamingFinal(
	ctx context.Context, ev TelegramInboundEvent, editClient TelegramEditMessageClient,
	msgID int64, finalRaw string,
) {
	finalHTML, parseMode := RenderMarkdownToTelegramHTML(finalRaw), telegramParseModeHTML
	if plugins.CheckOutboundCommentSafe(finalRaw) != nil || plugins.CheckOutboundCommentSafe(finalHTML) != nil {
		finalHTML, parseMode = telegramSecretBlockedMsg, ""
	}
	if msgID <= 0 {
		b.sendReplyWithParseMode(ctx, ev, finalHTML, parseMode)
		return
	}
	chunks := chunkTelegramMessage(finalHTML, parseMode, maxTelegramReplyRunes)
	if len(chunks) == 0 {
		return
	}
	if _, editErr := editClient.EditMessage(ctx, b.pluginID, TelegramEditMessageParams{
		MessageID:             msgID,
		Text:                  chunks[0],
		ParseMode:             parseMode,
		DisableWebPagePreview: true,
	}); editErr != nil {
		b.sendReplyWithParseMode(ctx, ev, finalHTML, parseMode)
		return
	}
	for _, extra := range chunks[1:] {
		_, _ = b.client.Reply(ctx, b.pluginID, TelegramReplyParams{
			Text:                  extra,
			ParseMode:             parseMode,
			DisableWebPagePreview: true,
		})
	}
}

func (b *TelegramBridge) runStreamingPromptWorker(
	ctx context.Context, ev TelegramInboundEvent, text string,
	streamActions TelegramStreamingDeskActions, editClient TelegramEditMessageClient,
) {
	stopTyping := b.startTypingHeartbeat(ctx)
	defer stopTyping()

	interval := telegramStreamEditInterval
	if interval <= 0 {
		interval = 1200 * time.Millisecond
	}
	sess := &telegramStreamSession{
		bridge:     b,
		ev:         ev,
		editClient: editClient,
		stopTyping: stopTyping,
		interval:   interval,
	}

	reply, pErr := streamActions.SendCoordinatorPromptStream(ctx, text, func(delta string) {
		sess.appendDelta(ctx, delta)
	})
	stopTyping()
	if ctx.Err() != nil {
		return
	}

	msgID, buffered := sess.currentState()
	if pErr != nil {
		slog.Warn(fmt.Sprintf("telegram bridge: coordinator stream prompt failed: %v", sanitizeTelegramErrorForLog(pErr)))
		errText := formatTelegramErrorReply(pErr)
		if msgID > 0 {
			if _, editErr := editClient.EditMessage(ctx, b.pluginID, TelegramEditMessageParams{
				MessageID:             msgID,
				Text:                  errText,
				DisableWebPagePreview: true,
			}); editErr == nil {
				return
			}
		}
		b.sendReply(ctx, ev, errText)
		return
	}

	finalRaw := cmp.Or(strings.TrimSpace(reply), buffered, "Сообщение передано Координатору.")
	b.deliverStreamingFinal(ctx, ev, editClient, msgID, finalRaw)
}
