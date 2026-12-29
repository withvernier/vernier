package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

const (
	chatCmdAwaitReturn, chatCmdDecideCard, chatCmdAnswerQuestion                 = "await_return_reason", "decide_card", "answer_question"
	chatCmdWave, chatCmdWaveAction, chatCmdMerge, chatCmdMergeAction             = "wave", "wave_action", "merge", "merge_action"
	chatCmdReload, chatCmdReloadAction, chatCmdDeveloper, chatCmdDeveloperAction = "reload", "reload_action", "developer", "developer_action"
	chatCmdWatch, chatCmdUnwatch                                                 = "watch", "unwatch"
)

var (
	chatQuickAnswerRe = regexp.MustCompile(`(?is)^ответ\s+#([1-9][0-9]*)\s+(.+)$`)
	chatWaveParValRe  = regexp.MustCompile(`^[1-9][0-9]?$`)
	chatWaveBudValRe  = regexp.MustCompile(`^(0|[1-9][0-9]{0,2})$`)
	chatDevTargetRe   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,48}$`)
	chatActionRoutes  = [][3]string{{chatActionPrefixQuestion, "", chatCmdAnswerQuestion}, {chatActionPrefixCard, chatCmdDecideCard, chatCmdDecideCard}, {chatActionPrefixWave, chatCmdWaveAction, chatCmdWaveAction}, {chatActionPrefixMerge, chatCmdMergeAction, chatCmdMergeAction}, {chatActionPrefixReload, chatCmdReloadAction, chatCmdReloadAction}, {chatActionPrefixDeveloper, chatCmdDeveloperAction, chatCmdDeveloperAction}}
)

type chatEventCtxKey struct{}
type chatReplyCtxKey struct{}
type chatReplyState struct{ msg ChatSemanticMessage }

func (b *ChatBridge) enrichInboundEvent(ev pluginapi.ChatInboundEvent) pluginapi.ChatInboundEvent {
	e, ok := b.LookupCorrelation(ev.ReplyToMessageID)
	fromReply := ok
	if !ok && (ev.Kind == pluginapi.ChatEventKindDecision || ev.Kind == pluginapi.ChatEventKindAction || ev.ActionEventID != "") {
		e, ok = b.LookupCorrelation(ev.MessageID)
	}
	if !ok {
		return ev
	}
	ev.TaskKey, ev.ReviewID, ev.Rev = cmp.Or(strings.TrimSpace(ev.TaskKey), e.TaskKey), cmp.Or(strings.TrimSpace(ev.ReviewID), e.ReviewID), cmp.Or(ev.Rev, max(e.Rev, 0))
	if fromReply && e.AwaitingReturnReason && (ev.Kind == pluginapi.ChatEventKindMessage || ev.Kind == pluginapi.ChatEventKindReply || ev.Kind == pluginapi.ChatEventKindInput) {
		ev.Kind = pluginapi.ChatEventKindInput
	} else if ev.QuestionID = cmp.Or(strings.TrimSpace(ev.QuestionID), e.QuestionID); fromReply && ev.Kind == pluginapi.ChatEventKindMessage && ev.QuestionID != "" {
		ev.Kind = pluginapi.ChatEventKindReply
	}
	return ev
}
func (b *ChatBridge) translateInboundEvent(ev pluginapi.ChatInboundEvent) (pluginapi.IngressCommand, bool) {
	cmd := pluginapi.IngressCommand{SourcePlugin: b.pluginID, UpdateID: strings.TrimSpace(ev.EventID), ExternalUserID: strings.TrimSpace(ev.UserID), ChannelID: strings.TrimSpace(ev.ChannelID), ChatType: string(ev.ChannelScope), TaskKey: strings.TrimSpace(ev.TaskKey), QuestionID: strings.TrimSpace(ev.QuestionID), Text: ev.Text, Rev: ev.Rev}
	if rid, err := strconv.ParseInt(strings.TrimSpace(ev.ReviewID), 10, 64); err == nil && rid > 0 {
		cmd.ReviewID = rid
	}
	switch ev.Kind {
	case pluginapi.ChatEventKindMessage:
		cmd.Kind = pluginapi.IngressKindPrompt
	case pluginapi.ChatEventKindReply:
		if cmd.QuestionID == "" && ev.ChannelScope != pluginapi.ChatChannelScopePrivate {
			return pluginapi.IngressCommand{}, false
		}
		cmd.Kind = map[bool]string{true: pluginapi.IngressKindReply, false: pluginapi.IngressKindPrompt}[cmd.QuestionID != ""]
	case pluginapi.ChatEventKindCommand:
		if c := strings.ToLower(strings.TrimSpace(ev.Command)); c == "task" {
			cmd.Kind = pluginapi.IngressKindPrompt
			if t := strings.TrimSpace(ev.Text); t != "" && !strings.HasPrefix(strings.ToLower(t), "/task") {
				cmd.Text = "/task " + t
			}
		} else {
			cmd.Kind, cmd.Action = pluginapi.IngressKindCommand, c
		}
	case pluginapi.ChatEventKindDecision:
		return b.translateDecision(ev.ChannelScope, ev.Decision, ev.Text, cmd), true
	case pluginapi.ChatEventKindInput:
		cmd.Kind, cmd.Action = pluginapi.IngressKindDecision, pluginapi.IngressDecisionReturn
	case pluginapi.ChatEventKindAction:
		return b.translateActionEvent(ev, cmd)
	default:
		return pluginapi.IngressCommand{}, false
	}
	return cmd, true
}
func (b *ChatBridge) translateDecision(scope pluginapi.ChatChannelScope, decision, text string, cmd pluginapi.IngressCommand) pluginapi.IngressCommand {
	dec := strings.ToLower(strings.TrimSpace(decision))
	cmd.Kind, cmd.Action = pluginapi.IngressKindDecision, dec
	if dec == pluginapi.ChatDecisionReturn && strings.TrimSpace(text) == "" && b.canRemoteDecide(scope) {
		cmd.Kind, cmd.Action = pluginapi.IngressKindCommand, chatCmdAwaitReturn
	}
	return cmd
}
func (b *ChatBridge) translateActionEvent(ev pluginapi.ChatInboundEvent, cmd pluginapi.IngressCommand) (pluginapi.IngressCommand, bool) {
	data := strings.TrimSpace(ev.ActionData)
	for _, r := range chatActionRoutes {
		if strings.HasPrefix(data, r[0]) || (r[1] != "" && strings.EqualFold(ev.Command, r[1])) {
			cmd.Kind, cmd.Action = pluginapi.IngressKindCommand, r[2]
			return cmd, true
		}
	}
	if rest, ok := strings.CutPrefix(data, chatActionPrefixDecision); ok {
		if p := strings.Split(rest, ":"); len(p) == 3 {
			rid, rErr := strconv.ParseInt(p[0], 10, 64)
			rev, vErr := strconv.ParseInt(p[1], 10, 64)
			if rErr == nil && vErr == nil && rid > 0 && rev > 0 {
				cmd.ReviewID, cmd.Rev = rid, rev
				return b.translateDecision(ev.ChannelScope, p[2], ev.Text, cmd), true
			}
		}
		return pluginapi.IngressCommand{}, false
	}
	cmd.Kind, cmd.Action = pluginapi.IngressKindCommand, strings.ToLower(strings.TrimSpace(ev.Command))
	return cmd, cmd.Action != ""
}
func (b *ChatBridge) handlePrompt(ctx context.Context, cmd pluginapi.IngressCommand) error {
	if m := chatQuickAnswerRe.FindStringSubmatch(strings.TrimSpace(cmd.Text)); len(m) == 3 && strings.TrimSpace(m[2]) != "" {
		return chatCaptureReply(ctx, pluginapi.ChatFormatPlain, fmt.Sprintf("Ответ на вопрос #%s записан.", m[1]), func() (string, error) { return b.facade.AnswerQuestion(ctx, "", m[1], strings.TrimSpace(m[2])) })
	}
	text := cmd.Text
	if t := strings.TrimSpace(text); t != "" && b.DeveloperMode() && !strings.HasPrefix(t, chatDeveloperPromptPrefix) {
		text = chatDeveloperPromptPrefix + t
	}
	ev, _ := ctx.Value(chatEventCtxKey{}).(pluginapi.ChatInboundEvent)
	if ch := cmp.Or(strings.TrimSpace(ev.ChannelID), b.policy.AllowedChannelID); ch != "" {
		_, _ = b.client.Typing(ctx, b.pluginID, pluginapi.ChatTypingParams{ChannelID: ch, Action: pluginapi.DefaultChatTypingAction})
	}
	b.mu.Lock()
	if b.running && b.lifeCtx != nil {
		lifeCtx := b.lifeCtx
		b.promptWG.Add(1)
		b.mu.Unlock()
		go b.runPromptWorker(lifeCtx, ev, text)
		return nil
	}
	b.mu.Unlock()
	return chatCaptureReply(ctx, pluginapi.ChatFormatMarkdown, "Сообщение передано Координатору.", func() (string, error) { return b.facade.SendCoordinatorPrompt(ctx, text) })
}
func (b *ChatBridge) runPromptWorker(ctx context.Context, ev pluginapi.ChatInboundEvent, text string) {
	defer b.promptWG.Done()
	select {
	case b.promptSem <- struct{}{}:
		defer func() { <-b.promptSem }()
	case <-ctx.Done():
		return
	}
	ch, interval := cmp.Or(strings.TrimSpace(ev.ChannelID), b.policy.AllowedChannelID), cmp.Or(chatStreamPeriod, 1200*time.Millisecond)
	stopTyping := b.startTypingHeartbeat(ctx, ch)
	defer stopTyping()
	var mu sync.Mutex
	var buf strings.Builder
	lastSent, msgID, lastEdit := "", "", time.Time{}
	reply, err := b.facade.SendCoordinatorPromptStream(ctx, text, func(delta string) {
		if delta == "" || ctx.Err() != nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		buf.WriteString(delta)
		now, raw := b.now(), strings.TrimSpace(buf.String())
		if (!lastEdit.IsZero() && now.Sub(lastEdit) < interval) || raw == "" || raw == lastSent || plugins.CheckOutboundCommentSafe(raw) != nil {
			return
		}
		chunk := chatChunkText(raw, defaultChatReplyMaxRunes)[0]
		if msgID == "" {
			if res, rErr := b.client.Reply(ctx, b.pluginID, pluginapi.ChatReplyParams{ChannelID: ch, ReplyToMessageID: strings.TrimSpace(ev.MessageID), Text: chunk, Format: pluginapi.ChatFormatMarkdown}); rErr == nil && strings.TrimSpace(res.MessageID) != "" {
				msgID, lastSent, lastEdit = strings.TrimSpace(res.MessageID), raw, now
				stopTyping()
			}
		} else if _, eErr := b.client.EditMessage(ctx, b.pluginID, pluginapi.ChatEditMessageParams{ChannelID: ch, MessageID: msgID, Text: chunk, Format: pluginapi.ChatFormatMarkdown}); eErr == nil {
			lastSent, lastEdit = raw, now
		}
	})
	if errors.Is(err, ErrChatActionUnsupported) {
		reply, err = b.facade.SendCoordinatorPrompt(ctx, text)
	}
	stopTyping()
	if ctx.Err() != nil {
		return
	}
	mu.Lock()
	curID, buffered := msgID, strings.TrimSpace(buf.String())
	mu.Unlock()
	finalRaw, format := cmp.Or(strings.TrimSpace(reply), buffered, "Сообщение передано Координатору."), pluginapi.ChatFormatMarkdown
	if err != nil {
		finalRaw, format = chatFormatErrorReply(err), pluginapi.ChatFormatPlain
	} else if plugins.CheckOutboundCommentSafe(finalRaw) != nil {
		finalRaw, format = chatSecretBlockedMsg, pluginapi.ChatFormatPlain
	}
	if chunks := chatChunkText(finalRaw, defaultChatReplyMaxRunes); curID != "" {
		if _, eErr := b.client.EditMessage(ctx, b.pluginID, pluginapi.ChatEditMessageParams{ChannelID: ch, MessageID: curID, Text: chunks[0], Format: format}); eErr == nil {
			for _, extra := range chunks[1:] {
				_, _ = b.client.Reply(ctx, b.pluginID, pluginapi.ChatReplyParams{ChannelID: ch, Text: extra, Format: format})
			}
			return
		}
	}
	b.sendSemanticReply(ctx, ev, ChatSemanticMessage{Text: finalRaw, Format: format})
}
func (b *ChatBridge) startTypingHeartbeat(ctx context.Context, ch string) func() {
	if ch == "" {
		return func() {}
	}
	_, _ = b.client.Typing(ctx, b.pluginID, pluginapi.ChatTypingParams{ChannelID: ch, Action: pluginapi.DefaultChatTypingAction})
	if chatTypingPeriod <= 0 {
		return func() {}
	}
	hbCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for t := time.NewTicker(chatTypingPeriod); ; {
			select {
			case <-hbCtx.Done():
				t.Stop()
				return
			case <-t.C:
				_, _ = b.client.Typing(hbCtx, b.pluginID, pluginapi.ChatTypingParams{ChannelID: ch, Action: pluginapi.DefaultChatTypingAction})
			}
		}
	}()
	return func() { cancel(); <-done }
}
func (b *ChatBridge) handleCommand(ctx context.Context, cmd pluginapi.IngressCommand) error {
	switch cmd.Action {
	case "start", "help":
		mode, _ := b.facade.GetCoordinatorMode(ctx)
		chatSetMD(ctx, fmt.Sprintf("**Команды Vernier:**\n• `/status` · `/pending` · `/task <текст>` · `/stop VRN-N`\n• `/watch [TASK-N]` · `/unwatch <TASK-N>` · `/pause` · `/resume`\n• `/wave` · `/merge [VRN-N|all]` · `/reload` · `/developer [subcmd]`\nРежим Координатора: %s · Удалённые решения: **%s**", mdCode(cmp.Or(strings.TrimSpace(mode), "неизвестно")), map[bool]string{true: "включены", false: "выключены"}[b.policy.AllowRemoteDecisions]), nil)
	case "status":
		return chatCaptureReply(ctx, pluginapi.ChatFormatMarkdown, "Смена активна, блокировок нет.", func() (string, error) {
			s, err := b.facade.GetShiftStatus(ctx)
			if m, mErr := b.facade.GetCoordinatorMode(ctx); err == nil && !strings.Contains(s, "Режим Координатора") && mErr == nil && strings.TrimSpace(m) != "" {
				s = strings.TrimSpace(s + "\nРежим Координатора: " + strings.TrimSpace(m))
			}
			return s, err
		})
	case "pending":
		return b.handlePendingCommand(ctx, cmd)
	case "pause", "resume":
		p := cmd.Action == "pause"
		return chatCaptureReply(ctx, pluginapi.ChatFormatPlain, "", func() (string, error) {
			m, err := b.facade.SetCoordinatorPaused(ctx, p)
			return map[bool]string{true: fmt.Sprintf("Координатор поставлен на паузу (режим: %s).", cmp.Or(strings.TrimSpace(m), "paused")), false: fmt.Sprintf("Координатор возобновлён (режим: %s).", cmp.Or(strings.TrimSpace(m), "armed"))}[p], err
		})
	case "stop":
		if strings.TrimSpace(cmd.TaskKey) == "" {
			return errors.New("chat bridge: stop requires task_key")
		}
		return chatCaptureReply(ctx, pluginapi.ChatFormatPlain, fmt.Sprintf("Остановка %s выполнена.", cmd.TaskKey), func() (string, error) { return b.facade.StopTaskRun(ctx, cmd.TaskKey) })
	case chatCmdWatch, chatCmdUnwatch:
		return chatCaptureReply(ctx, pluginapi.ChatFormatPlain, "", func() (string, error) { return b.handleWatchCmd(cmd, cmd.Action == chatCmdUnwatch) })
	case chatCmdWave, chatCmdWaveAction:
		return b.handleWave(ctx, cmd, cmd.Action == chatCmdWaveAction)
	case chatCmdMerge, chatCmdMergeAction:
		return b.handleMerge(ctx, cmd, cmd.Action == chatCmdMergeAction)
	case chatCmdReload, chatCmdReloadAction:
		return b.handleReload(ctx, cmd, cmd.Action == chatCmdReloadAction)
	case chatCmdDeveloper, chatCmdDeveloperAction:
		return b.routeDeveloperEvent(ctx, cmd, cmd.Action == chatCmdDeveloperAction)
	case chatCmdAwaitReturn:
		if cmd.ReviewID <= 0 || cmd.Rev <= 0 {
			return errors.New("chat bridge: await_return_reason requires review_id and rev")
		}
		chatSetReply(ctx, ChatSemanticMessage{Text: fmt.Sprintf("Ответьте на это сообщение с причиной возврата для review #%d (rev %d).", cmd.ReviewID, cmd.Rev), Format: pluginapi.ChatFormatPlain, AwaitingInputKind: chatAwaitingReturnReason})
	case chatCmdDecideCard:
		return chatCaptureReply(ctx, pluginapi.ChatFormatPlain, "", func() (string, error) { return b.handleDecideCardCommand(ctx, cmd) })
	case chatCmdAnswerQuestion:
		return chatCaptureReply(ctx, pluginapi.ChatFormatPlain, "", func() (string, error) { return b.handleAnswerQuestionCallback(ctx, cmd) })
	default:
		return fmt.Errorf("chat bridge: unsupported command %q", cmd.Action)
	}
	return nil
}
func (b *ChatBridge) handlePendingCommand(ctx context.Context, cmd pluginapi.IngressCommand) error {
	cards, cErr := b.facade.ListPendingCards(ctx)
	items, iErr := b.facade.ListPending(ctx)
	cUnsup, iUnsup := errors.Is(cErr, ErrChatActionUnsupported), errors.Is(iErr, ErrChatActionUnsupported)
	if (cErr != nil && !cUnsup) || (iErr != nil && !iUnsup) {
		return cmp.Or(cErr, iErr)
	} else if cUnsup && iUnsup {
		return errors.New("список ожидающих решений недоступен")
	}
	var btns [][]pluginapi.ChatButton
	if a4, _, _, _, _ := chatPartitionPublicPending(items, chatMaxPendingA1Items); len(a4) > 0 && b.canRemoteDecide(pluginapi.ChatChannelScope(cmd.ChatType)) {
		if list, err := b.facade.ListMerges(ctx); err == nil && len(list.Ready) > 0 {
			btns = BuildChatMergeButtons(list.Ready, list.Rev)
		}
	}
	chatSetMD(ctx, FormatChatPendingMarkdown(cards, items, b.redactionMode), btns)
	return nil
}
func (b *ChatBridge) handleWatchCmd(cmd pluginapi.IngressCommand, unwatch bool) (string, error) {
	rawKey := cmp.Or(strings.TrimSpace(cmd.TaskKey), strings.TrimSpace(cmd.Text))
	if unwatch {
		normKey, ok := chatNormalizeTaskKey(rawKey)
		if !ok {
			return "", errors.New("укажите корректный ключ задачи, например /unwatch PROJ-42")
		}
		return map[bool]string{true: fmt.Sprintf("🔕 Подписка на %s снята.", normKey), false: fmt.Sprintf("Подписка на %s не была активна.", normKey)}[b.UnwatchTask(normKey)], nil
	}
	if rawKey == "" {
		keys := b.ListWatchedTasks()
		return map[bool]string{true: "Активные подписки (" + strconv.Itoa(len(keys)) + "):\n• " + strings.Join(keys, "\n• "), false: "Активных подписок нет. Используйте /watch <TASK-N>."}[len(keys) > 0], nil
	}
	added, err := b.WatchTask(rawKey)
	normKey, _ := chatNormalizeTaskKey(rawKey)
	return map[bool]string{true: fmt.Sprintf("🔔 Подписка на %s оформлена.", normKey), false: fmt.Sprintf("Вы уже подписаны на %s.", normKey)}[added], err
}
func (b *ChatBridge) handleWave(ctx context.Context, cmd pluginapi.IngressCommand, isAction bool) error {
	ev, _ := ctx.Value(chatEventCtxKey{}).(pluginapi.ChatInboundEvent)
	if !isAction {
		st, err := b.facade.GetWaveState(ctx)
		if err == nil {
			chatSetMD(ctx, FormatChatWaveMarkdown(st), map[bool][][]pluginapi.ChatButton{true: BuildChatWaveButtons(st)}[b.canRemoteDecide(pluginapi.ChatChannelScope(cmd.ChatType))])
		}
		return err
	}
	if err := b.requireRemoteDecisionGate(pluginapi.ChatChannelScope(cmd.ChatType)); err != nil {
		return err
	} else if act, val, err := chatParseWaveAction(ev.ActionData, cmd.Text); err != nil {
		return err
	} else if st, err := b.facade.UpdateWaveControl(ctx, act, val); err != nil {
		return err
	} else {
		b.editOrReplyMarkdown(ctx, ev, true, FormatChatWaveMarkdown(st), BuildChatWaveButtons(st))
		return nil
	}
}
func (b *ChatBridge) handleMerge(ctx context.Context, cmd pluginapi.IngressCommand, isAction bool) error {
	ev, _ := ctx.Value(chatEventCtxKey{}).(pluginapi.ChatInboundEvent)
	target, rev := strings.TrimSpace(cmp.Or(cmd.TaskKey, ev.TaskKey, cmd.Text)), cmp.Or(cmd.Rev, ev.Rev)
	if isAction {
		if l, r, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(ev.ActionData), chatActionPrefixMerge), ":"); l != "" {
			target = strings.TrimSpace(l)
			if parsed, err := strconv.ParseInt(strings.TrimSpace(r), 10, 64); ok && err == nil && parsed > 0 {
				rev = parsed
			}
		}
	} else if target == "" {
		list, err := b.facade.ListMerges(ctx)
		if err == nil {
			chatSetMD(ctx, FormatChatMergeListMarkdown(list, b.redactionMode), map[bool][][]pluginapi.ChatButton{true: BuildChatMergeButtons(list.Ready, list.Rev)}[b.canRemoteDecide(pluginapi.ChatChannelScope(cmd.ChatType)) && len(list.Ready) > 0])
		}
		return err
	}
	if err := b.requireRemoteDecisionGate(pluginapi.ChatChannelScope(cmd.ChatType)); err != nil {
		return err
	}
	batch, res, err := strings.EqualFold(target, "all"), ChatMergeResult{}, error(nil)
	if batch {
		res, err = b.facade.ExecuteMergeAll(ctx, rev)
	} else if key, ok := chatNormalizeTaskKey(target); !ok {
		return errors.New("укажите ключ задачи (например, /merge VRN-123) или /merge all")
	} else {
		res, err = b.facade.ExecuteMergeTask(ctx, key, rev)
	}
	if err == nil {
		chatSetMD(ctx, FormatChatMergeSuccessMarkdown(res, batch), map[bool][][]pluginapi.ChatButton{true: BuildChatPostMergeReloadButtons(res.Project)}[res.Reloadable])
	}
	return err
}
func (b *ChatBridge) handleReload(ctx context.Context, cmd pluginapi.IngressCommand, isAction bool) error {
	if err := b.requireRemoteDecisionGate(pluginapi.ChatChannelScope(cmd.ChatType)); err != nil {
		return err
	}
	ev, _ := ctx.Value(chatEventCtxKey{}).(pluginapi.ChatInboundEvent)
	if act := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ev.ActionData), chatActionPrefixReload))); isAction && act == "cancel" {
		chatSetReply(ctx, ChatSemanticMessage{Text: "Перезапуск отменён.", Format: pluginapi.ChatFormatPlain})
		return nil
	} else if isAction && act != "confirm" {
		return errors.New("некорректное действие перезапуска")
	}
	target, err := b.facade.InspectReloadTarget(ctx)
	if err != nil {
		return err
	} else if !target.Configured || target.InProgress {
		if isAction {
			return errors.New("перезапуск проекта недоступен или уже выполняется")
		}
		chatSetReply(ctx, ChatSemanticMessage{Format: pluginapi.ChatFormatPlain, Text: map[bool]string{true: fmt.Sprintf("⏳ Пересборка %s уже выполняется.", cmp.Or(target.Project, "проекта")), false: fmt.Sprintf("Для %s не настроен скрипт пересборки.", cmp.Or(target.Project, "текущего проекта"))}[target.InProgress]})
		return nil
	} else if !isAction {
		chatSetMD(ctx, FormatChatReloadConfirmMarkdown(target), BuildChatReloadConfirmButtons())
		return nil
	}
	b.sendSemanticReply(ctx, ev, ChatSemanticMessage{Text: fmt.Sprintf("🔄 Запускаю пересборку %s…", cmp.Or(target.Project, "проекта")), Format: pluginapi.ChatFormatPlain})
	_, err = b.facade.StartProjectReload(ctx, func(n ChatReloadNotification) {
		b.mu.Lock()
		base := b.lifeCtx
		b.mu.Unlock()
		rCtx, cancel := context.WithTimeout(cmp.Or(base, context.Background()), 10*time.Second)
		defer cancel()
		b.sendSemanticReply(rCtx, pluginapi.ChatInboundEvent{ChannelID: b.policy.AllowedChannelID}, ChatSemanticMessage{Text: FormatChatReloadNotificationMarkdown(n), Format: pluginapi.ChatFormatMarkdown})
	})
	return err
}
func (b *ChatBridge) startReloadNotificationCheck(lifeCtx context.Context) {
	b.promptWG.Add(1)
	go func() {
		defer b.promptWG.Done()
		checkCtx, cancel := context.WithTimeout(lifeCtx, 10*time.Second)
		defer cancel()
		if notif, err := b.facade.ConsumeReloadNotification(checkCtx); err == nil && notif != nil && lifeCtx.Err() == nil {
			b.sendSemanticReply(checkCtx, pluginapi.ChatInboundEvent{ChannelID: b.policy.AllowedChannelID}, ChatSemanticMessage{Text: FormatChatReloadNotificationMarkdown(*notif), Format: pluginapi.ChatFormatMarkdown})
		}
	}()
}
func (b *ChatBridge) routeDeveloperEvent(ctx context.Context, cmd pluginapi.IngressCommand, isCallback bool) error {
	ev, _ := ctx.Value(chatEventCtxKey{}).(pluginapi.ChatInboundEvent)
	action, target, err := chatParseDeveloperSubcommand(ev, cmd)
	if err != nil {
		return err
	}
	remote := b.canRemoteDecide(pluginapi.ChatChannelScope(cmd.ChatType))
	switch action {
	case "", "on", "off", "toggle":
		if action != "" {
			_ = b.SetDeveloperMode(ctx, map[string]bool{"on": true, "off": false, "toggle": !b.DeveloperMode()}[action])
		}
		enabled := b.DeveloperMode()
		b.editOrReplyMarkdown(ctx, ev, isCallback && action != "", FormatChatDeveloperPanelMarkdown(enabled, remote), map[bool][][]pluginapi.ChatButton{true: BuildChatDeveloperPanelButtons(enabled)}[remote])
		return nil
	case "prune:cancel", "cleanup:cancel":
		chatSetReply(ctx, ChatSemanticMessage{Text: map[bool]string{true: "Очистка диска отменена.", false: "Очистка worktree отменена."}[action == "cleanup:cancel"], Format: pluginapi.ChatFormatPlain})
		return nil
	case "breaker", "retry", "prune:confirm", "cleanup:confirm":
		if err := b.requireRemoteDecisionGate(pluginapi.ChatChannelScope(cmd.ChatType)); err != nil {
			return err
		}
	case "fleet", "logs", "doctor", "git", "prune", "cleanup":
	default:
		return errors.New("неизвестная подкоманда /developer")
	}
	msg, err := b.facade.RunDeveloperCommand(ctx, action, target, b.redactionMode)
	if err == nil {
		if !remote {
			msg.Buttons = nil
		}
		chatSetReply(ctx, msg)
	}
	return err
}
func (b *ChatBridge) editOrReplyMarkdown(ctx context.Context, ev pluginapi.ChatInboundEvent, tryEdit bool, text string, btns [][]pluginapi.ChatButton) {
	if tryEdit && ev.MessageID != "" {
		if _, err := b.client.EditMessage(ctx, b.pluginID, pluginapi.ChatEditMessageParams{ChannelID: cmp.Or(ev.ChannelID, b.policy.AllowedChannelID), MessageID: ev.MessageID, Text: text, Format: pluginapi.ChatFormatMarkdown, Buttons: btns}); err == nil {
			return
		}
	}
	chatSetMD(ctx, text, btns)
}
func (b *ChatBridge) handleDecideCardCommand(ctx context.Context, cmd pluginapi.IngressCommand) (string, error) {
	ev, _ := ctx.Value(chatEventCtxKey{}).(pluginapi.ChatInboundEvent)
	if err := b.requireRemoteDecisionGate(pluginapi.ChatChannelScope(cmd.ChatType)); err != nil {
		return "", err
	} else if cardID, dec, err := chatParseCardAction(ev, cmd); err != nil {
		return "", err
	} else {
		reply, err := b.facade.DecideActionCard(ctx, cardID, dec)
		return cmp.Or(strings.TrimSpace(reply), map[bool]string{true: fmt.Sprintf("✅ Карточка #%d принята.", cardID), false: fmt.Sprintf("❌ Карточка #%d отклонена.", cardID)}[dec == "approve"]), err
	}
}
func (b *ChatBridge) handleAnswerQuestionCallback(ctx context.Context, cmd pluginapi.IngressCommand) (string, error) {
	if err := b.requireRemoteDecisionGate(pluginapi.ChatChannelScope(cmd.ChatType)); err != nil {
		return "", err
	}
	ev, _ := ctx.Value(chatEventCtxKey{}).(pluginapi.ChatInboundEvent)
	qid, idx, ok := chatParseQuestionAction(ev.ActionData)
	if !ok {
		return "", errors.New("chat bridge: invalid question option action payload")
	}
	b.mu.Lock()
	opts := slices.Clone(b.questionOpts[qid])
	b.mu.Unlock()
	if len(opts) == 0 {
		if raw, err := b.facade.GetQuestionOptions(ctx, qid); err != nil && !errors.Is(err, ErrChatActionUnsupported) {
			return "", err
		} else {
			opts, _ = chatSanitizeQuestionOptions(raw, 0)
		}
	}
	answer := ""
	if idx >= 1 && idx <= len(opts) {
		answer = opts[idx-1]
	} else if fb := chatSanitizeSingleLine(ev.Text, chatMaxQuestionOptionRunes); len(opts) == 0 && fb != "" && !strings.HasPrefix(fb, chatActionPrefixQuestion) {
		answer = fb
	}
	if answer == "" {
		return "", fmt.Errorf("chat bridge: option #%d for #%s not found", idx, qid)
	}
	reply, err := b.facade.AnswerQuestion(ctx, cmp.Or(cmd.TaskKey, ev.TaskKey), qid, answer)
	if err == nil {
		b.mu.Lock()
		delete(b.questionOpts, qid)
		b.questionOrder = slices.DeleteFunc(b.questionOrder, func(id string) bool { return id == qid })
		b.mu.Unlock()
	}
	return cmp.Or(strings.TrimSpace(reply), fmt.Sprintf("✅ Ответ на вопрос #%s записан: %s", qid, answer)), err
}
func (b *ChatBridge) cacheQuestionOptionsFromEvent(ev pluginapi.NotifyEvent) {
	qid := strings.TrimSpace(ev.Attributes["question_id"])
	if b == nil || b.redactionMode == pluginapi.NotifyRedactionMetadataOnly || !chatNumericIDRe.MatchString(qid) {
		return
	}
	var raw []string
	for i := 1; i <= chatMaxQuestionOptions; i++ {
		if v := strings.TrimSpace(ev.Attributes[fmt.Sprintf("option_%d", i)]); v != "" {
			raw = append(raw, v)
		}
	}
	if opts, _ := chatSanitizeQuestionOptions(raw, 0); len(opts) > 0 {
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, exists := b.questionOpts[qid]; !exists {
			if len(b.questionOrder) >= chatMaxQuestionOptsCache {
				delete(b.questionOpts, b.questionOrder[0])
				b.questionOrder = b.questionOrder[1:]
			}
			b.questionOrder = append(b.questionOrder, qid)
		}
		b.questionOpts[qid] = opts
	}
}
func (b *ChatBridge) requireRemoteDecisionGate(scope pluginapi.ChatChannelScope) error {
	if !b.policy.AllowRemoteDecisions || len(b.policy.AllowedUsers) != 1 || scope != pluginapi.ChatChannelScopePrivate {
		return fmt.Errorf("%w: remote decisions require allow_remote_decisions=true, single allowed user, and private channel", plugins.ErrIngressDecisionForbidden)
	}
	return nil
}
func (b *ChatBridge) canRemoteDecide(scope pluginapi.ChatChannelScope) bool {
	return b.requireRemoteDecisionGate(scope) == nil
}
func (b *ChatBridge) isAuthorizedOrigin(cmd pluginapi.IngressCommand) bool {
	u, ch := strings.TrimSpace(cmd.ExternalUserID), strings.TrimSpace(cmd.ChannelID)
	return u != "" && b.policy.AllowedUsers[u] && b.policy.AllowedChannelID != "" && ch == b.policy.AllowedChannelID
}
func chatDecisionKeysForInbound(ev pluginapi.ChatInboundEvent, cmd pluginapi.IngressCommand) (string, string) {
	if (cmd.Kind == pluginapi.IngressKindDecision || cmd.Action == chatCmdAwaitReturn) && cmd.ReviewID > 0 && cmd.Rev > 0 {
		k := fmt.Sprintf("%d:%d", cmd.ReviewID, cmd.Rev)
		return k, map[bool]string{true: "", false: k}[cmd.Action == chatCmdAwaitReturn]
	}
	if id, _, err := chatParseCardAction(ev, cmd); cmd.Kind == pluginapi.IngressKindCommand && cmd.Action == chatCmdDecideCard && err == nil && id > 0 {
		return fmt.Sprintf("card:%d", id), fmt.Sprintf("card:%d", id)
	}
	if qid, _, ok := chatParseQuestionAction(ev.ActionData); cmd.Kind == pluginapi.IngressKindCommand && cmd.Action == chatCmdAnswerQuestion && ok {
		return chatActionPrefixQuestion + qid, chatActionPrefixQuestion + qid
	}
	return "", ""
}
func chatParseCardAction(ev pluginapi.ChatInboundEvent, cmd pluginapi.IngressCommand) (int64, string, error) {
	rawID, dec := strings.TrimSpace(ev.ReviewID), strings.TrimSpace(cmp.Or(ev.Decision, cmd.Text))
	if l, r, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(ev.ActionData), chatActionPrefixCard), ":"); ok {
		rawID, dec = strings.TrimSpace(l), strings.TrimSpace(r)
	}
	id := cmd.ReviewID
	if parsed, err := strconv.ParseInt(strings.TrimPrefix(rawID, "card:"), 10, 64); err == nil && parsed > 0 {
		id = parsed
	}
	if dec = strings.ToLower(dec); id <= 0 || (dec != "approve" && dec != "dismiss") {
		return 0, "", errors.New("chat bridge: decide_card requires positive card_id and approve|dismiss")
	}
	return id, dec, nil
}
func chatParseWaveAction(actionData, fallbackText string) (string, string, error) {
	act, val, _ := strings.Cut(strings.ToLower(cmp.Or(strings.TrimPrefix(strings.TrimSpace(actionData), chatActionPrefixWave), strings.TrimSpace(fallbackText))), ":")
	if act == "refresh" || (act == "mode" && (val == "armed" || val == "suggest" || val == "paused")) || (act == "parallel" && (val == "dec" || val == "inc" || chatWaveParValRe.MatchString(val))) || (act == "budget" && (val == "dec" || val == "inc" || val == "unlim" || chatWaveBudValRe.MatchString(val))) {
		return act, map[bool]string{true: "", false: val}[act == "refresh"], nil
	}
	return "", "", fmt.Errorf("chat bridge: invalid wave action %q", actionData)
}
func chatParseDeveloperSubcommand(ev pluginapi.ChatInboundEvent, cmd pluginapi.IngressCommand) (string, string, error) {
	rawAct, target := "", ""
	if rest, ok := strings.CutPrefix(strings.TrimSpace(ev.ActionData), chatActionPrefixDeveloper); ok {
		l, r, hasR := strings.Cut(rest, ":")
		rawAct, target = strings.ToLower(strings.TrimSpace(l)), strings.TrimSpace(r)
		if hasR && (rawAct == "prune" || rawAct == "cleanup") && (target == "confirm" || target == "cancel") {
			rawAct, target = rawAct+":"+target, ""
		}
	} else if f := strings.Fields(strings.TrimSpace(cmp.Or(ev.Text, cmd.Text))); len(f) > 2 {
		return "", "", errors.New("используйте: /developer [on|off|fleet|logs [id]|doctor|git|breaker|retry [id]|prune|cleanup]")
	} else if len(f) > 0 {
		rawAct, target = strings.ToLower(f[0]), strings.TrimSpace(strings.Join(f[1:], ""))
	}
	target = cmp.Or(target, strings.TrimSpace(cmp.Or(cmd.TaskKey, ev.TaskKey)))
	if target != "" && (strings.HasPrefix(target, "-") || strings.Contains(target, "..") || !chatDevTargetRe.MatchString(target)) {
		return "", "", errors.New("некорректный идентификатор для /developer")
	}
	return rawAct, target, nil
}
func chatParseQuestionAction(raw string) (string, int, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(raw), chatActionPrefixQuestion)
	qid, idxStr, hasColon := strings.Cut(rest, ":")
	idx, err := strconv.Atoi(idxStr)
	return qid, idx, ok && hasColon && chatNumericIDRe.MatchString(qid) && err == nil && idx >= 1 && idx <= chatMaxQuestionOptions
}
func chatSetMD(ctx context.Context, text string, btns [][]pluginapi.ChatButton) {
	chatSetReply(ctx, ChatSemanticMessage{Text: text, Format: pluginapi.ChatFormatMarkdown, Buttons: btns})
}
