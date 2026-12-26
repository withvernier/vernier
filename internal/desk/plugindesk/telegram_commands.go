package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

const (
	telegramMethodChatAction = "telegram/chat_action"
	telegramSecretBlockedMsg = "⚠️ Ответ скрыт фильтром безопасности (обнаружен возможный секрет)."
	telegramPromptAckMsg     = "⏳ Передал Координатору…"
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

func (b *TelegramBridge) handlePrompt(ctx context.Context, cmd pluginapi.IngressCommand) error {
	if qid, answer, ok := parseQuickQuestionAnswer(cmd.Text); ok {
		return captureTelegramReply(ctx, fmt.Sprintf("Ответ на вопрос #%s записан.", qid), func() (string, error) {
			return b.actions.AnswerQuestion(ctx, "", qid, answer)
		})
	}
	b.sendTypingBestEffort(ctx)
	ev, _ := ctx.Value(telegramEventCtxKey{}).(TelegramInboundEvent)
	if b.dispatchPromptAsync(ev, cmd.Text) {
		setTelegramReply(ctx, telegramPromptAckMsg)
		return nil
	}
	return captureTelegramReply(ctx, "Сообщение передано Координатору.", func() (string, error) {
		return b.actions.SendCoordinatorPrompt(ctx, cmd.Text)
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
	reply, err := b.actions.SendCoordinatorPrompt(ctx, text)
	stopTyping()
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		log.Printf("telegram bridge: coordinator prompt failed: %v", sanitizeTelegramErrorForLog(err))
		b.sendReply(ctx, ev, formatTelegramErrorReply(err))
		return
	}
	b.sendReply(ctx, ev, cmp.Or(strings.TrimSpace(reply), "Сообщение передано Координатору."))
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
		log.Printf("telegram bridge: chat_action typing failed: %v", sanitizeTelegramErrorForLog(err))
	}
}

func (b *TelegramBridge) handleCommand(ctx context.Context, cmd pluginapi.IngressCommand) error {
	switch cmd.Action {
	case "start", "help":
		return captureTelegramReply(ctx, "", func() (string, error) { return b.formatHelpMessage(ctx), nil })
	case "status":
		return captureTelegramReply(ctx, "Смена активна, блокировок нет.", func() (string, error) { return b.handleStatusCommand(ctx) })
	case "pending":
		return captureTelegramReply(ctx, "Очередь решений пуста.", func() (string, error) { return b.handlePendingCommand(ctx, cmd) })
	case "pause":
		return captureTelegramReply(ctx, "Координатор поставлен на паузу.", func() (string, error) { return b.handlePauseCommand(ctx, true) })
	case "resume":
		return captureTelegramReply(ctx, "Координатор возобновлён.", func() (string, error) { return b.handlePauseCommand(ctx, false) })
	case "stop":
		if strings.TrimSpace(cmd.TaskKey) == "" {
			return errors.New("telegram bridge: stop requires task_key")
		}
		return captureTelegramReply(ctx, fmt.Sprintf("Остановка %s выполнена.", cmd.TaskKey), func() (string, error) { return b.actions.StopTaskRun(ctx, cmd.TaskKey) })
	case telegramAwaitReturnCmd:
		if cmd.ReviewID <= 0 || cmd.Rev <= 0 {
			return errors.New("telegram bridge: await_return_reason requires review_id and rev")
		}
		return captureTelegramReply(ctx, fmt.Sprintf("Ответьте на это сообщение с причиной возврата для review #%d (rev %d).", cmd.ReviewID, cmd.Rev), func() (string, error) { return "", nil })
	case telegramActionCardCmd:
		return captureTelegramReply(ctx, "", func() (string, error) { return b.handleDecideCardCommand(ctx, cmd) })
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
		"/stop VRN-N — остановить активный запуск задачи",
		"/pause — поставить Координатор на паузу",
		"/resume — возобновить работу Координатора",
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

func (b *TelegramBridge) handlePendingCommand(ctx context.Context, cmd pluginapi.IngressCommand) (string, error) {
	ext, hasExt := b.actions.(TelegramExtendedDeskActions)
	_, hasCards := b.actions.(TelegramCardDeskActions)
	if !hasExt && !hasCards {
		return "", errors.New("список ожидающих решений недоступен")
	}
	cardLines, err := b.collectPendingCards(ctx, cmd)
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
	filtered, hasA1 := limitPendingA1Questions(items, maxPendingA1Questions)
	lines := make([]string, 0, len(cardLines)+len(filtered))
	lines = append(lines, cardLines...)
	for i, item := range filtered {
		conf := cmp.Or(strings.TrimSpace(item.Confidentiality), string(plugins.NotifyVisibilityPublic))
		isPrivate := strings.EqualFold(conf, string(plugins.NotifyVisibilityPrivate))
		gate := cmp.Or(strings.ToUpper(strings.TrimSpace(item.GateLevel)), "A2")
		if gate == "A2" || gate == "A3" || item.ReviewID > 0 {
			ev := b.buildPendingNotifyEvent(cmd, item, gate, i)
			if nErr := b.Notify(ctx, ev, conf); nErr != nil {
				log.Printf("telegram bridge: pending notify failed (%s): %v", strings.TrimSpace(item.TaskKey), sanitizeTelegramErrorForLog(nErr))
			}
		}
		if isPrivate {
			continue
		}
		lines = append(lines, formatPendingSummaryLine(item, gate))
	}
	if len(lines) == 0 {
		return "Очередь решений пуста.", nil
	}
	out := "Ожидают решения:\n" + strings.Join(lines, "\n")
	if hasA1 {
		out += "\n\n" + telegramA1SwipeHint
	}
	return out, nil
}

func (b *TelegramBridge) buildPendingNotifyEvent(cmd pluginapi.IngressCommand, item TelegramPendingItem, gate string, idx int) pluginapi.NotifyEvent {
	attrs := map[string]string{
		"gate_level": gate,
		"chat_type":  cmp.Or(strings.TrimSpace(cmd.ChatType), "private"),
	}
	if item.ReviewID > 0 {
		attrs["review_id"] = strconv.FormatInt(item.ReviewID, 10)
	}
	if item.Rev > 0 {
		attrs["rev"] = strconv.FormatInt(item.Rev, 10)
	}
	if qid := strings.TrimSpace(item.QuestionID); qid != "" {
		attrs["question_id"] = qid
	}
	taskKey := strings.TrimSpace(item.TaskKey)
	title := formatPendingNotifyTitle(item, gate)
	summary := strings.TrimSpace(cmp.Or(item.Summary, item.Title, title))
	return pluginapi.NotifyEvent{
		SchemaVersion: pluginapi.NotifySchemaVersion,
		Kind:          pluginapi.NotifyEventDecisionBlocked,
		Priority:      pluginapi.NotifyPriorityP0,
		RiskLevel:     pluginapi.NotifyRiskHigh,
		RedactionMode: b.redactionMode,
		TaskKey:       taskKey,
		DedupeKey:     fmt.Sprintf("pending:%s:%s:%d:%d:%s:%d", gate, taskKey, item.ReviewID, item.Rev, cmd.UpdateID, idx),
		OccurredAt:    b.now().UTC(),
		Title:         title,
		Summary:       summary,
		Attributes:    attrs,
	}
}

func formatPendingNotifyTitle(item TelegramPendingItem, gate string) string {
	ref := cmp.Or(strings.TrimSpace(item.TaskKey), "Vernier")
	if part := strings.TrimSpace(item.Part); part != "" {
		ref += " " + part
	}
	switch {
	case gate == "A3":
		return fmt.Sprintf("[%s] Критический блокер: %s", gate, ref)
	case item.ReviewID > 0:
		return fmt.Sprintf("[%s] Требуется решение: %s (review #%d)", gate, ref, item.ReviewID)
	default:
		return fmt.Sprintf("[%s] Требуется внимание: %s", gate, ref)
	}
}

func formatPendingSummaryLine(item TelegramPendingItem, gate string) string {
	ref := cmp.Or(strings.TrimSpace(item.TaskKey), "Vernier")
	if part := strings.TrimSpace(item.Part); part != "" {
		ref += " (" + part + ")"
	}
	detail := ""
	switch {
	case item.ReviewID > 0:
		detail = fmt.Sprintf("review #%d", item.ReviewID)
	case strings.TrimSpace(item.QuestionID) != "":
		detail = "#" + strings.TrimSpace(item.QuestionID)
	}
	title := sanitizeSingleLineText(cmp.Or(item.Title, item.Summary), 120)
	if detail != "" && title != "" {
		return fmt.Sprintf("• [%s] %s %s — %s", gate, ref, detail, title)
	}
	if detail != "" {
		return fmt.Sprintf("• [%s] %s %s", gate, ref, detail)
	}
	if title != "" {
		return fmt.Sprintf("• [%s] %s — %s", gate, ref, title)
	}
	return fmt.Sprintf("• [%s] %s", gate, ref)
}

func (b *TelegramBridge) handleGateError(ctx context.Context, ev TelegramInboundEvent, cmd pluginapi.IngressCommand, err error) {
	log.Printf("telegram bridge: inbound %s (update=%s) failed: %v", cmd.Kind, cmd.UpdateID, sanitizeTelegramErrorForLog(err))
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
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if err := plugins.CheckOutboundCommentSafe(text); err != nil {
		log.Printf("telegram bridge: outbound reply blocked by secret filter: %v", err)
		text = telegramSecretBlockedMsg
	}
	chunks := chunkTelegramText(text, maxTelegramReplyRunes)
	for i, chunk := range chunks {
		replyTo := int64(0)
		if i == 0 {
			replyTo = ev.MessageID
		}
		if _, err := b.client.Reply(ctx, b.pluginID, TelegramReplyParams{
			Text:                  chunk,
			ReplyToMessageID:      replyTo,
			TaskKey:               strings.TrimSpace(ev.TaskKey),
			QuestionID:            strings.TrimSpace(ev.QuestionID),
			ReviewID:              strings.TrimSpace(ev.ReviewID),
			Rev:                   ev.Rev,
			DisableWebPagePreview: true,
		}); err != nil {
			log.Printf("telegram bridge: reply delivery failed (chunk %d/%d): %v", i+1, len(chunks), sanitizeTelegramErrorForLog(err))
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
		setTelegramReply(ctx, cmp.Or(strings.TrimSpace(reply), fallback))
	}
	return err
}

func setTelegramReply(ctx context.Context, text string) {
	if dst, ok := ctx.Value(telegramReplyCtxKey{}).(*string); ok && dst != nil {
		*dst = strings.TrimSpace(text)
	}
}

func sanitizeTelegramErrorForLog(err error) string {
	if err == nil {
		return ""
	}
	msg := sanitizeSingleLineText(err.Error(), maxTelegramErrorRunes)
	if msg == "" {
		return "unknown error"
	}
	if plugins.CheckOutboundCommentSafe(msg) != nil {
		return "error redacted by secret filter"
	}
	return msg
}

func formatTelegramErrorReply(err error) string {
	msg := sanitizeTelegramErrorForLog(err)
	if msg == "" || msg == "error redacted by secret filter" {
		return "⚠️ Не удалось выполнить запрос."
	}
	return "⚠️ Ошибка: " + msg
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
