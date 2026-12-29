package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

const (
	defaultChatPollInterval, defaultChatMaxBackoff, defaultChatNotifyCooldown = 2 * time.Second, 30 * time.Second, 30 * time.Second
	defaultChatPollTimeoutSec, defaultChatReplyMaxRunes                       = 25, 3500
	chatStatePersistTimeout                                                   = 2 * time.Second
	chatStateMaxPendingOps, chatMaxWatchedTasks, chatMaxQuestionOptsCache     = 256, 64, 512
	chatAwaitingReturnReason, chatMaxErrorRunes                               = "return_reason", 220
	chatSecretBlockedMsg                                                      = "⚠️ Ответ скрыт фильтром безопасности (обнаружен возможный секрет)."
	chatDeveloperPromptPrefix                                                 = "[Режим разработчика / Developer Mode: отвечай технически точно — указывай пути файлов, SHA коммитов, диагностику логов/SQL и конкретные шаги.]\n\n"
	chatOpUpdateCursor, chatOpUpsertCorrelation, chatOpMarkDecisionSeen       = chatStateOpKind(1), chatStateOpKind(2), chatStateOpKind(3)
)

var (
	chatTypingPeriod = 4 * time.Second
	chatStreamPeriod = 1200 * time.Millisecond
	chatRiskTable    = map[string][2]string{"critical": {"P0", "high"}, "high": {"P1", "high"}, "medium": {"P1", "medium"}, "low": {"P2", "low"}}
)

type (
	// ChatRPCInvoker dispatches JSON-RPC 2.0 calls to an isolated chat.interactive plugin process.
	ChatRPCInvoker interface {
		Call(ctx context.Context, method string, params any, out any) error
	}
	// ChatPluginClient abstracts the 5 canonical chat.interactive JSON-RPC methods plus notify/send.
	ChatPluginClient interface {
		PollOnce(ctx context.Context, pluginID string, params pluginapi.ChatPollOnceParams) (pluginapi.ChatPollOnceResult, error)
		Reply(ctx context.Context, pluginID string, params pluginapi.ChatReplyParams) (pluginapi.ChatReplyResult, error)
		EditMessage(ctx context.Context, pluginID string, params pluginapi.ChatEditMessageParams) (pluginapi.ChatEditMessageResult, error)
		Typing(ctx context.Context, pluginID string, params pluginapi.ChatTypingParams) (pluginapi.ChatTypingResult, error)
		AckAction(ctx context.Context, pluginID string, params pluginapi.ChatAckActionParams) (pluginapi.ChatAckActionResult, error)
		SendNotification(ctx context.Context, pluginID string, params pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error)
	}
	// ChatBridgeConfig configures a single vendor-agnostic ChatBridge instance.
	ChatBridgeConfig struct {
		PluginID                            string
		PollInterval, MaxBackoff            time.Duration
		PollTimeoutSec, PollLimit, MaxDedup int
		Policy                              plugins.IngressPolicy
		RedactionMode                       pluginapi.NotifyRedactionMode
		NotifyBudget                        coordinator.BudgetConfig
		StateStore                          ChatBridgeStateStore
		Now                                 func() time.Time
	}
	chatNotifySenderFunc func(context.Context, pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error)
	chatStateOpKind      uint8
	chatStateOp          struct {
		kind                    chatStateOpKind
		cursor, msgID, decision string
		entry                   ChatCorrelationEntry
		seenAtUnix              int64
	}
	// ChatBridge is the transport-agnostic interactive chat bridge engine over pkg/pluginapi chat.interactive.
	ChatBridge struct {
		pluginID, cursor                    string
		client                              ChatPluginClient
		facade                              DeskChatFacade
		policy                              plugins.IngressPolicy
		redactionMode                       pluginapi.NotifyRedactionMode
		now                                 func() time.Time
		gate                                *plugins.IngressGate
		dispatcher                          *plugins.NotifyDispatcher
		pollInterval, maxBackoff            time.Duration
		pollTimeoutSec, pollLimit           int
		store                               ChatBridgeStateStore
		mu, stateMu                         sync.Mutex
		running, developerMode, stateLoaded bool
		lifeCtx                             context.Context
		lifeCancel                          context.CancelFunc
		done, stateDone, promptSem          chan struct{}
		stateCh                             chan chatStateOp
		corrMap                             map[string]ChatCorrelationEntry
		seenDecisions                       map[string]int64
		watched                             map[string]struct{}
		questionOpts                        map[string][]string
		questionOrder                       []string
		promptWG                            sync.WaitGroup
	}
)

func (f chatNotifySenderFunc) SendNotification(ctx context.Context, p pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	return f(ctx, p)
}

// NewChatBridge constructs a fail-closed, vendor-agnostic ChatBridge.
func NewChatBridge(client ChatPluginClient, facade DeskChatFacade, cfg ChatBridgeConfig) (*ChatBridge, error) {
	if client == nil || facade == nil {
		return nil, errors.New("chat bridge: client and facade are required")
	}
	pluginID := strings.TrimSpace(cfg.PluginID)
	if !isValidChatBridgePluginID(pluginID) {
		return nil, fmt.Errorf("chat bridge: invalid plugin_id %q", cfg.PluginID)
	}
	pollInterval, nowFn := cmp.Or(max(cfg.PollInterval, 0), defaultChatPollInterval), cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	users := make(map[string]bool, len(cfg.Policy.AllowedUsers))
	for u, ok := range cfg.Policy.AllowedUsers {
		if u = strings.TrimSpace(u); ok && u != "" {
			users[u] = true
		}
	}
	b := &ChatBridge{
		pluginID: pluginID, client: client, facade: facade,
		policy:        plugins.IngressPolicy{AllowedUsers: users, AllowedChannelID: strings.TrimSpace(cfg.Policy.AllowedChannelID), AllowRemoteDecisions: cfg.Policy.AllowRemoteDecisions, RequirePrivateChatForDecisions: true},
		redactionMode: cmp.Or(cfg.RedactionMode, pluginapi.NotifyRedactionSummary), now: nowFn,
		pollInterval: pollInterval, maxBackoff: max(cmp.Or(max(cfg.MaxBackoff, 0), defaultChatMaxBackoff), pollInterval),
		pollTimeoutSec: min(cmp.Or(max(cfg.PollTimeoutSec, 0), defaultChatPollTimeoutSec), pluginapi.MaxChatPollTimeoutSec),
		pollLimit:      min(max(cfg.PollLimit, 0), pluginapi.MaxChatPollLimit), store: cfg.StateStore, stateLoaded: cfg.StateStore == nil,
		corrMap: map[string]ChatCorrelationEntry{}, seenDecisions: map[string]int64{}, watched: map[string]struct{}{},
		questionOpts: map[string][]string{}, promptSem: make(chan struct{}, 1),
	}
	var err error
	if b.dispatcher, err = plugins.NewNotifyDispatcher(plugins.NotifyDispatcherConfig{Sender: chatNotifySenderFunc(b.sendNotificationTracked), BudgetConfig: cfg.NotifyBudget, RedactionMode: cfg.RedactionMode, Now: cfg.Now}); err != nil {
		return nil, err
	}
	b.ensureStateLoaded(context.Background())
	b.gate = plugins.NewIngressGate(b.policy, plugins.IngressHandler{
		OnPrompt: b.handlePrompt, OnCommand: b.handleCommand,
		OnReply: func(ctx context.Context, c pluginapi.IngressCommand) error {
			return chatCaptureReply(ctx, pluginapi.ChatFormatPlain, "Ответ записан.", func() (string, error) { return b.facade.AnswerQuestion(ctx, c.TaskKey, c.QuestionID, c.Text) })
		},
		OnDecision: func(ctx context.Context, c pluginapi.IngressCommand) error {
			return chatCaptureReply(ctx, pluginapi.ChatFormatPlain, fmt.Sprintf("Решение %s для review #%d (rev %d) применено.", c.Action, c.ReviewID, c.Rev), func() (string, error) {
				return b.facade.DecideReview(ctx, c.ReviewID, c.Rev, c.Action, strings.TrimSpace(c.Text))
			})
		},
	}, cfg.MaxDedup)
	return b, nil
}
func (b *ChatBridge) PluginID() string {
	if b == nil {
		return ""
	}
	return b.pluginID
}
func (b *ChatBridge) ChannelID() string {
	if b == nil {
		return ""
	}
	return b.policy.AllowedChannelID
}
func (b *ChatBridge) Running() bool       { return b.readFlag(func() bool { return b.running }) }
func (b *ChatBridge) DeveloperMode() bool { return b.readFlag(func() bool { return b.developerMode }) }
func (b *ChatBridge) readFlag(get func() bool) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return get()
}
func (b *ChatBridge) NotifyStats() plugins.NotifyDispatcherStats {
	if b == nil || b.dispatcher == nil {
		return plugins.NotifyDispatcherStats{}
	}
	return b.dispatcher.Stats()
}
func (b *ChatBridge) RecordProcessedEvents(n int) {
	if b != nil && b.dispatcher != nil {
		b.dispatcher.RecordProcessedEvents(n)
	}
}
func (b *ChatBridge) RecordProcessedEventKind(kind string, n int) {
	if b != nil && b.dispatcher != nil {
		b.dispatcher.RecordProcessedEventKind(kind, n)
	}
}
func (b *ChatBridge) Start(ctx context.Context) {
	b.ensureStateLoaded(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.running {
		return
	}
	lifeCtx, cancel := context.WithCancel(cmp.Or(ctx, context.Background()))
	b.running, b.lifeCtx, b.lifeCancel, b.done = true, lifeCtx, cancel, make(chan struct{})
	b.stateMu.Lock()
	if b.store != nil && b.stateCh == nil {
		ch, done := make(chan chatStateOp, chatStateMaxPendingOps), make(chan struct{})
		b.stateCh, b.stateDone = ch, done
		go func() {
			defer close(done)
			for op := range ch {
				b.applyStateOp(context.Background(), op)
			}
		}()
	}
	b.stateMu.Unlock()
	b.startReloadNotificationCheck(lifeCtx)
	go b.pollLoop(lifeCtx, b.done)
}
func (b *ChatBridge) Stop(ctx context.Context) error {
	b.mu.Lock()
	cancel, done, running := b.lifeCancel, b.done, b.running
	b.running, b.lifeCtx, b.lifeCancel, b.done = false, nil, nil, nil
	b.mu.Unlock()
	if !running {
		b.promptWG.Wait()
		return nil
	}
	cancel()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		<-done
		b.promptWG.Wait()
		b.stateMu.Lock()
		ch, sDone := b.stateCh, b.stateDone
		b.stateCh, b.stateDone = nil, nil
		b.stateMu.Unlock()
		if ch != nil {
			close(ch)
			<-sDone
		}
	}()
	select {
	case <-finished:
		return nil
	case <-cmp.Or(ctx, context.Background()).Done():
		return ctx.Err()
	}
}
func (b *ChatBridge) PollOnce(ctx context.Context) (int, error) {
	ctx = cmp.Or(ctx, context.Background())
	b.ensureStateLoaded(ctx)
	b.mu.Lock()
	cursor := b.cursor
	b.mu.Unlock()
	res, err := b.client.PollOnce(ctx, b.pluginID, pluginapi.ChatPollOnceParams{Cursor: cursor, TimeoutSeconds: b.pollTimeoutSec, Limit: b.pollLimit})
	if err = cmp.Or(err, res.Validate()); err != nil {
		return 0, err
	}
	if next := strings.TrimSpace(res.NextCursor); next != "" {
		b.updateCursor(ctx, next)
	}
	processed := 0
	for _, ev := range res.Events {
		if ctx.Err() != nil {
			return processed, ctx.Err()
		}
		if b.processEvent(ctx, ev) {
			processed++
		}
	}
	return processed, nil
}
func (b *ChatBridge) Notify(ctx context.Context, ev pluginapi.NotifyEvent, confidentiality string) error {
	if b == nil {
		return nil
	}
	c := strings.TrimSpace(confidentiality)
	private := chatIsConfidentialityPrivate(c)
	if !private {
		b.cacheQuestionOptionsFromEvent(ev)
	}
	_, err := b.dispatcher.Dispatch(ctx, plugins.NotifyEnvelope{Event: b.prepareNotifyEvent(ev, c), Visibility: plugins.NotifyVisibility(c), Private: private, Channel: b.policy.AllowedChannelID})
	return err
}
func (b *ChatBridge) NotifyActionCard(ctx context.Context, card ChatActionCard, dedupeSuffix string) error {
	if b == nil || card.ID <= 0 || chatIsConfidentialityPrivate(card.Confidentiality) {
		return nil
	}
	attrs := map[string]string{"gate_level": "CARD", "chat_type": string(pluginapi.ChatChannelScopePrivate), "review_id": fmt.Sprintf("card:%d", card.ID)}
	if kind := chatSanitizeSingleLine(card.Kind, 64); kind != "" {
		attrs["card_kind"] = kind
	}
	ri := chatRiskTable[strings.ToLower(strings.TrimSpace(card.RiskLevel))]
	suffix, ref, title := strings.TrimSpace(dedupeSuffix), chatFormatTaskRef(card.TaskKey, card.Part), chatSanitizeSingleLine(cmp.Or(card.Title, card.Summary), 140)
	return b.Notify(ctx, pluginapi.NotifyEvent{
		SchemaVersion: pluginapi.NotifySchemaVersion, Kind: pluginapi.NotifyEventDecisionBlocked, Priority: cmp.Or(pluginapi.NotifyPriority(ri[0]), pluginapi.NotifyPriorityP2), RiskLevel: pluginapi.NotifyRiskLevel(ri[1]),
		RedactionMode: b.redactionMode, TaskKey: strings.TrimSpace(card.TaskKey), OccurredAt: b.now().UTC(), Summary: strings.TrimSpace(card.Summary), Attributes: attrs,
		DedupeKey: fmt.Sprintf("card:%d", card.ID) + map[bool]string{true: ":" + suffix}[suffix != ""],
		Title:     map[bool]string{true: fmt.Sprintf("[Карточка #%d] %s — %s", card.ID, ref, title), false: strings.TrimSpace(fmt.Sprintf("[Карточка #%d] %s", card.ID, cmp.Or(title, ref)))}[ref != "" && title != ""],
	}, string(plugins.NotifyVisibilityPublic))
}
func (b *ChatBridge) SetDeveloperMode(ctx context.Context, enabled bool) error {
	if b == nil {
		return errors.New("chat bridge: nil bridge")
	}
	b.mu.Lock()
	b.developerMode = enabled
	b.mu.Unlock()
	if b.store == nil {
		return nil
	}
	pCtx, cancel := context.WithTimeout(context.WithoutCancel(cmp.Or(ctx, context.Background())), chatStatePersistTimeout)
	defer cancel()
	return b.store.SetMetadata(pCtx, ChatMetaDeveloperMode, enabled)
}
func (b *ChatBridge) WatchTask(taskKey string) (bool, error) {
	key, ok := chatNormalizeTaskKey(taskKey)
	if b == nil || !ok {
		return false, fmt.Errorf("некорректный ключ задачи %q", strings.TrimSpace(taskKey))
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, exists := b.watched[key]; exists {
		return false, nil
	}
	if len(b.watched) >= chatMaxWatchedTasks {
		return false, fmt.Errorf("достигнут лимит подписок (%d)", chatMaxWatchedTasks)
	}
	b.watched[key] = struct{}{}
	return true, nil
}
func (b *ChatBridge) UnwatchTask(taskKey string) bool   { return b.watchOp(taskKey, true) }
func (b *ChatBridge) IsTaskWatched(taskKey string) bool { return b.watchOp(taskKey, false) }
func (b *ChatBridge) watchOp(taskKey string, remove bool) bool {
	key, ok := chatNormalizeTaskKey(taskKey)
	if b == nil || !ok {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	_, exists := b.watched[key]
	if remove {
		delete(b.watched, key)
	}
	return exists
}
func (b *ChatBridge) ListWatchedTasks() []string {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Sorted(maps.Keys(b.watched))
}
func (b *ChatBridge) TrackCorrelation(ctx context.Context, msgID string, e ChatCorrelationEntry) {
	if msgID = strings.TrimSpace(msgID); b == nil || msgID == "" {
		return
	}
	clean := ChatCorrelationEntry{ChatID: cmp.Or(strings.TrimSpace(e.ChatID), b.policy.AllowedChannelID), ThreadID: strings.TrimSpace(e.ThreadID), TaskKey: strings.TrimSpace(e.TaskKey), QuestionID: strings.TrimSpace(e.QuestionID), ReviewID: strings.TrimSpace(e.ReviewID), Rev: max(e.Rev, 0), AwaitingReturnReason: e.AwaitingReturnReason, RecordedAtUnix: cmp.Or(max(e.RecordedAtUnix, 0), b.now().UTC().Unix())}
	b.mu.Lock()
	b.corrMap[msgID] = clean
	b.corrMap = pruneChatMap(b.corrMap, MaxChatCorrEntries, func(c ChatCorrelationEntry) int64 { return c.RecordedAtUnix })
	b.mu.Unlock()
	b.enqueueStateOp(ctx, chatStateOp{kind: chatOpUpsertCorrelation, msgID: msgID, entry: clean})
}
func (b *ChatBridge) LookupCorrelation(msgID string) (ChatCorrelationEntry, bool) {
	if msgID = strings.TrimSpace(msgID); b == nil || msgID == "" {
		return ChatCorrelationEntry{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	e, ok := b.corrMap[msgID]
	return e, ok
}
func (b *ChatBridge) StateSnapshot() ChatBridgeState {
	out := emptyChatBridgeState()
	if b == nil {
		return out
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out.Cursor, out.CorrMap, out.SeenDecisions = b.cursor, maps.Clone(b.corrMap), maps.Clone(b.seenDecisions)
	out.SetDeveloperMode(b.developerMode)
	return out
}
func (b *ChatBridge) pollLoop(ctx context.Context, done chan struct{}) {
	defer close(done)
	backoff := b.pollInterval
	for ctx.Err() == nil {
		wait := b.pollInterval
		if n, err := b.PollOnce(ctx); ctx.Err() != nil {
			return
		} else if err != nil {
			slog.Warn(fmt.Sprintf("chat bridge (%s): poll failed: %v", b.pluginID, chatSanitizeErrLog(err)))
			wait, backoff = backoff, min(backoff*2, b.maxBackoff)
		} else if backoff = b.pollInterval; n > 0 {
			continue
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
func (b *ChatBridge) ensureStateLoaded(ctx context.Context) {
	if b == nil || b.store == nil || b.readFlag(func() bool { return b.stateLoaded }) {
		return
	}
	loadCtx, cancel := context.WithTimeout(cmp.Or(ctx, context.Background()), chatStatePersistTimeout)
	defer cancel()
	st, err := b.store.Load(loadCtx)
	if err != nil {
		slog.Warn(fmt.Sprintf("chat bridge (%s): load state failed: %v", b.pluginID, chatSanitizeErrLog(err)))
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cursor, b.developerMode, b.stateLoaded = cmp.Or(b.cursor, strings.TrimSpace(st.Cursor)), st.DeveloperMode(), true
	for k, v := range st.CorrMap {
		if k = strings.TrimSpace(k); k != "" && v.RecordedAtUnix >= b.corrMap[k].RecordedAtUnix {
			b.corrMap[k] = v
		}
	}
	for k, ts := range st.SeenDecisions {
		if k = strings.TrimSpace(k); k != "" && ts > b.seenDecisions[k] {
			b.seenDecisions[k] = ts
		}
	}
	b.corrMap = pruneChatMap(b.corrMap, MaxChatCorrEntries, func(e ChatCorrelationEntry) int64 { return e.RecordedAtUnix })
	b.seenDecisions = pruneChatMap(b.seenDecisions, MaxChatSeenDecisions, func(ts int64) int64 { return ts })
}
func (b *ChatBridge) enqueueStateOp(ctx context.Context, op chatStateOp) {
	if b.store == nil {
		return
	}
	b.stateMu.Lock()
	ch := b.stateCh
	if ch != nil {
		select {
		case ch <- op:
		default:
		}
	}
	b.stateMu.Unlock()
	if ch == nil {
		b.applyStateOp(ctx, op)
	}
}
func (b *ChatBridge) applyStateOp(ctx context.Context, op chatStateOp) {
	opCtx, cancel := context.WithTimeout(context.WithoutCancel(cmp.Or(ctx, context.Background())), chatStatePersistTimeout)
	defer cancel()
	var err error
	if op.kind == chatOpUpdateCursor {
		_, err = b.store.UpdateCursor(opCtx, op.cursor)
	} else if op.kind == chatOpUpsertCorrelation {
		err = b.store.UpsertCorrelation(opCtx, op.msgID, op.entry)
	} else if op.kind == chatOpMarkDecisionSeen {
		err = b.store.MarkDecisionSeen(opCtx, op.decision, op.seenAtUnix)
	}
	if err != nil {
		slog.Warn(fmt.Sprintf("chat bridge (%s): state persist failed: %v", b.pluginID, chatSanitizeErrLog(err)))
	}
}
func (b *ChatBridge) updateCursor(ctx context.Context, next string) {
	b.mu.Lock()
	curN, cErr := strconv.ParseInt(b.cursor, 10, 64)
	nextN, nErr := strconv.ParseInt(next, 10, 64)
	if b.cursor == next || (cErr == nil && curN >= 0 && nErr == nil && nextN <= curN) {
		b.mu.Unlock()
		return
	}
	b.cursor = next
	b.mu.Unlock()
	b.enqueueStateOp(ctx, chatStateOp{kind: chatOpUpdateCursor, cursor: next})
}
func (b *ChatBridge) sendNotificationTracked(ctx context.Context, p pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	res, err := b.client.SendNotification(ctx, b.pluginID, p)
	if err == nil && res.Delivered && strings.TrimSpace(res.MessageID) != "" {
		rev, _ := strconv.ParseInt(strings.TrimSpace(p.Event.Attributes["rev"]), 10, 64)
		if e := (ChatCorrelationEntry{ChatID: strings.TrimSpace(b.policy.AllowedChannelID), TaskKey: strings.TrimSpace(p.Event.TaskKey), QuestionID: strings.TrimSpace(p.Event.Attributes["question_id"]), ReviewID: strings.TrimSpace(p.Event.Attributes["review_id"]), Rev: max(rev, 0), RecordedAtUnix: b.now().UTC().Unix()}); chatHasCorrelation(e) {
			b.TrackCorrelation(ctx, res.MessageID, e)
		}
	}
	return res, err
}
func (b *ChatBridge) prepareNotifyEvent(ev pluginapi.NotifyEvent, confidentiality string) pluginapi.NotifyEvent {
	if chatIsConfidentialityPrivate(confidentiality) || !b.DeveloperMode() || b.redactionMode == pluginapi.NotifyRedactionMetadataOnly || ev.RedactionMode == pluginapi.NotifyRedactionMetadataOnly {
		return ev
	}
	if ev.Attributes = maps.Clone(ev.Attributes); ev.Attributes == nil {
		ev.Attributes = map[string]string{}
	}
	if _, exists := ev.Attributes[ChatMetaDeveloperMode]; exists || len(ev.Attributes) < pluginapi.MaxNotifyAttributes {
		ev.Attributes[ChatMetaDeveloperMode] = "true"
	}
	return ev
}
func (b *ChatBridge) processEvent(ctx context.Context, ev pluginapi.ChatInboundEvent) bool {
	if ev.Validate() != nil {
		return false
	}
	ev = b.enrichInboundEvent(ev)
	cmd, ok := b.translateInboundEvent(ev)
	if !ok {
		return false
	}
	reply := chatReplyState{}
	reqCtx := context.WithValue(context.WithValue(ctx, chatReplyCtxKey{}, &reply), chatEventCtxKey{}, ev)
	if err := b.handleWithStateDedup(reqCtx, ev, cmd); err != nil {
		b.ackActionResult(ctx, ev, cmd, false, "", err)
		b.handleGateError(ctx, ev, cmd, err)
		return false
	}
	b.ackActionResult(ctx, ev, cmd, true, reply.msg.AwaitingInputKind, nil)
	b.sendSemanticReply(ctx, ev, reply.msg)
	return true
}
func (b *ChatBridge) handleWithStateDedup(reqCtx context.Context, ev pluginapi.ChatInboundEvent, cmd pluginapi.IngressCommand) error {
	checkKey, recordKey := chatDecisionKeysForInbound(ev, cmd)
	if checkKey != "" && b.isAuthorizedOrigin(cmd) && b.readFlag(func() bool { _, seen := b.seenDecisions[checkKey]; return seen }) {
		return fmt.Errorf("%w: persisted decision %s", plugins.ErrIngressReplay, checkKey)
	}
	if err := b.gate.Handle(reqCtx, cmd); err != nil {
		return err
	}
	if recordKey != "" {
		ts := b.now().UTC().Unix()
		b.mu.Lock()
		b.seenDecisions[recordKey] = max(b.seenDecisions[recordKey], ts)
		b.seenDecisions = pruneChatMap(b.seenDecisions, MaxChatSeenDecisions, func(v int64) int64 { return v })
		b.mu.Unlock()
		b.enqueueStateOp(reqCtx, chatStateOp{kind: chatOpMarkDecisionSeen, decision: recordKey, seenAtUnix: ts})
	}
	return nil
}
func (b *ChatBridge) ackActionResult(ctx context.Context, ev pluginapi.ChatInboundEvent, cmd pluginapi.IngressCommand, accepted bool, awaitingKind string, handleErr error) {
	if strings.TrimSpace(ev.ActionEventID) == "" {
		return
	}
	checkKey, _ := chatDecisionKeysForInbound(ev, cmd)
	ackText := map[bool]string{true: "Принято", false: chatFormatErrorReply(handleErr)}[accepted]
	if accepted {
		if cmd.Action == chatCmdDecideCard && strings.HasSuffix(strings.ToLower(strings.TrimSpace(ev.ActionData)), ":dismiss") {
			ackText = "Отклонено"
		} else if cmd.Action == chatCmdAnswerQuestion {
			ackText = "Ответ принят"
		} else if awaitingKind == chatAwaitingReturnReason {
			ackText = "Ответьте на сообщение с причиной возврата"
		}
	}
	_, _ = b.client.AckAction(ctx, b.pluginID, pluginapi.ChatAckActionParams{ActionEventID: strings.TrimSpace(ev.ActionEventID), MessageID: strings.TrimSpace(ev.MessageID), DecisionKey: checkKey, Accepted: accepted, AckText: chatSanitizeSingleLine(ackText, pluginapi.MaxChatAckTextRunes), AwaitingInputKind: awaitingKind, ReviewID: strings.TrimSpace(ev.ReviewID), Rev: ev.Rev})
}
func (b *ChatBridge) handleGateError(ctx context.Context, ev pluginapi.ChatInboundEvent, cmd pluginapi.IngressCommand, err error) {
	slog.Warn(fmt.Sprintf("chat bridge (%s): inbound %s (event=%s) failed: %v", b.pluginID, cmd.Kind, cmd.UpdateID, chatSanitizeErrLog(err)))
	if !errors.Is(err, plugins.ErrIngressUnauthorizedUser) && !errors.Is(err, plugins.ErrIngressUnauthorizedChannel) && !errors.Is(err, plugins.ErrIngressReplay) && !errors.Is(err, plugins.ErrIngressSecretBlocked) && !errors.Is(err, plugins.ErrIngressDecisionForbidden) && b.isAuthorizedOrigin(cmd) {
		b.sendSemanticReply(ctx, ev, ChatSemanticMessage{Text: chatFormatErrorReply(err), Format: pluginapi.ChatFormatPlain})
	}
}
func (b *ChatBridge) sendSemanticReply(ctx context.Context, ev pluginapi.ChatInboundEvent, msg ChatSemanticMessage) {
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return
	}
	format, buttons, awaiting := msg.Format.Normalized(), msg.Buttons, strings.TrimSpace(msg.AwaitingInputKind)
	if plugins.CheckOutboundCommentSafe(text) != nil {
		text, format, buttons, awaiting = chatSecretBlockedMsg, pluginapi.ChatFormatPlain, nil, ""
	}
	ch, tk, qid := cmp.Or(strings.TrimSpace(ev.ChannelID), b.policy.AllowedChannelID), strings.TrimSpace(ev.TaskKey), strings.TrimSpace(ev.QuestionID)
	corrID := map[bool]string{true: tk + ":" + qid, false: map[bool]string{true: "question:" + qid, false: tk}[tk == "" && qid != ""]}[tk != "" && qid != ""]
	for i, chunk := range chatChunkText(text, defaultChatReplyMaxRunes) {
		p := pluginapi.ChatReplyParams{ChannelID: ch, Text: chunk, Format: format, CorrelationID: corrID, ReviewID: strings.TrimSpace(ev.ReviewID), Rev: ev.Rev}
		if i == 0 {
			p.ReplyToMessageID, p.Buttons, p.AwaitingInputKind = strings.TrimSpace(ev.MessageID), buttons, awaiting
		}
		res, err := b.client.Reply(ctx, b.pluginID, p)
		if err != nil {
			slog.Warn(fmt.Sprintf("chat bridge (%s): reply failed: %v", b.pluginID, chatSanitizeErrLog(err)))
			return
		}
		if e := (ChatCorrelationEntry{ChatID: ch, TaskKey: tk, QuestionID: qid, ReviewID: strings.TrimSpace(ev.ReviewID), Rev: max(ev.Rev, 0), AwaitingReturnReason: awaiting == chatAwaitingReturnReason, RecordedAtUnix: b.now().UTC().Unix()}); i == 0 && chatHasCorrelation(e) {
			b.TrackCorrelation(ctx, res.MessageID, e)
			if e.AwaitingReturnReason && ev.MessageID != res.MessageID {
				b.TrackCorrelation(ctx, ev.MessageID, e)
			}
		}
	}
}
func chatHasCorrelation(e ChatCorrelationEntry) bool {
	return e.TaskKey != "" || e.QuestionID != "" || e.ReviewID != "" || e.AwaitingReturnReason
}
func chatSetReply(ctx context.Context, msg ChatSemanticMessage) {
	if dst, ok := ctx.Value(chatReplyCtxKey{}).(*chatReplyState); ok && dst != nil {
		dst.msg = msg
	}
}
func chatCaptureReply(ctx context.Context, format pluginapi.ChatTextFormat, fallback string, fn func() (string, error)) error {
	reply, err := fn()
	if err == nil {
		chatSetReply(ctx, ChatSemanticMessage{Text: cmp.Or(strings.TrimSpace(reply), fallback), Format: format})
	}
	return err
}
