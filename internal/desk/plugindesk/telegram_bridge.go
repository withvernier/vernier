package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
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
	TelegramClientFactory    func(reg *plugins.Registry, cfg TelegramBridgeConfig) (TelegramPluginClient, func(context.Context) error, error)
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
	liveTelegramRPC struct {
		mu                       sync.Mutex
		disc                     plugins.DiscoveredPlugin
		expectedSHA, scratchRoot string
		config                   map[string]any
		openSecret               func() (map[string]string, error)
		client                   *plugins.Client
		scratchDir               string
		closed                   bool
	}
	// TelegramBridge supervises Long Polling against vrn-plugin-telegram with IngressGate and NotifyDispatcher.
	TelegramBridge struct {
		pluginID                          string
		client                            TelegramPluginClient
		actions                           TelegramDeskActions
		policy                            plugins.IngressPolicy
		redactionMode                     pluginapi.NotifyRedactionMode
		now                               func() time.Time
		gate                              *plugins.IngressGate
		dispatcher                        *plugins.NotifyDispatcher
		pollInterval, maxBackoff          time.Duration
		pollTimeoutSec                    int
		mu                                sync.Mutex
		offset                            int64
		running, developerMode, devLoaded bool
		lifeCtx                           context.Context
		lifeCancel                        context.CancelFunc
		done                              chan struct{}
		promptWG                          sync.WaitGroup
		promptSem                         chan struct{}
		questionOpts                      *questionOptionsCache
		stateWire                         *telegramStateWire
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
	b := &TelegramBridge{pluginID: pluginID, client: client, actions: actions, policy: cloneIngressPolicy(cfg.Policy), redactionMode: cmp.Or(cfg.RedactionMode, pluginapi.NotifyRedactionSummary), now: nowFn, pollInterval: pollInterval, pollTimeoutSec: min(cmp.Or(max(cfg.PollTimeoutSec, 0), 25), 50), maxBackoff: max(cmp.Or(max(cfg.MaxBackoff, 0), 30*time.Second), pollInterval), promptSem: make(chan struct{}, 1), questionOpts: newQuestionOptionsCache(maxQuestionOptionsCache)}
	var err error
	if b.dispatcher, err = plugins.NewNotifyDispatcher(plugins.NotifyDispatcherConfig{Sender: notifySenderFunc(b.sendNotificationTracked), BudgetConfig: cfg.NotifyBudget, RedactionMode: cfg.RedactionMode, Now: cfg.Now}); err != nil {
		return nil, err
	}
	b.initStateAndDeveloperMode(cfg.StateStore)
	b.gate = plugins.NewIngressGate(b.policy, plugins.IngressHandler{
		OnPrompt: b.handlePrompt,
		OnReply: func(ctx context.Context, cmd pluginapi.IngressCommand) error {
			return captureTelegramReply(ctx, "Ответ записан.", func() (string, error) { return b.actions.AnswerQuestion(ctx, cmd.TaskKey, cmd.QuestionID, cmd.Text) })
		},
		OnCommand: func(ctx context.Context, cmd pluginapi.IngressCommand) error {
			if cmd.Action == telegramProposalCmd {
				return captureTelegramReply(ctx, "", func() (string, error) { return b.handleDecideProposalCommand(ctx, cmd) })
			}
			return b.handleCommand(ctx, cmd)
		},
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
	b.ensureStateAndDeveloperModeLoaded(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.running {
		lifeCtx, cancel := context.WithCancel(cmp.Or(ctx, context.Background()))
		b.running, b.lifeCtx, b.lifeCancel, b.done = true, lifeCtx, cancel, make(chan struct{})
		b.startStateWorker()
		b.startReloadNotificationCheck(lifeCtx)
		go b.pollLoop(lifeCtx, b.done)
	}
}
func (b *TelegramBridge) Stop(ctx context.Context) error {
	b.mu.Lock()
	cancel, done, running := b.lifeCancel, b.done, b.running
	b.running, b.lifeCtx, b.lifeCancel, b.done = false, nil, nil, nil
	b.mu.Unlock()
	if !running {
		b.promptWG.Wait()
		return nil
	}
	cancel()
	waitAll := func() { <-done; b.promptWG.Wait(); b.flushStateWorker() }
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
	private := strings.EqualFold(c, string(plugins.NotifyVisibilityPrivate))
	if !private {
		b.cacheQuestionOptionsFromEvent(ev)
	}
	_, err := b.dispatcher.Dispatch(ctx, plugins.NotifyEnvelope{Event: b.prepareNotifyEventForTelegram(ev, c), Visibility: plugins.NotifyVisibility(c), Private: private})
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
		} else {
			backoff = b.pollInterval
			if n > 0 {
				continue
			}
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
	reply, replyMarkup := telegramReplyState{}, telegramReplyMarkupState{}
	reqCtx := context.WithValue(context.WithValue(context.WithValue(ctx, telegramReplyCtxKey{}, &reply), telegramReplyMarkupCtxKey{}, &replyMarkup), telegramEventCtxKey{}, ev)
	if err := b.handleWithStateDedup(reqCtx, ev, cmd); err != nil {
		b.ackCallbackResult(ctx, ev, errors.Is(err, plugins.ErrIngressReplay), err)
		b.handleGateError(ctx, ev, cmd, err)
		return false
	}
	b.ackCallbackResult(ctx, ev, true, nil)
	if text := strings.TrimSpace(reply.text); text != "" {
		parseMode := reply.parseMode
		if cmd.Kind == pluginapi.IngressKindPrompt && parseMode == "" && !reply.awaitingReturnReason && !strings.HasPrefix(text, "⏳") {
			text, parseMode = RenderMarkdownToTelegramHTML(text), telegramParseModeHTML
		}
		b.sendReplyTracked(ctx, ev, text, parseMode, reply.awaitingReturnReason, replyMarkup.markup)
	}
	return true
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
	case telegramQuestionCallbackKind:
		cmd.Kind, cmd.Action = pluginapi.IngressKindCommand, telegramAnswerQuestionCmd
	case "decision_callback":
		action := strings.ToLower(strings.TrimSpace(ev.Action))
		if isQuestionCallbackData(ev.Action) || isQuestionCallbackData(ev.Text) {
			cmd.Kind, cmd.Action = pluginapi.IngressKindCommand, telegramAnswerQuestionCmd
		} else if action == pluginapi.IngressDecisionReturn && ev.AwaitingReason && b.policy.AllowRemoteDecisions && len(b.policy.AllowedUsers) == 1 && chatType == "private" {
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
	rpc := &liveTelegramRPC{disc: disc, expectedSHA: st.BinarySHA256, scratchRoot: scratchRoot, config: filterNonSecretConfig(rawCfg, disc.Manifest), openSecret: func() (map[string]string, error) {
		if secretBox == nil || (botSecret.KeyID == "" && len(botSecret.Ciphertext) == 0) {
			return nil, plugins.ErrSecretBoxUnavailable
		}
		plain, sErr := secretBox.OpenSecret(projectID, DefaultTelegramPluginID, "bot_token", security.EncryptedSecret{KeyID: botSecret.KeyID, Nonce: botSecret.Nonce, Ciphertext: botSecret.Ciphertext})
		return map[string]string{"bot_token": plain}, sErr
	}}
	return NewRegistryTelegramClient(rt.reg, rpc), rpc.Close, nil
}
func buildTelegramBridgeConfig(cfg map[string]any, pollInterval, maxBackoff time.Duration) (TelegramBridgeConfig, bool) {
	chatID, users := strings.TrimSpace(fmt.Sprint(cmp.Or(cfg["chat_id"], any("")))), map[string]bool{}
	rawList, _ := cfg["allowed_user_ids"].([]any)
	for _, u := range rawList {
		if s, ok := u.(string); ok && strings.TrimSpace(s) != "" {
			users[strings.TrimSpace(s)] = true
		}
	}
	if strList, ok := cfg["allowed_user_ids"].([]string); ok {
		for _, u := range strList {
			if s := strings.TrimSpace(u); s != "" {
				users[s] = true
			}
		}
	}
	if chatID == "" || len(users) == 0 {
		return TelegramBridgeConfig{}, false
	}
	allowDecisions, _ := cfg["allow_remote_decisions"].(bool)
	redaction := cmp.Or(pluginapi.NotifyRedactionMode(strings.TrimSpace(fmt.Sprint(cmp.Or(cfg["redaction_mode"], any(""))))), pluginapi.NotifyRedactionSummary)
	pollTimeout := 25
	if v, ok := cfg["poll_timeout_seconds"].(float64); ok {
		pollTimeout = int(v)
	}
	return TelegramBridgeConfig{PluginID: DefaultTelegramPluginID, PollInterval: pollInterval, MaxBackoff: maxBackoff, PollTimeoutSec: pollTimeout, Policy: plugins.IngressPolicy{AllowedUsers: users, AllowedChannelID: chatID, AllowRemoteDecisions: allowDecisions, RequirePrivateChatForDecisions: true}, RedactionMode: redaction, NotifyBudget: coordinator.BudgetConfig{DedupeCooldown: defaultTelegramNotifyCooldown}}, true
}
func (r *liveTelegramRPC) Call(ctx context.Context, method string, params, out any) error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return plugins.ErrTransportClosed
	}
	if r.client != nil {
		select {
		case <-r.client.Done():
			r.resetLocked()
		default:
		}
	}
	client, err := r.client, error(nil)
	if client == nil {
		client, err = r.spawnLocked(ctx)
	}
	r.mu.Unlock()
	if err != nil {
		return err
	}
	if err = client.Call(ctx, method, params, out); err != nil && (errors.Is(err, plugins.ErrTransportClosed) || errors.Is(err, plugins.ErrProtocol)) {
		r.mu.Lock()
		if r.client == client {
			r.resetLocked()
		}
		r.mu.Unlock()
	}
	return err
}
func (r *liveTelegramRPC) spawnLocked(ctx context.Context) (*plugins.Client, error) {
	secrets, err := r.openSecret()
	if err != nil {
		return nil, err
	}
	defer clear(secrets)
	if r.scratchRoot != "" {
		_ = os.MkdirAll(r.scratchRoot, 0o700)
	}
	scratchDir, err := os.MkdirTemp(r.scratchRoot, "tg-bridge-*")
	if err != nil {
		return nil, err
	}
	var sandbox *plugins.SandboxSpec
	if r.disc.Manifest != nil {
		sandbox = &plugins.SandboxSpec{PluginDir: filepath.Dir(r.disc.BinaryPath), ScratchDir: scratchDir, NetworkMode: map[bool]string{true: "allowlist", false: "none"}[len(r.disc.Manifest.Permissions.Network) > 0], AllowedHosts: slices.Clone(r.disc.Manifest.Permissions.Network)}
	}
	proc, err := plugins.SpawnProcess(context.Background(), plugins.SpawnConfig{PluginID: DefaultTelegramPluginID, BinaryPath: r.disc.BinaryPath, ScratchDir: scratchDir, ExpectedSHA256: r.expectedSHA, RequirePin: true, Sandbox: sandbox, Secrets: secrets})
	if err != nil {
		_ = os.RemoveAll(scratchDir)
		return nil, err
	}
	client := plugins.NewProcessClient(proc)
	initCtx, cancel := context.WithTimeout(cmp.Or(ctx, context.Background()), 15*time.Second)
	_, err = client.Initialize(initCtx, pluginapi.InitializeParams{ProtocolVersion: pluginapi.ProtocolVersion, PluginID: DefaultTelegramPluginID, Config: r.config, TempDir: scratchDir, HostInfo: &pluginapi.HostInfo{Name: "vernier", Version: "1"}})
	cancel()
	if err != nil {
		_ = client.Close()
		_ = os.RemoveAll(scratchDir)
		return nil, err
	}
	r.client, r.scratchDir = client, scratchDir
	return client, nil
}
func (r *liveTelegramRPC) resetLocked() {
	if r.client != nil {
		shutCtx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		_, _ = r.client.Shutdown(shutCtx)
		cancel()
		_ = r.client.Close()
		r.client = nil
	}
	if r.scratchDir != "" {
		_ = os.RemoveAll(r.scratchDir)
		r.scratchDir = ""
	}
}
func (r *liveTelegramRPC) Close(_ context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	r.resetLocked()
	return nil
}
