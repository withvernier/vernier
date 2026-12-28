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
	"vernier/internal/security"
	"vernier/pkg/pluginapi"
)

const (
	// DefaultTelegramPluginID is the canonical manifest ID of vrn-plugin-telegram.
	DefaultTelegramPluginID       = "vrn-plugin-telegram"
	telegramMethodPollOnce        = "telegram/poll_once"
	telegramMethodReply           = "telegram/reply"
	telegramAwaitReturnCmd        = "await_return_reason"
	telegramActionCardCmd         = "decide_card"
	telegramAnswerQuestionCmd     = "answer_question"
	telegramQuestionCallbackKind  = "question_callback"
	telegramParseModeHTML         = "HTML"
	telegramSecretBlockedMsg      = chatSecretBlockedMsg
	maxTelegramErrorRunes         = chatMaxErrorRunes
	maxTelegramReplyRunes         = 3500
	defaultTelegramNotifyCooldown = 30 * time.Second
)

type (
	TelegramPollOnceParams struct {
		Offset         int64 `json:"offset,omitempty"`
		TimeoutSeconds *int  `json:"timeout_seconds,omitempty"`
	}
	TelegramPollOnceResult struct {
		Events     []TelegramInboundEvent `json:"events"`
		NextOffset int64                  `json:"next_offset"`
	}
	TelegramInboundEvent struct {
		Kind             string `json:"kind"`
		UpdateID         int64  `json:"update_id"`
		MessageID        int64  `json:"message_id,omitempty"`
		ReplyToMessageID int64  `json:"reply_to_message_id,omitempty"`
		CallbackQueryID  string `json:"callback_query_id,omitempty"`
		CallbackData     string `json:"callback_data,omitempty"`
		UserID           string `json:"user_id"`
		ChatID           string `json:"chat_id"`
		ChatType         string `json:"chat_type,omitempty"`
		TaskKey          string `json:"task_key,omitempty"`
		QuestionID       string `json:"question_id,omitempty"`
		ReviewID         string `json:"review_id,omitempty"`
		LetterID         string `json:"letter_id,omitempty"`
		Rev              int64  `json:"rev,omitempty"`
		Action           string `json:"action,omitempty"`
		Command          string `json:"command,omitempty"`
		Text             string `json:"text,omitempty"`
		AwaitingReason   bool   `json:"awaiting_reason,omitempty"`
	}
	TelegramReplyParams struct {
		Text                  string `json:"text"`
		ParseMode             string `json:"parse_mode,omitempty"`
		ReplyToMessageID      int64  `json:"reply_to_message_id,omitempty"`
		TaskKey               string `json:"task_key,omitempty"`
		QuestionID            string `json:"question_id,omitempty"`
		ReviewID              string `json:"review_id,omitempty"`
		Rev                   int64  `json:"rev,omitempty"`
		AwaitingReturnReason  bool   `json:"awaiting_return_reason,omitempty"`
		ReplyMarkup           any    `json:"reply_markup,omitempty"`
		DisableWebPagePreview bool   `json:"disable_web_page_preview,omitempty"`
	}
	TelegramReplyResult struct {
		MessageID  int64  `json:"message_id"`
		ExternalID string `json:"external_id"`
	}
	TelegramActionCard struct {
		ID                                                              int64
		Kind, RiskLevel, TaskKey, Part, Title, Summary, Confidentiality string
	}
	TelegramBridgeConfig struct {
		PluginID                 string
		PollInterval, MaxBackoff time.Duration
		PollTimeoutSec, MaxDedup int
		Policy                   plugins.IngressPolicy
		RedactionMode            pluginapi.NotifyRedactionMode
		NotifyBudget             coordinator.BudgetConfig
		StateStore               TelegramStateStore
		Now                      func() time.Time
	}
	TelegramPluginClient interface {
		PollOnce(ctx context.Context, pluginID string, params TelegramPollOnceParams) (TelegramPollOnceResult, error)
		Reply(ctx context.Context, pluginID string, params TelegramReplyParams) (TelegramReplyResult, error)
		SendNotification(ctx context.Context, pluginID string, params pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error)
	}
	TelegramRPCInvoker interface {
		Call(ctx context.Context, method string, params any, out any) error
	}
	TelegramDeskActions interface {
		SendCoordinatorPrompt(ctx context.Context, text string) (reply string, err error)
		AnswerQuestion(ctx context.Context, taskKey, questionID, text string) (reply string, err error)
		GetShiftStatus(ctx context.Context) (summary string, err error)
		StopTaskRun(ctx context.Context, taskKey string) (reply string, err error)
		DecideReview(ctx context.Context, reviewID, rev int64, action, reason string) (reply string, err error)
	}
	telegramCardDecider interface {
		DecideActionCard(ctx context.Context, cardID int64, decision string) (string, error)
	}
	TelegramClientFactory func(reg *plugins.Registry, cfg TelegramBridgeConfig) (TelegramPluginClient, func(context.Context) error, error)
	telegramEventCtxKey   struct{}
	telegramFlatNotify    struct {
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
	telegramPluginNotifyResp struct {
		Status     string `json:"status"`
		ExternalID string `json:"external_id,omitempty"`
		Error      string `json:"error,omitempty"`
	}
	notifySenderFunc       func(context.Context, pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error)
	registryTelegramClient struct {
		reg *plugins.Registry
		rpc TelegramRPCInvoker
	}
	// TelegramBridge is the legacy Telegram bridge shim retained until R6 removal.
	TelegramBridge struct {
		pluginID                 string
		client                   TelegramPluginClient
		actions                  TelegramDeskActions
		policy                   plugins.IngressPolicy
		redactionMode            pluginapi.NotifyRedactionMode
		now                      func() time.Time
		gate                     *plugins.IngressGate
		dispatcher               *plugins.NotifyDispatcher
		pollInterval, maxBackoff time.Duration
		pollTimeoutSec           int
		mu                       sync.Mutex
		offset                   int64
		running                  bool
		lifeCtx                  context.Context
		lifeCancel               context.CancelFunc
		done                     chan struct{}
		stateWire                *telegramStateWire
	}
)

func (f notifySenderFunc) SendNotification(ctx context.Context, p pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	return f(ctx, p)
}
func NewRegistryTelegramClient(reg *plugins.Registry, rpc TelegramRPCInvoker) TelegramPluginClient {
	return &registryTelegramClient{reg: reg, rpc: rpc}
}
func (c *registryTelegramClient) callRPC(ctx context.Context, pluginID, method string, params, out any) error {
	if c == nil || c.rpc == nil {
		return fmt.Errorf("telegram bridge: RPC invoker unavailable for %s", cmp.Or(strings.TrimSpace(pluginID), DefaultTelegramPluginID))
	}
	return c.rpc.Call(ctx, method, params, out)
}
func (c *registryTelegramClient) PollOnce(ctx context.Context, pluginID string, params TelegramPollOnceParams) (TelegramPollOnceResult, error) {
	var res TelegramPollOnceResult
	return res, c.callRPC(ctx, pluginID, telegramMethodPollOnce, params, &res)
}
func (c *registryTelegramClient) Reply(ctx context.Context, pluginID string, params TelegramReplyParams) (TelegramReplyResult, error) {
	var res TelegramReplyResult
	if err := plugins.CheckOutboundCommentSafe(params.Text); err != nil {
		return res, err
	}
	return res, c.callRPC(ctx, pluginID, telegramMethodReply, params, &res)
}
func (c *registryTelegramClient) SendNotification(ctx context.Context, pluginID string, params pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	if c == nil {
		return pluginapi.NotifySendResult{}, fmt.Errorf("telegram bridge: RPC invoker unavailable for %s", cmp.Or(strings.TrimSpace(pluginID), DefaultTelegramPluginID))
	}
	if err := cmp.Or(params.Validate(), plugins.CheckOutboundNotifySafe(ctx, params)); err != nil {
		return pluginapi.NotifySendResult{}, err
	}
	if c.rpc == nil && c.reg != nil {
		return c.reg.SendNotification(ctx, params)
	}
	payload := buildTelegramNotifySendPayload(params.Event)
	var rawResp telegramPluginNotifyResp
	if err := c.callRPC(ctx, pluginID, pluginapi.MethodNotifySend, payload, &rawResp); err != nil {
		return pluginapi.NotifySendResult{}, err
	}
	if rawResp.Status != "" && rawResp.Status != "delivered" {
		return pluginapi.NotifySendResult{}, fmt.Errorf("telegram bridge: notify/send %s: %s", rawResp.Status, strings.TrimSpace(rawResp.Error))
	}
	msgID, _ := plugins.SanitizeEgressText(rawResp.ExternalID)
	return pluginapi.NotifySendResult{Delivered: true, MessageID: msgID, Provider: cmp.Or(strings.TrimSpace(pluginID), DefaultTelegramPluginID)}, nil
}

// NewTelegramBridge constructs a fail-closed TelegramBridge with IngressGate and NotifyDispatcher.
func NewTelegramBridge(client TelegramPluginClient, actions TelegramDeskActions, cfg TelegramBridgeConfig) (*TelegramBridge, error) {
	if client == nil || actions == nil {
		return nil, errors.New("telegram bridge: client and actions are required")
	}
	pluginID, pollInterval := cmp.Or(strings.TrimSpace(cfg.PluginID), DefaultTelegramPluginID), cmp.Or(max(cfg.PollInterval, 0), 2*time.Second)
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	b := &TelegramBridge{
		pluginID: pluginID, client: client, actions: actions, policy: cloneIngressPolicy(cfg.Policy),
		redactionMode: cmp.Or(cfg.RedactionMode, pluginapi.NotifyRedactionSummary), now: nowFn,
		pollInterval: pollInterval, pollTimeoutSec: min(cmp.Or(max(cfg.PollTimeoutSec, 0), 25), 50),
		maxBackoff: max(cmp.Or(max(cfg.MaxBackoff, 0), 30*time.Second), pollInterval),
	}
	var err error
	if b.dispatcher, err = plugins.NewNotifyDispatcher(plugins.NotifyDispatcherConfig{Sender: notifySenderFunc(b.sendNotificationTracked), BudgetConfig: cfg.NotifyBudget, RedactionMode: cfg.RedactionMode, Now: cfg.Now}); err != nil {
		return nil, err
	}
	b.initStateWire(cfg.StateStore)
	b.gate = plugins.NewIngressGate(b.policy, plugins.IngressHandler{
		OnPrompt: func(ctx context.Context, cmd pluginapi.IngressCommand) error {
			return captureTelegramReply(ctx, "Сообщение передано Координатору.", func() (string, error) { return b.actions.SendCoordinatorPrompt(ctx, cmd.Text) })
		},
		OnReply: func(ctx context.Context, cmd pluginapi.IngressCommand) error {
			return captureTelegramReply(ctx, "Ответ записан.", func() (string, error) { return b.actions.AnswerQuestion(ctx, cmd.TaskKey, cmd.QuestionID, cmd.Text) })
		},
		OnCommand: b.handleCommand,
		OnDecision: func(ctx context.Context, cmd pluginapi.IngressCommand) error {
			return captureTelegramReply(ctx, fmt.Sprintf("Решение %s для review #%d (rev %d) применено.", cmd.Action, cmd.ReviewID, cmd.Rev), func() (string, error) {
				return b.actions.DecideReview(ctx, cmd.ReviewID, cmd.Rev, cmd.Action, strings.TrimSpace(cmd.Text))
			})
		},
	}, cfg.MaxDedup)
	return b, nil
}
func (b *TelegramBridge) PollOnce(ctx context.Context) (int, error) {
	ctx = cmp.Or(ctx, context.Background())
	b.mu.Lock()
	offset := b.offset
	b.mu.Unlock()
	timeout := b.pollTimeoutSec
	res, err := b.client.PollOnce(ctx, b.pluginID, TelegramPollOnceParams{Offset: offset, TimeoutSeconds: &timeout})
	if err != nil {
		return 0, err
	}
	high := res.NextOffset
	for _, ev := range res.Events {
		high = max(high, ev.UpdateID+1)
	}
	b.advanceOffset(ctx, high)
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
func (b *TelegramBridge) Start(ctx context.Context) {
	b.ensureStateLoaded(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.running {
		lifeCtx, cancel := context.WithCancel(cmp.Or(ctx, context.Background()))
		b.running, b.lifeCtx, b.lifeCancel, b.done = true, lifeCtx, cancel, make(chan struct{})
		b.startStateWorker()
		go b.pollLoop(lifeCtx, b.done)
	}
}
func (b *TelegramBridge) Stop(ctx context.Context) error {
	b.mu.Lock()
	cancel, done, running := b.lifeCancel, b.done, b.running
	b.running, b.lifeCtx, b.lifeCancel, b.done = false, nil, nil, nil
	b.mu.Unlock()
	if !running {
		return nil
	}
	cancel()
	waitAll := func() { <-done; b.flushStateWorker() }
	if ctx != nil && ctx.Done() != nil {
		finished := make(chan struct{})
		go func() { defer close(finished); waitAll() }()
		select {
		case <-finished:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	waitAll()
	return nil
}
func (b *TelegramBridge) Notify(ctx context.Context, ev pluginapi.NotifyEvent, confidentiality string) error {
	c := strings.TrimSpace(confidentiality)
	_, err := b.dispatcher.Dispatch(ctx, plugins.NotifyEnvelope{Event: ev, Visibility: plugins.NotifyVisibility(c), Private: strings.EqualFold(c, string(plugins.NotifyVisibilityPrivate))})
	return err
}
func (b *TelegramBridge) NotifyStats() plugins.NotifyDispatcherStats { return b.dispatcher.Stats() }
func (b *TelegramBridge) pollLoop(ctx context.Context, done chan struct{}) {
	defer close(done)
	backoff := b.pollInterval
	for ctx.Err() == nil {
		wait := b.pollInterval
		n, err := b.PollOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.Warn(fmt.Sprintf("telegram bridge: poll failed: %v", sanitizeTelegramErrorForLog(err)))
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
func (b *TelegramBridge) processEvent(ctx context.Context, ev TelegramInboundEvent) bool {
	ev = b.enrichInboundEvent(ev)
	cmd, ok := b.translateInboundEvent(ev)
	if !ok {
		return false
	}
	reply := telegramReplyState{}
	reqCtx := context.WithValue(context.WithValue(ctx, telegramReplyCtxKey{}, &reply), telegramEventCtxKey{}, ev)
	if err := b.handleWithStateDedup(reqCtx, ev, cmd); err != nil {
		b.handleGateError(ctx, ev, cmd, err)
		return false
	}
	if text := strings.TrimSpace(reply.text); text != "" {
		parseMode := reply.parseMode
		if cmd.Kind == pluginapi.IngressKindPrompt && parseMode == "" && !reply.awaitingReturnReason {
			text, parseMode = RenderMarkdownToTelegramHTML(text), telegramParseModeHTML
		}
		b.sendReplyTracked(ctx, ev, text, parseMode, reply.awaitingReturnReason, nil)
	}
	return true
}
func (b *TelegramBridge) handleCommand(ctx context.Context, cmd pluginapi.IngressCommand) error {
	switch cmd.Action {
	case "status":
		return captureTelegramReply(ctx, "Смена активна, блокировок нет.", func() (string, error) { return b.actions.GetShiftStatus(ctx) })
	case "stop":
		if strings.TrimSpace(cmd.TaskKey) == "" {
			return errors.New("telegram bridge: stop requires task_key")
		}
		return captureTelegramReply(ctx, fmt.Sprintf("Остановка %s выполнена.", cmd.TaskKey), func() (string, error) { return b.actions.StopTaskRun(ctx, cmd.TaskKey) })
	case telegramWatchCommand:
		return captureTelegramReply(ctx, "", func() (string, error) { return b.handleWatchCommand(cmd) })
	case telegramUnwatchCommand:
		return captureTelegramReply(ctx, "", func() (string, error) { return b.handleUnwatchCommand(cmd) })
	case telegramAwaitReturnCmd:
		setTelegramReplyState(ctx, fmt.Sprintf("Ответьте на это сообщение с причиной возврата для review #%d (rev %d).", cmd.ReviewID, cmd.Rev), "", true)
		return nil
	case telegramActionCardCmd:
		return b.handleLegacyCardCompat(ctx, cmd)
	default:
		return fmt.Errorf("telegram bridge: unsupported command %q", cmd.Action)
	}
}
func (b *TelegramBridge) handleLegacyCardCompat(ctx context.Context, cmd pluginapi.IngressCommand) error {
	if !b.policy.AllowRemoteDecisions || len(b.policy.AllowedUsers) != 1 || strings.ToLower(strings.TrimSpace(cmd.ChatType)) != "private" {
		return plugins.ErrIngressDecisionForbidden
	}
	decider, ok := b.actions.(telegramCardDecider)
	if !ok {
		return errors.New("telegram bridge: action cards unsupported")
	}
	ev, _ := ctx.Value(telegramEventCtxKey{}).(TelegramInboundEvent)
	id, err := strconv.ParseInt(strings.TrimPrefix(strings.TrimSpace(ev.ReviewID), "card:"), 10, 64)
	if err != nil || id <= 0 {
		id = cmd.ReviewID
	}
	dec := strings.ToLower(strings.TrimSpace(cmp.Or(ev.Action, cmd.Text)))
	return captureTelegramReply(ctx, "", func() (string, error) { return decider.DecideActionCard(ctx, id, dec) })
}
func (b *TelegramBridge) handleGateError(ctx context.Context, ev TelegramInboundEvent, cmd pluginapi.IngressCommand, err error) {
	if !errors.Is(err, plugins.ErrIngressUnauthorizedUser) && !errors.Is(err, plugins.ErrIngressUnauthorizedChannel) &&
		!errors.Is(err, plugins.ErrIngressReplay) && !errors.Is(err, plugins.ErrIngressSecretBlocked) &&
		!errors.Is(err, plugins.ErrIngressDecisionForbidden) && b.isAuthorizedOrigin(cmd) {
		b.sendReplyTracked(ctx, ev, formatTelegramErrorReply(err), "", false, nil)
	}
}
func (b *TelegramBridge) isAuthorizedOrigin(cmd pluginapi.IngressCommand) bool {
	u, ch := strings.TrimSpace(cmd.ExternalUserID), strings.TrimSpace(cmd.ChannelID)
	return u != "" && b.policy.AllowedUsers[u] && b.policy.AllowedChannelID != "" && ch == b.policy.AllowedChannelID
}
func (b *TelegramBridge) translateInboundEvent(ev TelegramInboundEvent) (pluginapi.IngressCommand, bool) {
	chatType := cmp.Or(strings.ToLower(strings.TrimSpace(ev.ChatType)), map[bool]string{true: "group", false: "private"}[strings.HasPrefix(strings.TrimSpace(ev.ChatID), "-")])
	updateID := ""
	if ev.UpdateID > 0 {
		updateID = strconv.FormatInt(ev.UpdateID, 10)
	}
	cmd := pluginapi.IngressCommand{SourcePlugin: b.pluginID, UpdateID: updateID, ExternalUserID: strings.TrimSpace(ev.UserID), ChannelID: strings.TrimSpace(ev.ChatID), ChatType: chatType, TaskKey: strings.TrimSpace(ev.TaskKey), QuestionID: strings.TrimSpace(ev.QuestionID), Text: ev.Text, Rev: ev.Rev}
	if rid, err := strconv.ParseInt(strings.TrimSpace(ev.ReviewID), 10, 64); err == nil && rid > 0 {
		cmd.ReviewID = rid
	}
	switch strings.TrimSpace(ev.Kind) {
	case "task_prompt":
		cmd.Kind = pluginapi.IngressKindPrompt
		if trimmed := strings.TrimSpace(ev.Text); trimmed != "" && !strings.HasPrefix(strings.ToLower(trimmed), "/task") {
			cmd.Text = "/task " + trimmed
		}
	case "coordinator_chat":
		cmd.Kind = pluginapi.IngressKindPrompt
	case "reply":
		if strings.TrimSpace(cmd.QuestionID) != "" {
			cmd.Kind = pluginapi.IngressKindReply
		} else if chatType == "private" {
			cmd.Kind = pluginapi.IngressKindPrompt
		} else {
			return pluginapi.IngressCommand{}, false
		}
	case "command":
		cmd.Kind, cmd.Action = pluginapi.IngressKindCommand, strings.ToLower(strings.TrimSpace(ev.Command))
	case "decision_callback":
		action := strings.ToLower(strings.TrimSpace(ev.Action))
		if action == pluginapi.IngressDecisionReturn && ev.AwaitingReason && b.policy.AllowRemoteDecisions && len(b.policy.AllowedUsers) == 1 && chatType == "private" {
			cmd.Kind, cmd.Action = pluginapi.IngressKindCommand, telegramAwaitReturnCmd
		} else {
			cmd.Kind, cmd.Action = pluginapi.IngressKindDecision, action
		}
	case "return_reason":
		cmd.Kind, cmd.Action = pluginapi.IngressKindDecision, pluginapi.IngressDecisionReturn
	default:
		return pluginapi.IngressCommand{}, false
	}
	return cmd, true
}

func captureTelegramReply(ctx context.Context, fallback string, fn func() (string, error)) error {
	reply, err := fn()
	if err == nil {
		setTelegramReplyState(ctx, cmp.Or(strings.TrimSpace(reply), fallback), "", false)
	}
	return err
}
func buildTelegramNotifySendPayload(ev pluginapi.NotifyEvent) telegramFlatNotify {
	rev, _ := strconv.ParseInt(strings.TrimSpace(ev.Attributes["rev"]), 10, 64)
	flat := telegramFlatNotify{EventType: string(ev.Kind), TaskKey: strings.TrimSpace(ev.TaskKey), GateLevel: strings.TrimSpace(ev.Attributes["gate_level"]), DeepLinkURI: strings.TrimSpace(ev.DeepLink), ReviewID: strings.TrimSpace(ev.Attributes["review_id"]), LetterID: strings.TrimSpace(ev.Attributes["letter_id"]), Rev: max(rev, 0), QuestionID: strings.TrimSpace(ev.Attributes["question_id"]), ChatType: strings.TrimSpace(ev.Attributes["chat_type"])}
	if ev.RedactionMode != pluginapi.NotifyRedactionMetadataOnly {
		flat.Title, flat.Summary = ev.Title, ev.Summary
	}
	return flat
}
func attachQuestionOptionsAttrs(attrs map[string]string, rawOptions []string, recommended int) {
	if attrs == nil {
		return
	}
	opts, rec := chatSanitizeQuestionOptions(rawOptions, recommended)
	for i, opt := range opts {
		attrs[fmt.Sprintf("option_%d", i+1)] = opt
	}
	if rec > 0 {
		attrs["recommended_idx"] = strconv.Itoa(rec)
	}
}
func chunkTelegramText(text string, limit int) []string { return chatChunkText(text, limit) }
func sanitizeSingleLineText(s string, maxRunes int) string {
	return chatSanitizeSingleLine(s, maxRunes)
}
func questionCallbackDecisionKey(ev TelegramInboundEvent) string {
	if qid, _, ok := chatParseQuestionAction(cmp.Or(ev.Action, ev.Text)); ok {
		return chatActionPrefixQuestion + qid
	}
	return ""
}
func extractQuestionCallbackTarget(ev TelegramInboundEvent, _ pluginapi.IngressCommand) (string, int, error) {
	if qid, idx, ok := chatParseQuestionAction(cmp.Or(ev.Action, ev.Text)); ok {
		return qid, idx, nil
	}
	return "", 0, errors.New("telegram bridge: invalid question option callback payload")
}
func (b *TelegramBridge) resolveQuestionOptionAnswer(_ context.Context, _ string, _ int, _ string) (string, error) {
	return "", errors.New("telegram bridge: legacy question callbacks removed")
}

// SetTelegramClientFactory overrides live Telegram plugin RPC wiring (used by tests).
func (rt *Runtime) SetTelegramClientFactory(factory TelegramClientFactory) {
	if rt != nil {
		rt.mu.Lock()
		rt.tgClientFactory = factory
		rt.mu.Unlock()
		rt.reconcileTelegramBridge()
	}
}
func (rt *Runtime) TelegramBridge() *TelegramBridge {
	if rt == nil {
		return nil
	}
	rt.tgMu.Lock()
	defer rt.tgMu.Unlock()
	return rt.tgBridge
}
func (rt *Runtime) stopTelegramBridge(ctx context.Context) error {
	rt.tgMu.Lock()
	defer rt.tgMu.Unlock()
	bridge, cleanup := rt.tgBridge, rt.tgCleanup
	rt.tgBridge, rt.tgCleanup = nil, nil
	var err error
	if bridge != nil {
		err = bridge.Stop(ctx)
	}
	if cleanup != nil {
		err = cmp.Or(err, cleanup(ctx))
	}
	return err
}
func (rt *Runtime) reconcileTelegramBridge() {
	if rt == nil {
		return
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = rt.stopTelegramBridge(stopCtx)
	cancel()
	rt.tgMu.Lock()
	defer rt.tgMu.Unlock()
	rt.mu.Lock()
	closed, actions, factory, disc, secretBox, projectID, scratchRoot, pollInt, maxBack := rt.closed, rt.tgActions, rt.tgClientFactory, rt.discovered[DefaultTelegramPluginID], rt.secretBox, rt.projectID, rt.scratchRoot, rt.tgPollInterval, rt.tgMaxBackoff
	rawCfg, botSecret := map[string]any(nil), persistedPluginSecret{}
	if cur := rt.state[DefaultTelegramPluginID]; cur != nil {
		rawCfg, botSecret = maps.Clone(cur.Config), cur.Secrets["bot_token"]
	}
	rt.mu.Unlock()
	st, ok := plugins.PluginStatus{}, false
	if !closed && actions != nil && rt.reg != nil {
		st, ok = rt.reg.Get(DefaultTelegramPluginID)
	}
	secList, secErr := rt.reg.ListSecretStatus(DefaultTelegramPluginID)
	cfg, cfgOK := buildTelegramBridgeConfig(rawCfg, pollInt, maxBack)
	if !ok || !st.Enabled || secErr != nil || !cfgOK || !slices.ContainsFunc(secList, func(s plugins.SecretStatus) bool { return s.Key == "bot_token" && s.Configured }) {
		return
	}
	cfg.StateStore = resolveTelegramStateStore(actions, projectID, cfg.PluginID)
	client, cleanup, err := rt.makeTelegramClient(factory, disc, st, rawCfg, cfg, secretBox, projectID, scratchRoot, botSecret)
	bridge, bErr := (*TelegramBridge)(nil), error(nil)
	if err == nil && client != nil {
		bridge, bErr = NewTelegramBridge(client, actions, cfg)
	}
	rt.mu.Lock()
	isClosed := rt.closed
	rt.mu.Unlock()
	if err != nil || bErr != nil || bridge == nil || isClosed {
		if cleanup != nil {
			_ = cleanup(context.Background())
		}
		return
	}
	bridge.Start(context.Background())
	rt.tgBridge, rt.tgCleanup = bridge, cleanup
}
func (rt *Runtime) makeTelegramClient(factory TelegramClientFactory, disc plugins.DiscoveredPlugin, st plugins.PluginStatus, rawCfg map[string]any, cfg TelegramBridgeConfig, secretBox *plugins.SecretBox, projectID, scratchRoot string, botSecret persistedPluginSecret) (TelegramPluginClient, func(context.Context) error, error) {
	if factory != nil {
		return factory(rt.reg, cfg)
	}
	if !disc.Executable || disc.BinaryPath == "" || st.BinarySHA256 == "" {
		return nil, nil, nil
	}
	rpc := &liveChatRPC{pluginID: DefaultTelegramPluginID, disc: disc, expectedSHA: st.BinarySHA256, scratchRoot: scratchRoot, config: filterNonSecretConfig(rawCfg, disc.Manifest), openSecrets: func() (map[string]string, error) {
		if secretBox == nil || (botSecret.KeyID == "" && len(botSecret.Ciphertext) == 0) {
			return nil, plugins.ErrSecretBoxUnavailable
		}
		plain, sErr := secretBox.OpenSecret(projectID, DefaultTelegramPluginID, "bot_token", security.EncryptedSecret{KeyID: botSecret.KeyID, Nonce: botSecret.Nonce, Ciphertext: botSecret.Ciphertext})
		return map[string]string{"bot_token": plain}, sErr
	}}
	return NewRegistryTelegramClient(rt.reg, rpc), rpc.Close, nil
}
func buildTelegramBridgeConfig(cfg map[string]any, pollInterval, maxBackoff time.Duration) (TelegramBridgeConfig, bool) {
	chatID, users := chatConfigString(cfg, "chat_id"), chatConfigStringSet(cfg, "allowed_user_ids")
	if chatID == "" || len(users) == 0 {
		return TelegramBridgeConfig{}, false
	}
	allowDecisions, _ := cfg["allow_remote_decisions"].(bool)
	redaction := cmp.Or(pluginapi.NotifyRedactionMode(chatConfigString(cfg, "redaction_mode")), pluginapi.NotifyRedactionSummary)
	pollTimeout := 25
	if v, ok := cfg["poll_timeout_seconds"].(float64); ok {
		pollTimeout = int(v)
	}
	return TelegramBridgeConfig{PluginID: DefaultTelegramPluginID, PollInterval: pollInterval, MaxBackoff: maxBackoff, PollTimeoutSec: pollTimeout, Policy: plugins.IngressPolicy{AllowedUsers: users, AllowedChannelID: chatID, AllowRemoteDecisions: allowDecisions, RequirePrivateChatForDecisions: true}, RedactionMode: redaction, NotifyBudget: coordinator.BudgetConfig{DedupeCooldown: defaultTelegramNotifyCooldown}}, true
}
