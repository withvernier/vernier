package desk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

// DefaultTelegramPluginID is the canonical manifest ID of vrn-plugin-telegram.
const (
	DefaultTelegramPluginID = "vrn-plugin-telegram"
	telegramMethodPollOnce  = "telegram/poll_once"
	telegramMethodReply     = "telegram/reply"
	telegramAwaitReturnCmd  = "await_return_reason"
	maxTelegramReplyRunes   = 3500
)

type (
	// TelegramPollOnceParams and TelegramPollOnceResult mirror vrn-plugin-telegram's telegram/poll_once RPC.
	TelegramPollOnceParams struct {
		Offset         int64 `json:"offset,omitempty"`
		TimeoutSeconds *int  `json:"timeout_seconds,omitempty"`
	}
	TelegramPollOnceResult struct {
		Events     []TelegramInboundEvent `json:"events"`
		NextOffset int64                  `json:"next_offset"`
	}
	// TelegramInboundEvent mirrors an inbound event returned by telegram/poll_once.
	TelegramInboundEvent struct {
		Kind           string `json:"kind"`
		UpdateID       int64  `json:"update_id"`
		MessageID      int64  `json:"message_id,omitempty"`
		UserID         string `json:"user_id"`
		ChatID         string `json:"chat_id"`
		ChatType       string `json:"chat_type,omitempty"`
		TaskKey        string `json:"task_key,omitempty"`
		QuestionID     string `json:"question_id,omitempty"`
		ReviewID       string `json:"review_id,omitempty"`
		Rev            int64  `json:"rev,omitempty"`
		Action         string `json:"action,omitempty"`
		Command        string `json:"command,omitempty"`
		Text           string `json:"text,omitempty"`
		AwaitingReason bool   `json:"awaiting_reason,omitempty"`
	}
	// TelegramReplyParams and TelegramReplyResult mirror vrn-plugin-telegram's telegram/reply RPC.
	TelegramReplyParams struct {
		Text                  string `json:"text"`
		ReplyToMessageID      int64  `json:"reply_to_message_id,omitempty"`
		TaskKey               string `json:"task_key,omitempty"`
		QuestionID            string `json:"question_id,omitempty"`
		ReviewID              string `json:"review_id,omitempty"`
		Rev                   int64  `json:"rev,omitempty"`
		DisableWebPagePreview bool   `json:"disable_web_page_preview,omitempty"`
	}
	TelegramReplyResult struct {
		MessageID  int64  `json:"message_id"`
		ExternalID string `json:"external_id"`
	}
	// TelegramBridgeConfig configures TelegramBridge polling, IngressGate policy, and NotifyDispatcher.
	TelegramBridgeConfig struct {
		PluginID                 string
		PollInterval, MaxBackoff time.Duration
		PollTimeoutSec, MaxDedup int
		Policy                   plugins.IngressPolicy
		RedactionMode            pluginapi.NotifyRedactionMode
		NotifyBudget             coordinator.BudgetConfig
		Now                      func() time.Time
	}
	// TelegramPluginClient is the narrow RPC boundary to vrn-plugin-telegram.
	TelegramPluginClient interface {
		PollOnce(ctx context.Context, pluginID string, params TelegramPollOnceParams) (TelegramPollOnceResult, error)
		Reply(ctx context.Context, pluginID string, params TelegramReplyParams) (TelegramReplyResult, error)
		SendNotification(ctx context.Context, pluginID string, params pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error)
	}
	// TelegramRPCInvoker represents a JSON-RPC 2.0 plugin caller (e.g. *plugins.Daemon or *plugins.Client).
	TelegramRPCInvoker interface {
		Call(ctx context.Context, method string, params any, out any) error
	}
	// TelegramDeskActions is the narrow host boundary for Desk actions triggered via Telegram.
	TelegramDeskActions interface {
		SendCoordinatorPrompt(ctx context.Context, text string) (reply string, err error)
		AnswerQuestion(ctx context.Context, taskKey, questionID, text string) (reply string, err error)
		GetShiftStatus(ctx context.Context) (summary string, err error)
		StopTaskRun(ctx context.Context, taskKey string) (reply string, err error)
		DecideReview(ctx context.Context, reviewID, rev int64, action, reason string) (reply string, err error)
	}
	telegramPluginNotifyResp struct {
		Status     string `json:"status"`
		ExternalID string `json:"external_id,omitempty"`
		Error      string `json:"error,omitempty"`
	}
	telegramReplyCtxKey    struct{}
	notifySenderFunc       func(context.Context, pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error)
	registryTelegramClient struct {
		reg *plugins.Registry
		rpc TelegramRPCInvoker
	}
	appTelegramActions struct{ app *App }
)

func (f notifySenderFunc) SendNotification(ctx context.Context, p pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	return f(ctx, p)
}

// NewRegistryTelegramClient adapts *plugins.Registry and a JSON-RPC invoker to TelegramPluginClient.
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
	if c != nil && c.reg != nil {
		return c.reg.SendNotification(ctx, params)
	}
	if err := cmp.Or(params.Validate(), plugins.CheckOutboundNotifySafe(ctx, params)); err != nil {
		return pluginapi.NotifySendResult{}, err
	}
	ev := params.Event
	rev, _ := strconv.ParseInt(strings.TrimSpace(ev.Attributes["rev"]), 10, 64)
	payload := map[string]any{
		"event_type": string(ev.Kind), "task_key": ev.TaskKey, "gate_level": ev.Attributes["gate_level"],
		"title": ev.Title, "summary": ev.Summary, "deep_link_uri": ev.DeepLink,
		"review_id": ev.Attributes["review_id"], "rev": max(rev, 0),
		"question_id": ev.Attributes["question_id"], "chat_type": ev.Attributes["chat_type"],
	}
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

// TelegramBridge supervises Long Polling against vrn-plugin-telegram, enforces plugins.IngressGate
// on all inbound traffic, and routes outbound notifications through plugins.NotifyDispatcher.
type TelegramBridge struct {
	pluginID                 string
	client                   TelegramPluginClient
	actions                  TelegramDeskActions
	policy                   plugins.IngressPolicy
	gate                     *plugins.IngressGate
	dispatcher               *plugins.NotifyDispatcher
	pollInterval, maxBackoff time.Duration
	pollTimeoutSec           int
	mu                       sync.Mutex
	offset                   int64
	running                  bool
	lifeCancel               context.CancelFunc
	done                     chan struct{}
}

// NewTelegramBridge constructs a fail-closed TelegramBridge with IngressGate and NotifyDispatcher.
func NewTelegramBridge(client TelegramPluginClient, actions TelegramDeskActions, cfg TelegramBridgeConfig) (*TelegramBridge, error) {
	if client == nil || actions == nil {
		return nil, errors.New("telegram bridge: client and actions are required")
	}
	pluginID, pollInterval := cmp.Or(strings.TrimSpace(cfg.PluginID), DefaultTelegramPluginID), cmp.Or(max(cfg.PollInterval, 0), 2*time.Second)
	sendFn := notifySenderFunc(func(ctx context.Context, p pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
		return client.SendNotification(ctx, pluginID, p)
	})
	dispatcher, err := plugins.NewNotifyDispatcher(plugins.NotifyDispatcherConfig{Sender: sendFn, BudgetConfig: cfg.NotifyBudget, RedactionMode: cfg.RedactionMode, Now: cfg.Now})
	if err != nil {
		return nil, err
	}
	b := &TelegramBridge{
		pluginID: pluginID, client: client, actions: actions, policy: cloneIngressPolicy(cfg.Policy), dispatcher: dispatcher, pollInterval: pollInterval,
		pollTimeoutSec: min(cmp.Or(max(cfg.PollTimeoutSec, 0), 25), 50), maxBackoff: max(cmp.Or(max(cfg.MaxBackoff, 0), 30*time.Second), pollInterval),
	}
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

// PollOnce polls vrn-plugin-telegram once with a monotonic offset and routes every event through IngressGate.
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
		if ev.UpdateID > 0 {
			high = max(high, ev.UpdateID+1)
		}
	}
	if high > 0 {
		b.mu.Lock()
		b.offset = max(b.offset, high)
		b.mu.Unlock()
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

// Start launches the supervised background Long Polling goroutine idempotently.
func (b *TelegramBridge) Start(ctx context.Context) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.running {
		return
	}
	lifeCtx, cancel := context.WithCancel(cmp.Or(ctx, context.Background()))
	done := make(chan struct{})
	b.running, b.lifeCancel, b.done = true, cancel, done
	go b.pollLoop(lifeCtx, done)
}

// Stop cancels the background polling loop and waits for the goroutine to exit cleanly.
func (b *TelegramBridge) Stop(ctx context.Context) error {
	b.mu.Lock()
	cancel, done, running := b.lifeCancel, b.done, b.running
	b.running, b.lifeCancel, b.done = false, nil, nil
	b.mu.Unlock()
	if !running {
		return nil
	}
	cancel()
	if ctx != nil && ctx.Done() != nil {
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			<-done
			return ctx.Err()
		}
	}
	<-done
	return nil
}

// Notify delegates outbound delivery to plugins.NotifyDispatcher (2D IFC private hard-drop, budget, redaction).
func (b *TelegramBridge) Notify(ctx context.Context, ev pluginapi.NotifyEvent, confidentiality string) error {
	c := strings.TrimSpace(confidentiality)
	_, err := b.dispatcher.Dispatch(ctx, plugins.NotifyEnvelope{Event: ev, Visibility: plugins.NotifyVisibility(c), Private: strings.EqualFold(c, string(plugins.NotifyVisibilityPrivate))})
	return err
}

// NotifyStats returns non-private outbound notification counters from NotifyDispatcher.
func (b *TelegramBridge) NotifyStats() plugins.NotifyDispatcherStats { return b.dispatcher.Stats() }

func (b *TelegramBridge) pollLoop(ctx context.Context, done chan struct{}) {
	defer close(done)
	backoff := b.pollInterval
	for ctx.Err() == nil {
		wait := b.pollInterval
		if _, err := b.PollOnce(ctx); ctx.Err() != nil {
			return
		} else if err != nil {
			wait, backoff = backoff, min(backoff*2, b.maxBackoff)
		} else {
			backoff = b.pollInterval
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
	cmd, ok := b.translateInboundEvent(ev)
	if !ok {
		return false
	}
	var replyText string
	if err := b.gate.Handle(context.WithValue(ctx, telegramReplyCtxKey{}, &replyText), cmd); err != nil {
		return false
	}
	text := strings.TrimSpace(replyText)
	if runes := []rune(text); len(runes) > maxTelegramReplyRunes {
		text = strings.TrimSpace(string(runes[:maxTelegramReplyRunes]))
	}
	if text != "" && plugins.CheckOutboundCommentSafe(text) == nil {
		_, _ = b.client.Reply(ctx, b.pluginID, TelegramReplyParams{
			Text: text, ReplyToMessageID: ev.MessageID, TaskKey: strings.TrimSpace(ev.TaskKey),
			QuestionID: strings.TrimSpace(ev.QuestionID), ReviewID: strings.TrimSpace(ev.ReviewID),
			Rev: ev.Rev, DisableWebPagePreview: true,
		})
	}
	return true
}

func (b *TelegramBridge) translateInboundEvent(ev TelegramInboundEvent) (pluginapi.IngressCommand, bool) {
	chatType := strings.ToLower(strings.TrimSpace(ev.ChatType))
	if chatType == "" {
		chatType = map[bool]string{true: "group", false: "private"}[strings.HasPrefix(strings.TrimSpace(ev.ChatID), "-")]
	}
	updateID := ""
	if ev.UpdateID > 0 {
		updateID = strconv.FormatInt(ev.UpdateID, 10)
	}
	cmd := pluginapi.IngressCommand{
		SourcePlugin: b.pluginID, UpdateID: updateID, ExternalUserID: strings.TrimSpace(ev.UserID),
		ChannelID: strings.TrimSpace(ev.ChatID), ChatType: chatType, TaskKey: strings.TrimSpace(ev.TaskKey),
		QuestionID: strings.TrimSpace(ev.QuestionID), Text: ev.Text, Rev: ev.Rev,
	}
	if rid, err := strconv.ParseInt(strings.TrimSpace(ev.ReviewID), 10, 64); err == nil && rid > 0 {
		cmd.ReviewID = rid
	}
	switch strings.TrimSpace(ev.Kind) {
	case "task_prompt", "coordinator_chat":
		cmd.Kind = pluginapi.IngressKindPrompt
	case "reply":
		cmd.Kind = pluginapi.IngressKindReply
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

func (b *TelegramBridge) handleCommand(ctx context.Context, cmd pluginapi.IngressCommand) error {
	switch cmd.Action {
	case "status":
		return captureTelegramReply(ctx, "Смена активна, блокировок нет.", func() (string, error) { return b.actions.GetShiftStatus(ctx) })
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
	default:
		return fmt.Errorf("telegram bridge: unsupported command %q", cmd.Action)
	}
}
func captureTelegramReply(ctx context.Context, fallback string, fn func() (string, error)) error {
	reply, err := fn()
	if err == nil {
		if dst, ok := ctx.Value(telegramReplyCtxKey{}).(*string); ok && dst != nil {
			*dst = cmp.Or(strings.TrimSpace(reply), fallback)
		}
	}
	return err
}

// NewAppTelegramActions binds TelegramDeskActions to a live *App instance.
func NewAppTelegramActions(a *App) TelegramDeskActions { return &appTelegramActions{app: a} }
func (a *appTelegramActions) requireDB() (*dbgen.Queries, error) {
	if a == nil || a.app == nil || a.app.db == nil {
		return nil, errors.New("telegram bridge: desk app database unavailable")
	}
	return dbgen.New(a.app.db), nil
}

func (a *appTelegramActions) SendCoordinatorPrompt(ctx context.Context, text string) (string, error) {
	if _, err := a.requireDB(); err != nil || strings.TrimSpace(text) == "" {
		return "", cmp.Or(err, errors.New("telegram bridge: prompt text is empty"))
	}
	resp, err := a.app.coordination().ChiefEngine().Wake(telegramOperatorCtx(ctx), coordination.CoordinatorChiefWakeRequest{Instruction: strings.TrimSpace(text), IncludeIntake: true, Force: true})
	if err != nil {
		return "", err
	}
	if s := strings.TrimSpace(resp.Turn.TurnSummary); s != "" {
		return s, nil
	}
	if len(resp.Cards) > 0 {
		return fmt.Sprintf("Координатор обработал запрос (карточек: %d).", len(resp.Cards)), nil
	}
	return "Сообщение передано Координатору.", nil
}

func (a *appTelegramActions) AnswerQuestion(ctx context.Context, taskKey, questionID, text string) (string, error) {
	q, err := a.requireDB()
	letterID, pErr := strconv.ParseInt(strings.TrimSpace(questionID), 10, 64)
	if err := cmp.Or(err, pErr); err != nil || letterID <= 0 {
		return "", cmp.Or(err, errors.New("telegram bridge: invalid question_id"))
	}
	rev, err := q.GetDeskRev(ctx)
	if err == nil {
		_, err = applyChange(a.app, telegramOperatorCtx(ctx), Command{Action: "answer", Task: strings.TrimSpace(taskKey), ID: letterID, Answer: strings.TrimSpace(text), Rev: rev})
	}
	return fmt.Sprintf("Ответ на вопрос #%d записан.", letterID), err
}

// GetShiftStatus builds a strictly 2D-IFC-safe shift summary containing only public operational counters.
func (a *appTelegramActions) GetShiftStatus(ctx context.Context) (string, error) {
	q, err := a.requireDB()
	if err != nil {
		return "", err
	}
	rev, rErr := q.GetDeskRev(ctx)
	runs, aErr := q.DayListActiveRuns(ctx)
	reqs, qErr := q.DayListLifecycleRequests(ctx)
	blockers, bErr := q.DayListCriticalPriorities(ctx)
	if err := cmp.Or(rErr, aErr, qErr, bErr); err != nil {
		return "", err
	}
	pending := 0
	for _, r := range reqs {
		if strings.TrimSpace(r.Verdict) == "" {
			pending++
		}
	}
	lines := []string{fmt.Sprintf("Смена Vernier (rev %d)\nАктивных запусков: %d\nОжидают решения: %d\nКритических блокеров: %d", rev, len(runs), pending, len(blockers))}
	for i := 0; i < min(len(runs), 5); i++ {
		lines = append(lines, fmt.Sprintf("- VRN-%d %s (run #%d)", runs[i].Number, runs[i].Part, runs[i].ID))
	}
	return strings.Join(lines, "\n"), nil
}
func (a *appTelegramActions) StopTaskRun(ctx context.Context, taskKey string) (string, error) {
	q, err := a.requireDB()
	if err != nil {
		return "", err
	}
	svc := runners(a.app)
	taskID, key, err := svc.ResolveRunnerTask(ctx, strings.TrimSpace(taskKey))
	if err != nil {
		return "", err
	}
	runs, err := q.HandoffListActiveRunsByTask(ctx, taskID)
	if err != nil || len(runs) == 0 {
		return fmt.Sprintf("Нет активных запусков для %s.", key), err
	}
	for _, run := range runs {
		rev, rErr := q.GetDeskRev(ctx)
		if rErr != nil {
			return "", rErr
		}
		if _, err := applyChange(a.app, telegramOperatorCtx(ctx), Command{Action: "stop", Task: taskID, Run: run.ID, Holder: run.Holder, Rev: rev}); err != nil {
			return "", err
		}
		svc.StopRunnerWorkRunBestEffort(taskID, run.ID, run.Holder)
	}
	return fmt.Sprintf("Остановлено запусков для %s: %d.", key, len(runs)), nil
}
func (a *appTelegramActions) DecideReview(ctx context.Context, reviewID, rev int64, action, reason string) (string, error) {
	act := strings.ToLower(strings.TrimSpace(action))
	if _, err := a.requireDB(); err != nil || reviewID <= 0 || rev <= 0 || (act != pluginapi.IngressDecisionApprove && act != pluginapi.IngressDecisionReturn) {
		return "", cmp.Or(err, errors.New("telegram bridge: invalid decision parameters"))
	}
	_, err := applyChange(a.app, telegramOperatorCtx(ctx), Command{Action: act, ID: reviewID, Rev: rev, Body: strings.TrimSpace(reason), Sender: "human_direct"})
	return fmt.Sprintf("Решение %s для review #%d применено (origin=human_direct).", act, reviewID), err
}
func telegramOperatorCtx(ctx context.Context) context.Context {
	return deskkit.WithPrincipal(cmp.Or(ctx, context.Background()), deskkit.Principal{Role: deskkit.RoleOperator, ID: "operator:telegram"})
}
func cloneIngressPolicy(p plugins.IngressPolicy) plugins.IngressPolicy {
	users := make(map[string]bool, len(p.AllowedUsers))
	for u, ok := range p.AllowedUsers {
		if ok && strings.TrimSpace(u) != "" {
			users[strings.TrimSpace(u)] = true
		}
	}
	return plugins.IngressPolicy{AllowedUsers: users, AllowedChannelID: strings.TrimSpace(p.AllowedChannelID), AllowRemoteDecisions: p.AllowRemoteDecisions, RequirePrivateChatForDecisions: true}
}
