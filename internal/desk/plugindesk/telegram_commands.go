package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

const (
	telegramMethodChatAction = "telegram/chat_action"
	telegramParseModeHTML    = "HTML"
	telegramSecretBlockedMsg = "⚠️ Ответ скрыт фильтром безопасности (обнаружен возможный секрет)."
	maxTelegramErrorRunes    = 220
)

var telegramTypingInterval = 4 * time.Second

type telegramEventCtxKey struct{}

// TelegramChatActionParams carries parameters for the telegram/chat_action RPC.
type TelegramChatActionParams struct {
	Action string `json:"action"`
}

// TelegramChatActionClient is an optional extension of TelegramPluginClient for chat actions (e.g. typing).
type TelegramChatActionClient interface {
	SendChatAction(ctx context.Context, pluginID, action string) error
}

// TelegramPendingItem describes a pending A1 question, A2 review, or A3 critical blocker.
type TelegramPendingItem struct {
	GateLevel       string
	Kind            string
	TaskKey         string
	Part            string
	Title           string
	Summary         string
	QuestionID      string
	ReviewID        int64
	Rev             int64
	Confidentiality string
}

// TelegramExtendedDeskActions is an optional extension of TelegramDeskActions
// providing /pending, /pause, /resume, and Coordinator mode inspection.
type TelegramExtendedDeskActions interface {
	ListPending(ctx context.Context) ([]TelegramPendingItem, error)
	SetCoordinatorPaused(ctx context.Context, paused bool) (string, error)
	GetCoordinatorMode(ctx context.Context) (string, error)
}

// SendChatAction invokes the telegram/chat_action JSON-RPC method on vrn-plugin-telegram.
func (c *registryTelegramClient) SendChatAction(ctx context.Context, pluginID, action string) error {
	action = strings.TrimSpace(action)
	if action == "" {
		return errors.New("telegram bridge: chat action is required")
	}
	var out any
	return c.callRPC(ctx, pluginID, telegramMethodChatAction, TelegramChatActionParams{Action: action}, &out)
}

// RecordProcessedEvents feeds non-private Desk event volume into the bridge's InterventionBudget.
func (b *TelegramBridge) RecordProcessedEvents(count int) {
	if b != nil && b.dispatcher != nil {
		b.dispatcher.RecordProcessedEvents(count)
	}
}

// RecordProcessedEventKind feeds non-exempt Desk event volume into the bridge's InterventionBudget.
func (b *TelegramBridge) RecordProcessedEventKind(kind string, count int) {
	if b != nil && b.dispatcher != nil {
		b.dispatcher.RecordProcessedEventKind(kind, count)
	}
}

func (b *TelegramBridge) handlePrompt(ctx context.Context, cmd pluginapi.IngressCommand) error {
	if qid, answer, ok := parseQuickQuestionAnswer(cmd.Text); ok {
		return captureTelegramReply(ctx, fmt.Sprintf("Ответ на вопрос #%s записан.", qid), func() (string, error) {
			return b.actions.AnswerQuestion(ctx, "", qid, answer)
		})
	}
	promptText := b.applyDeveloperPromptContext(cmd.Text)
	b.sendTypingBestEffort(ctx)
	ev, _ := ctx.Value(telegramEventCtxKey{}).(TelegramInboundEvent)
	if b.dispatchPromptAsync(ev, promptText) {
		return nil
	}
	return captureTelegramReply(ctx, "Сообщение передано Координатору.", func() (string, error) {
		return b.actions.SendCoordinatorPrompt(ctx, promptText)
	})
}

func (b *TelegramBridge) dispatchPromptAsync(ev TelegramInboundEvent, text string) bool {
	b.mu.Lock()
	if !b.running || b.lifeCtx == nil {
		b.mu.Unlock()
		return false
	}
	workerCtx := b.lifeCtx
	b.promptWG.Add(1)
	b.mu.Unlock()
	go b.runPromptWorker(workerCtx, ev, text)
	return true
}

func (b *TelegramBridge) runPromptWorker(ctx context.Context, ev TelegramInboundEvent, text string) {
	defer b.promptWG.Done()
	select {
	case b.promptSem <- struct{}{}:
		defer func() { <-b.promptSem }()
	case <-ctx.Done():
		return
	}
	stopTyping := b.startTypingHeartbeat(ctx)
	defer stopTyping()
	if streamActions, hasStream := b.actions.(TelegramStreamingDeskActions); hasStream {
		if editClient, hasEdit := b.client.(TelegramEditMessageClient); hasEdit {
			stopTyping()
			b.runStreamingPromptWorker(ctx, ev, text, streamActions, editClient)
			return
		}
	}
	reply, err := b.actions.SendCoordinatorPrompt(ctx, text)
	stopTyping()
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		slog.Warn(fmt.Sprintf("telegram bridge: coordinator prompt failed: %v", sanitizeTelegramErrorForLog(err)))
		b.sendReply(ctx, ev, formatTelegramErrorReply(err))
		return
	}
	textOut := RenderMarkdownToTelegramHTML(cmp.Or(strings.TrimSpace(reply), "Сообщение передано Координатору."))
	b.sendReplyWithParseMode(ctx, ev, textOut, telegramParseModeHTML)
}

func (b *TelegramBridge) startTypingHeartbeat(ctx context.Context) func() {
	b.sendTypingBestEffort(ctx)
	interval := telegramTypingInterval
	if interval <= 0 {
		return func() {}
	}
	hbCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-ticker.C:
				if hbCtx.Err() != nil {
					return
				}
				b.sendTypingBestEffort(hbCtx)
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func (b *TelegramBridge) sendTypingBestEffort(ctx context.Context) {
	c, ok := b.client.(TelegramChatActionClient)
	if !ok {
		return
	}
	if err := c.SendChatAction(ctx, b.pluginID, "typing"); err != nil {
		slog.Warn(fmt.Sprintf("telegram bridge: chat_action typing failed: %v", sanitizeTelegramErrorForLog(err)))
	}
}

func (b *TelegramBridge) handleCommand(ctx context.Context, cmd pluginapi.IngressCommand) error {
	switch cmd.Action {
	case "start", "help":
		return captureTelegramReply(ctx, "", func() (string, error) { return b.formatHelpMessage(ctx), nil })
	case "status":
		return captureTelegramReply(ctx, "Смена активна, блокировок нет.", func() (string, error) { return b.handleStatusCommand(ctx) })
	case "pending":
		return captureTelegramHTMLReply(ctx, "Очередь решений пуста.", func() (string, error) { return b.handlePendingCommand(ctx) })
	case "pause":
		return captureTelegramReply(ctx, "Координатор поставлен на паузу.", func() (string, error) { return b.handlePauseCommand(ctx, true) })
	case "resume":
		return captureTelegramReply(ctx, "Координатор возобновлён.", func() (string, error) { return b.handlePauseCommand(ctx, false) })
	case telegramWaveCommand:
		return b.handleWaveCommand(ctx)
	case telegramWaveActionCmd:
		return b.handleWaveActionCommand(ctx, cmd)
	case telegramMergeCommand:
		return b.handleMergeCommand(ctx, cmd)
	case telegramMergeActionCmd:
		return b.handleMergeActionCommand(ctx, cmd)
	case telegramReloadCommand:
		return b.handleReloadCommand(ctx, cmd)
	case telegramReloadActionCmd:
		return b.handleReloadActionCommand(ctx, cmd)
	case telegramDeveloperCommand:
		return b.handleDeveloperCommand(ctx, cmd)
	case telegramDeveloperActionCmd:
		return b.handleDeveloperActionCommand(ctx, cmd)
	case telegramWatchCommand:
		return captureTelegramReply(ctx, "", func() (string, error) { return b.handleWatchCommand(cmd) })
	case telegramUnwatchCommand:
		return captureTelegramReply(ctx, "", func() (string, error) { return b.handleUnwatchCommand(cmd) })
	case "stop":
		if strings.TrimSpace(cmd.TaskKey) == "" {
			return errors.New("telegram bridge: stop requires task_key")
		}
		return captureTelegramReply(ctx, fmt.Sprintf("Остановка %s выполнена.", cmd.TaskKey), func() (string, error) { return b.actions.StopTaskRun(ctx, cmd.TaskKey) })
	case telegramAwaitReturnCmd:
		if cmd.ReviewID <= 0 || cmd.Rev <= 0 {
			return errors.New("telegram bridge: await_return_reason requires review_id and rev")
		}
		setTelegramReplyState(ctx, fmt.Sprintf("Ответьте на это сообщение с причиной возврата для review #%d (rev %d).", cmd.ReviewID, cmd.Rev), "", true)
		return nil
	case telegramActionCardCmd:
		return captureTelegramReply(ctx, "", func() (string, error) { return b.handleDecideCardCommand(ctx, cmd) })
	case telegramAnswerQuestionCmd:
		return captureTelegramReply(ctx, "", func() (string, error) { return b.handleAnswerQuestionCallback(ctx, cmd) })
	default:
		return fmt.Errorf("telegram bridge: unsupported command %q", cmd.Action)
	}
}

func (b *TelegramBridge) handleStatusCommand(ctx context.Context) (string, error) {
	summary, err := b.actions.GetShiftStatus(ctx)
	if err != nil {
		return "", err
	}
	summary = strings.TrimSpace(summary)
	if ext, ok := b.actions.(TelegramExtendedDeskActions); ok && !strings.Contains(summary, "Режим Координатора") {
		if mode, mErr := ext.GetCoordinatorMode(ctx); mErr == nil && strings.TrimSpace(mode) != "" {
			if summary == "" {
				summary = "Режим Координатора: " + strings.TrimSpace(mode)
			} else {
				summary += "\nРежим Координатора: " + strings.TrimSpace(mode)
			}
		}
	}
	return summary, nil
}

func (b *TelegramBridge) formatHelpMessage(ctx context.Context) string {
	decisionsState := "выключены"
	if b.policy.AllowRemoteDecisions {
		decisionsState = "включены"
	}
	mode := "неизвестно"
	if ext, ok := b.actions.(TelegramExtendedDeskActions); ok {
		if m, err := ext.GetCoordinatorMode(ctx); err == nil && strings.TrimSpace(m) != "" {
			mode = strings.TrimSpace(m)
		}
	}
	return strings.Join([]string{
		"Команды Vernier:",
		"/status — сводка смены и активные запуски",
		"/pending — очередь решений (A1/A2/A3) и кнопки приёмки",
		"/task <текст> — отправить задачу Координатору",
		"/watch [TASK-N] — подписаться на события задачи или показать подписки",
		"/unwatch <TASK-N> — снять подписку на задачу",
		"/stop VRN-N — остановить активный запуск задачи",
		"/pause — поставить Координатор на паузу",
		"/resume — возобновить работу Координатора",
		"/wave — управление волной (режим, параллельность, бюджет)",
		"/merge [VRN-N|all] — слияние готовых задач (A4)",
		"/reload — пересборка и перезапуск текущего проекта",
		"/developer [on|off|fleet|logs|doctor|git|breaker|retry|prune] — режим разработчика и пульт Desk",
		"/help — показать эту справку",
		"",
		fmt.Sprintf("Режим Координатора: %s", mode),
		fmt.Sprintf("Удалённые решения: %s", decisionsState),
	}, "\n")
}

func (b *TelegramBridge) handlePauseCommand(ctx context.Context, paused bool) (string, error) {
	ext, ok := b.actions.(TelegramExtendedDeskActions)
	if !ok {
		return "", errors.New("управление паузой Координатора недоступно")
	}
	mode, err := ext.SetCoordinatorPaused(ctx, paused)
	if err != nil {
		return "", err
	}
	mode = strings.TrimSpace(mode)
	if paused {
		return fmt.Sprintf("Координатор поставлен на паузу (режим: %s).", cmp.Or(mode, "paused")), nil
	}
	return fmt.Sprintf("Координатор возобновлён (режим: %s).", cmp.Or(mode, "armed")), nil
}

func (b *TelegramBridge) handlePendingCommand(ctx context.Context) (string, error) {
	ext, hasExt := b.actions.(TelegramExtendedDeskActions)
	_, hasCards := b.actions.(TelegramCardDeskActions)
	if !hasExt && !hasCards {
		return "", errors.New("список ожидающих решений недоступен")
	}
	cardLines, err := b.collectPendingCards(ctx)
	if err != nil {
		return "", err
	}
	var items []TelegramPendingItem
	if hasExt {
		items, err = ext.ListPending(ctx)
		if err != nil {
			return "", err
		}
	}
	a4, a3, a2, a1, totalA1 := partitionPublicPendingItems(items, maxPendingA1Questions)
	total := len(cardLines) + len(a4) + len(a3) + len(a2) + totalA1
	if total == 0 {
		return "Очередь решений пуста.", nil
	}
	sections := []string{fmt.Sprintf("<b>Ожидают решения (%d)</b>", total)}
	if len(cardLines) > 0 {
		sections = append(sections, "<b>⚡ Карточки Координатора</b>\n"+strings.Join(cardLines, "\n"))
	}
	if len(a3) > 0 {
		sections = append(sections, formatPendingSectionHTML("🚨 Блокеры (A3)", a3, b.redactionMode))
	}
	if len(a4) > 0 {
		sections = append(sections, formatPendingSectionHTML("🔀 Слияния (A4)", a4, b.redactionMode))
		b.attachPendingMergeKeyboard(ctx, a4)
	}
	if len(a2) > 0 {
		sections = append(sections, formatPendingSectionHTML("📋 Приёмка (A2)", a2, b.redactionMode))
	}
	if len(a1) > 0 {
		header := "💬 Вопросы (A1)"
		if totalA1 > len(a1) {
			header = fmt.Sprintf("💬 Вопросы (A1, показаны %d из %d)", len(a1), totalA1)
		}
		sections = append(sections, formatPendingSectionHTML(header, a1, b.redactionMode))
		sections = append(sections, telegramA1SwipeHint)
	}
	return strings.Join(sections, "\n\n"), nil
}

func formatPendingSectionHTML(title string, items []TelegramPendingItem, redaction pluginapi.NotifyRedactionMode) string {
	lines := make([]string, 0, len(items)+1)
	lines = append(lines, "<b>"+title+"</b>")
	for _, item := range items {
		lines = append(lines, formatPendingItemHTML(item, redaction))
	}
	return strings.Join(lines, "\n")
}

func (b *TelegramBridge) handleGateError(ctx context.Context, ev TelegramInboundEvent, cmd pluginapi.IngressCommand, err error) {
	slog.Warn(fmt.Sprintf("telegram bridge: inbound %s (update=%s) failed: %v", cmd.Kind, cmd.UpdateID, sanitizeTelegramErrorForLog(err)))
	if !b.shouldReplyToGateError(cmd, err) {
		return
	}
	b.sendReply(ctx, ev, formatTelegramErrorReply(err))
}

func (b *TelegramBridge) shouldReplyToGateError(cmd pluginapi.IngressCommand, err error) bool {
	if errors.Is(err, plugins.ErrIngressUnauthorizedUser) ||
		errors.Is(err, plugins.ErrIngressUnauthorizedChannel) ||
		errors.Is(err, plugins.ErrIngressReplay) ||
		errors.Is(err, plugins.ErrIngressSecretBlocked) ||
		errors.Is(err, plugins.ErrIngressDecisionForbidden) {
		return false
	}
	return b.isAuthorizedOrigin(cmd)
}

func (b *TelegramBridge) isAuthorizedOrigin(cmd pluginapi.IngressCommand) bool {
	userID := strings.TrimSpace(cmd.ExternalUserID)
	channelID := strings.TrimSpace(cmd.ChannelID)
	return userID != "" && b.policy.AllowedUsers[userID] && b.policy.AllowedChannelID != "" && channelID == b.policy.AllowedChannelID
}

func (b *TelegramBridge) sendReply(ctx context.Context, ev TelegramInboundEvent, text string) {
	b.sendReplyOptions(ctx, ev, text, "", false)
}

func (b *TelegramBridge) sendReplyWithParseMode(ctx context.Context, ev TelegramInboundEvent, text, parseMode string) {
	b.sendReplyOptions(ctx, ev, text, parseMode, false)
}

func (b *TelegramBridge) sendReplyOptions(ctx context.Context, ev TelegramInboundEvent, text, parseMode string, awaitingReturnReason bool) {
	b.sendReplyFull(ctx, ev, text, parseMode, awaitingReturnReason, nil)
}

func (b *TelegramBridge) sendReplyFull(ctx context.Context, ev TelegramInboundEvent, text, parseMode string, awaitingReturnReason bool, replyMarkup any) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if err := plugins.CheckOutboundCommentSafe(text); err != nil {
		slog.Warn(fmt.Sprintf("telegram bridge: outbound reply blocked by secret filter: %v", err))
		text, parseMode, awaitingReturnReason, replyMarkup = telegramSecretBlockedMsg, "", false, nil
	}
	chunks := chunkTelegramMessage(text, parseMode, maxTelegramReplyRunes)
	for i, chunk := range chunks {
		replyTo := int64(0)
		var markup any
		if i == 0 {
			replyTo, markup = ev.MessageID, replyMarkup
		}
		if _, err := b.client.Reply(ctx, b.pluginID, TelegramReplyParams{
			Text:                  chunk,
			ParseMode:             parseMode,
			ReplyToMessageID:      replyTo,
			TaskKey:               strings.TrimSpace(ev.TaskKey),
			QuestionID:            strings.TrimSpace(ev.QuestionID),
			ReviewID:              strings.TrimSpace(ev.ReviewID),
			Rev:                   ev.Rev,
			AwaitingReturnReason:  awaitingReturnReason && i == 0,
			ReplyMarkup:           markup,
			DisableWebPagePreview: true,
		}); err != nil {
			slog.Warn(fmt.Sprintf("telegram bridge: reply delivery failed (chunk %d/%d): %v", i+1, len(chunks), sanitizeTelegramErrorForLog(err)))
			return
		}
	}
}

func chunkTelegramText(text string, limit int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if limit <= 0 || utf8.RuneCountInString(text) <= limit {
		return []string{text}
	}
	runes := []rune(text)
	chunks := make([]string, 0, (len(runes)/limit)+1)
	for len(runes) > 0 {
		for len(runes) > 0 && unicode.IsSpace(runes[0]) {
			runes = runes[1:]
		}
		if len(runes) == 0 {
			break
		}
		if len(runes) <= limit {
			chunks = append(chunks, strings.TrimSpace(string(runes)))
			break
		}
		cut := findTelegramChunkCut(runes[:limit])
		part := strings.TrimSpace(string(runes[:cut]))
		if part != "" {
			chunks = append(chunks, part)
		}
		runes = runes[cut:]
	}
	return chunks
}

func findTelegramChunkCut(window []rune) int {
	minPref := len(window) / 2
	for i := len(window) - 1; i >= minPref; i-- {
		if i > 0 && window[i] == '\n' && window[i-1] == '\n' {
			return i
		}
	}
	for i := len(window) - 1; i >= minPref; i-- {
		if window[i] == '\n' {
			return i
		}
	}
	for i := len(window) - 1; i >= minPref; i-- {
		if unicode.IsSpace(window[i]) {
			return i
		}
	}
	return len(window)
}

func captureTelegramReply(ctx context.Context, fallback string, fn func() (string, error)) error {
	reply, err := fn()
	if err == nil {
		setTelegramReplyWithParseMode(ctx, cmp.Or(strings.TrimSpace(reply), fallback), "")
	}
	return err
}

func captureTelegramHTMLReply(ctx context.Context, fallback string, fn func() (string, error)) error {
	reply, err := fn()
	if err == nil {
		setTelegramReplyWithParseMode(ctx, cmp.Or(strings.TrimSpace(reply), fallback), telegramParseModeHTML)
	}
	return err
}

func setTelegramReplyWithParseMode(ctx context.Context, text, parseMode string) {
	if dst, ok := ctx.Value(telegramReplyCtxKey{}).(*telegramReplyState); ok && dst != nil {
		dst.text = strings.TrimSpace(text)
		dst.parseMode = strings.TrimSpace(parseMode)
	}
}

func sanitizeSingleLineText(s string, maxRunes int) string {
	var b strings.Builder
	prevSpace := true
	for _, r := range s {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			continue
		}
		if unicode.IsSpace(r) {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	out := strings.TrimSpace(b.String())
	if maxRunes > 0 {
		if runes := []rune(out); len(runes) > maxRunes {
			out = strings.TrimSpace(string(runes[:maxRunes-1])) + "…"
		}
	}
	return out
}
