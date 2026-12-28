package plugindesk

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"vernier/internal/coordinator"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

const (
	// DefaultTelegramPluginID is the canonical manifest ID of vrn-plugin-telegram.
	DefaultTelegramPluginID                       = "vrn-plugin-telegram"
	telegramMethodPollOnce, telegramMethodReply   = "telegram/poll_once", "telegram/reply"
	telegramAwaitReturnCmd, telegramParseModeHTML = "await_return_reason", "HTML"
	maxTelegramReplyRunes, defaultTGNotifyCD      = 3500, 30 * time.Second
)

var (
	tgBoldAstRe, tgBoldUndRe    = regexp.MustCompile(`\*\*([^\n*]+?)\*\*`), regexp.MustCompile(`(^|[^\w_])__([^\s_\n](?:[^\n_]*[^\s_\n])?)__([^\w_]|$)`)
	tgStrikeRe, tgItalicRe      = regexp.MustCompile(`~~([^\n~]+?)~~`), regexp.MustCompile(`(^|[^\w*])\*([^\s*\n](?:[^\n*]*[^\s*\n])?)\*([^\w*]|$)`)
	tgLinkRe, tgInlineCodeRe    = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^\s)]+)\)`), regexp.MustCompile("`([^`\n]+)`")
	tgDunderRe, tgHTMLTokRe     = regexp.MustCompile(`^[A-Za-z0-9]+$`), regexp.MustCompile(`(?i)</?(?:b|strong|i|em|u|ins|s|strike|del|code|pre|a|blockquote|tg-spoiler)(?:\s[^>]*)?>|&[A-Za-z0-9#]{1,14};|\n|[^<&\n]{1,64}|.`)
	tgErrPrefixRe, tgErrNoRowRe = regexp.MustCompile(`(?i)^(?:telegram bridge|plugins):\s*`), regexp.MustCompile(`(?i)\bno rows in result set\b`)
	tgErrDupRe, tgErrDeadlRe    = regexp.MustCompile(`(?i)(?:plugins:\s*duplicate|\bduplicate\b.*(?:update|decision|ingress)|\bpersisted decision\b)`), regexp.MustCompile(`(?i)(?:context\s+)?deadline exceeded`)
	tgErrCancelRe, tgHeadingRe  = regexp.MustCompile(`(?i)\bcontext canceled\b`), regexp.MustCompile(`^[ \t]*#{1,6} +(.+)$`)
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
	TelegramReplyParams struct {
		Text                 string `json:"text"`
		ParseMode            string `json:"parse_mode,omitempty"`
		ReplyToMessageID     int64  `json:"reply_to_message_id,omitempty"`
		AwaitingReturnReason bool   `json:"awaiting_return_reason,omitempty"`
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
		SendCoordinatorPrompt(ctx context.Context, text string) (string, error)
		AnswerQuestion(ctx context.Context, taskKey, questionID, text string) (string, error)
		GetShiftStatus(ctx context.Context) (string, error)
		StopTaskRun(ctx context.Context, taskKey string) (string, error)
		DecideReview(ctx context.Context, reviewID, rev int64, action, reason string) (string, error)
	}
	TelegramClientFactory func(reg *plugins.Registry, cfg TelegramBridgeConfig) (TelegramPluginClient, func(context.Context) error, error)
	telegramFlatNotify    struct {
		EventType string `json:"event_type"`
		TaskKey   string `json:"task_key,omitempty"`
		GateLevel string `json:"gate_level,omitempty"`
		Title     string `json:"title,omitempty"`
		Summary   string `json:"summary,omitempty"`
		ReviewID  string `json:"review_id,omitempty"`
		Rev       int64  `json:"rev,omitempty"`
	}
	telegramPluginNotifyResp struct {
		Status     string `json:"status"`
		ExternalID string `json:"external_id,omitempty"`
		Error      string `json:"error,omitempty"`
	}
	registryTelegramClient struct {
		reg *plugins.Registry
		rpc TelegramRPCInvoker
	}
	telegramReplyCtxKey struct{}
	telegramReplyState  struct {
		text, parseMode string
		awaiting        bool
	}
	// TelegramBridge is the legacy Telegram bridge shim retained until R6 removal.
	TelegramBridge struct {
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
)

func NewRegistryTelegramClient(reg *plugins.Registry, rpc TelegramRPCInvoker) TelegramPluginClient {
	return &registryTelegramClient{reg: reg, rpc: rpc}
}
func (c *registryTelegramClient) callRPC(ctx context.Context, id, method string, params, out any) error {
	if c == nil || c.rpc == nil {
		return fmt.Errorf("telegram bridge: RPC invoker unavailable for %s", cmp.Or(strings.TrimSpace(id), DefaultTelegramPluginID))
	}
	return c.rpc.Call(ctx, method, params, out)
}
func (c *registryTelegramClient) PollOnce(ctx context.Context, id string, p TelegramPollOnceParams) (res TelegramPollOnceResult, err error) {
	return res, c.callRPC(ctx, id, telegramMethodPollOnce, p, &res)
}
func (c *registryTelegramClient) Reply(ctx context.Context, id string, p TelegramReplyParams) (res TelegramReplyResult, err error) {
	if err = plugins.CheckOutboundCommentSafe(p.Text); err != nil {
		return res, err
	}
	return res, c.callRPC(ctx, id, telegramMethodReply, p, &res)
}
func (c *registryTelegramClient) SendNotification(ctx context.Context, id string, p pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	if c == nil {
		return pluginapi.NotifySendResult{}, errors.New("telegram bridge: RPC invoker unavailable")
	} else if err := cmp.Or(p.Validate(), plugins.CheckOutboundNotifySafe(ctx, p)); err != nil {
		return pluginapi.NotifySendResult{}, err
	} else if c.rpc == nil && c.reg != nil {
		return c.reg.SendNotification(ctx, p)
	}
	var raw telegramPluginNotifyResp
	if err := c.callRPC(ctx, id, pluginapi.MethodNotifySend, buildTelegramNotifySendPayload(p.Event), &raw); err != nil {
		return pluginapi.NotifySendResult{}, err
	} else if raw.Status != "" && raw.Status != "delivered" {
		return pluginapi.NotifySendResult{}, fmt.Errorf("telegram bridge: notify/send %s: %s", raw.Status, strings.TrimSpace(raw.Error))
	}
	msgID, _ := plugins.SanitizeEgressText(raw.ExternalID)
	return pluginapi.NotifySendResult{Delivered: true, MessageID: msgID, Provider: cmp.Or(strings.TrimSpace(id), DefaultTelegramPluginID)}, nil
}

// NewTelegramBridge constructs a fail-closed TelegramBridge with IngressGate and NotifyDispatcher.
func NewTelegramBridge(client TelegramPluginClient, actions TelegramDeskActions, cfg TelegramBridgeConfig) (*TelegramBridge, error) {
	if client == nil || actions == nil {
		return nil, errors.New("telegram bridge: client and actions are required")
	}
	users := make(map[string]bool, len(cfg.Policy.AllowedUsers))
	for u, ok := range cfg.Policy.AllowedUsers {
		if u = strings.TrimSpace(u); ok && u != "" {
			users[u] = true
		}
	}
	pollInt := cmp.Or(max(cfg.PollInterval, 0), 2*time.Second)
	b := &TelegramBridge{
		pluginID: cmp.Or(strings.TrimSpace(cfg.PluginID), DefaultTelegramPluginID), client: client, actions: actions,
		policy:       plugins.IngressPolicy{AllowedUsers: users, AllowedChannelID: strings.TrimSpace(cfg.Policy.AllowedChannelID), AllowRemoteDecisions: cfg.Policy.AllowRemoteDecisions, RequirePrivateChatForDecisions: true},
		pollInterval: pollInt, pollTimeoutSec: min(cmp.Or(max(cfg.PollTimeoutSec, 0), 25), 50), maxBackoff: max(cmp.Or(max(cfg.MaxBackoff, 0), 30*time.Second), pollInt),
	}
	var err error
	if b.dispatcher, err = plugins.NewNotifyDispatcher(plugins.NotifyDispatcherConfig{Sender: chatNotifySenderFunc(b.sendNotify), BudgetConfig: cfg.NotifyBudget, RedactionMode: cfg.RedactionMode, Now: cfg.Now}); err != nil {
		return nil, err
	}
	b.gate = plugins.NewIngressGate(b.policy, plugins.IngressHandler{
		OnPrompt: func(ctx context.Context, c pluginapi.IngressCommand) error {
			return captureTGReply(ctx, "Сообщение передано Координатору.", func() (string, error) { return b.actions.SendCoordinatorPrompt(ctx, c.Text) })
		},
		OnReply: func(ctx context.Context, c pluginapi.IngressCommand) error {
			return captureTGReply(ctx, "Ответ записан.", func() (string, error) { return b.actions.AnswerQuestion(ctx, c.TaskKey, c.QuestionID, c.Text) })
		},
		OnCommand: b.handleCommand,
		OnDecision: func(ctx context.Context, c pluginapi.IngressCommand) error {
			return captureTGReply(ctx, fmt.Sprintf("Решение %s для review #%d (rev %d) применено.", c.Action, c.ReviewID, c.Rev), func() (string, error) {
				return b.actions.DecideReview(ctx, c.ReviewID, c.Rev, c.Action, strings.TrimSpace(c.Text))
			})
		},
	}, cfg.MaxDedup)
	return b, nil
}
func (b *TelegramBridge) sendNotify(ctx context.Context, p pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	return b.client.SendNotification(ctx, b.pluginID, p)
}
func (b *TelegramBridge) PollOnce(ctx context.Context) (int, error) {
	ctx = cmp.Or(ctx, context.Background())
	b.mu.Lock()
	offset, timeout := b.offset, b.pollTimeoutSec
	b.mu.Unlock()
	res, err := b.client.PollOnce(ctx, b.pluginID, TelegramPollOnceParams{Offset: offset, TimeoutSeconds: &timeout})
	if err != nil {
		return 0, err
	}
	high := res.NextOffset
	for _, ev := range res.Events {
		high = max(high, ev.UpdateID+1)
	}
	b.mu.Lock()
	b.offset = max(b.offset, high)
	b.mu.Unlock()
	processed := 0
	for _, ev := range res.Events {
		if ctx.Err() != nil {
			return processed, ctx.Err()
		} else if b.processEvent(ctx, ev) {
			processed++
		}
	}
	return processed, nil
}
func (b *TelegramBridge) Start(ctx context.Context) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.running {
		lifeCtx, cancel := context.WithCancel(cmp.Or(ctx, context.Background()))
		b.running, b.lifeCancel, b.done = true, cancel, make(chan struct{})
		go b.pollLoop(lifeCtx, b.done)
	}
}
func (b *TelegramBridge) Stop(ctx context.Context) error {
	b.mu.Lock()
	cancel, done, running := b.lifeCancel, b.done, b.running
	b.running, b.lifeCancel, b.done = false, nil, nil
	b.mu.Unlock()
	if running {
		cancel()
		select {
		case <-done:
		case <-cmp.Or(ctx, context.Background()).Done():
			return ctx.Err()
		}
	}
	return nil
}
func (b *TelegramBridge) Notify(ctx context.Context, ev pluginapi.NotifyEvent, c string) error {
	c = strings.TrimSpace(c)
	_, err := b.dispatcher.Dispatch(ctx, plugins.NotifyEnvelope{Event: ev, Visibility: plugins.NotifyVisibility(c), Private: strings.EqualFold(c, string(plugins.NotifyVisibilityPrivate))})
	return err
}
func (b *TelegramBridge) NotifyStats() plugins.NotifyDispatcherStats { return b.dispatcher.Stats() }
func (b *TelegramBridge) pollLoop(ctx context.Context, done chan struct{}) {
	defer close(done)
	for backoff := b.pollInterval; ctx.Err() == nil; {
		wait := b.pollInterval
		if n, err := b.PollOnce(ctx); err != nil {
			slog.Warn(fmt.Sprintf("telegram bridge: poll failed: %v", chatSanitizeErrLog(err)))
			wait, backoff = backoff, min(backoff*2, b.maxBackoff)
		} else if backoff = b.pollInterval; n > 0 {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
func (b *TelegramBridge) processEvent(ctx context.Context, ev TelegramInboundEvent) bool {
	cmd, ok := b.translateInboundEvent(ev)
	if !ok {
		return false
	}
	reply := telegramReplyState{}
	if err := b.gate.Handle(context.WithValue(ctx, telegramReplyCtxKey{}, &reply), cmd); err != nil {
		u, ch := strings.TrimSpace(cmd.ExternalUserID), strings.TrimSpace(cmd.ChannelID)
		if !errors.Is(err, plugins.ErrIngressUnauthorizedUser) && !errors.Is(err, plugins.ErrIngressUnauthorizedChannel) && !errors.Is(err, plugins.ErrIngressReplay) && !errors.Is(err, plugins.ErrIngressSecretBlocked) && !errors.Is(err, plugins.ErrIngressDecisionForbidden) && u != "" && b.policy.AllowedUsers[u] && b.policy.AllowedChannelID != "" && ch == b.policy.AllowedChannelID {
			b.sendReply(ctx, ev, formatTelegramErrorReply(err), "", false)
		}
		return false
	}
	if text, pm := strings.TrimSpace(reply.text), reply.parseMode; text != "" {
		if cmd.Kind == pluginapi.IngressKindPrompt && pm == "" && !reply.awaiting {
			text, pm = RenderMarkdownToTelegramHTML(text), telegramParseModeHTML
		}
		b.sendReply(ctx, ev, text, pm, reply.awaiting)
	}
	return true
}
func (b *TelegramBridge) sendReply(ctx context.Context, ev TelegramInboundEvent, text, pm string, awaiting bool) {
	if text = strings.TrimSpace(text); text == "" {
		return
	}
	if plugins.CheckOutboundCommentSafe(text) != nil {
		text, pm, awaiting = chatSecretBlockedMsg, "", false
	}
	for i, chunk := range chunkTelegramMessage(text, pm, maxTelegramReplyRunes) {
		if _, err := b.client.Reply(ctx, b.pluginID, TelegramReplyParams{Text: chunk, ParseMode: pm, ReplyToMessageID: map[bool]int64{true: ev.MessageID}[i == 0], AwaitingReturnReason: awaiting && i == 0}); err != nil {
			return
		}
	}
}
func (b *TelegramBridge) handleCommand(ctx context.Context, cmd pluginapi.IngressCommand) error {
	switch cmd.Action {
	case "status":
		return captureTGReply(ctx, "Смена активна, блокировок нет.", func() (string, error) { return b.actions.GetShiftStatus(ctx) })
	case "stop":
		if strings.TrimSpace(cmd.TaskKey) == "" {
			return errors.New("telegram bridge: stop requires task_key")
		}
		return captureTGReply(ctx, fmt.Sprintf("Остановка %s выполнена.", cmd.TaskKey), func() (string, error) { return b.actions.StopTaskRun(ctx, cmd.TaskKey) })
	case telegramAwaitReturnCmd:
		if dst, ok := ctx.Value(telegramReplyCtxKey{}).(*telegramReplyState); ok && dst != nil {
			dst.text, dst.awaiting = fmt.Sprintf("Ответьте на это сообщение с причиной возврата для review #%d (rev %d).", cmd.ReviewID, cmd.Rev), true
		}
		return nil
	default:
		return fmt.Errorf("telegram bridge: unsupported command %q", cmd.Action)
	}
}
func (b *TelegramBridge) translateInboundEvent(ev TelegramInboundEvent) (pluginapi.IngressCommand, bool) {
	chatType := cmp.Or(strings.ToLower(strings.TrimSpace(ev.ChatType)), map[bool]string{true: "group", false: "private"}[strings.HasPrefix(strings.TrimSpace(ev.ChatID), "-")])
	cmd := pluginapi.IngressCommand{SourcePlugin: b.pluginID, UpdateID: map[bool]string{true: strconv.FormatInt(ev.UpdateID, 10)}[ev.UpdateID > 0], ExternalUserID: strings.TrimSpace(ev.UserID), ChannelID: strings.TrimSpace(ev.ChatID), ChatType: chatType, TaskKey: strings.TrimSpace(ev.TaskKey), QuestionID: strings.TrimSpace(ev.QuestionID), Text: ev.Text, Rev: ev.Rev}
	if rid, err := strconv.ParseInt(strings.TrimSpace(ev.ReviewID), 10, 64); err == nil && rid > 0 {
		cmd.ReviewID = rid
	}
	switch strings.TrimSpace(ev.Kind) {
	case "task_prompt", "coordinator_chat":
		cmd.Kind = pluginapi.IngressKindPrompt
		if t := strings.TrimSpace(ev.Text); strings.TrimSpace(ev.Kind) == "task_prompt" && t != "" && !strings.HasPrefix(strings.ToLower(t), "/task") {
			cmd.Text = "/task " + t
		}
	case "reply":
		if cmd.QuestionID == "" && chatType != "private" {
			return pluginapi.IngressCommand{}, false
		}
		cmd.Kind = map[bool]string{true: pluginapi.IngressKindReply, false: pluginapi.IngressKindPrompt}[cmd.QuestionID != ""]
	case "command":
		cmd.Kind, cmd.Action = pluginapi.IngressKindCommand, strings.ToLower(strings.TrimSpace(ev.Command))
	case "decision_callback":
		act := strings.ToLower(strings.TrimSpace(ev.Action))
		cmd.Kind, cmd.Action = pluginapi.IngressKindDecision, act
		if act == pluginapi.IngressDecisionReturn && ev.AwaitingReason && b.policy.AllowRemoteDecisions && len(b.policy.AllowedUsers) == 1 && chatType == "private" {
			cmd.Kind, cmd.Action = pluginapi.IngressKindCommand, telegramAwaitReturnCmd
		}
	case "return_reason":
		cmd.Kind, cmd.Action = pluginapi.IngressKindDecision, pluginapi.IngressDecisionReturn
	default:
		return pluginapi.IngressCommand{}, false
	}
	return cmd, true
}
func captureTGReply(ctx context.Context, fallback string, fn func() (string, error)) error {
	reply, err := fn()
	if dst, ok := ctx.Value(telegramReplyCtxKey{}).(*telegramReplyState); err == nil && ok && dst != nil {
		dst.text, dst.parseMode, dst.awaiting = cmp.Or(strings.TrimSpace(reply), fallback), "", false
	}
	return err
}
func buildTelegramNotifySendPayload(ev pluginapi.NotifyEvent) telegramFlatNotify {
	rev, _ := strconv.ParseInt(strings.TrimSpace(ev.Attributes["rev"]), 10, 64)
	flat := telegramFlatNotify{EventType: string(ev.Kind), TaskKey: strings.TrimSpace(ev.TaskKey), GateLevel: strings.TrimSpace(ev.Attributes["gate_level"]), ReviewID: strings.TrimSpace(ev.Attributes["review_id"]), Rev: max(rev, 0)}
	if ev.RedactionMode != pluginapi.NotifyRedactionMetadataOnly {
		flat.Title, flat.Summary = ev.Title, ev.Summary
	}
	return flat
}
func attachQuestionOptionsAttrs(attrs map[string]string, rawOptions []string, recommended int) {
	if attrs != nil {
		opts, rec := chatSanitizeQuestionOptions(rawOptions, recommended)
		for i, opt := range opts {
			attrs[fmt.Sprintf("option_%d", i+1)] = opt
		}
		if rec > 0 {
			attrs["recommended_idx"] = strconv.Itoa(rec)
		}
	}
}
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
func (rt *Runtime) stopTelegramBridge(ctx context.Context) (err error) {
	rt.tgMu.Lock()
	bridge, cleanup := rt.tgBridge, rt.tgCleanup
	rt.tgBridge, rt.tgCleanup = nil, nil
	rt.tgMu.Unlock()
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
	closed, actions, factory, pollInt, maxBack, rawCfg := rt.closed, rt.tgActions, rt.tgClientFactory, rt.tgPollInterval, rt.tgMaxBackoff, map[string]any(nil)
	if cur := rt.state[DefaultTelegramPluginID]; cur != nil {
		rawCfg = maps.Clone(cur.Config)
	}
	rt.mu.Unlock()
	if closed || actions == nil || rt.reg == nil || factory == nil {
		return
	}
	st, ok := rt.reg.Get(DefaultTelegramPluginID)
	secList, secErr := rt.reg.ListSecretStatus(DefaultTelegramPluginID)
	cfg, cfgOK := buildTelegramBridgeConfig(rawCfg, pollInt, maxBack)
	if !ok || !st.Enabled || secErr != nil || !cfgOK || !slices.ContainsFunc(secList, func(s plugins.SecretStatus) bool { return s.Key == "bot_token" && s.Configured }) {
		return
	}
	client, cleanup, err := factory(rt.reg, cfg)
	if err != nil || client == nil {
		return
	}
	bridge, bErr := NewTelegramBridge(client, actions, cfg)
	rt.mu.Lock()
	isClosed := rt.closed
	rt.mu.Unlock()
	if bErr != nil || isClosed {
		if cleanup != nil {
			_ = cleanup(context.Background())
		}
		return
	}
	bridge.Start(context.Background())
	rt.tgBridge, rt.tgCleanup = bridge, cleanup
}
func buildTelegramBridgeConfig(cfg map[string]any, pollInterval, maxBackoff time.Duration) (TelegramBridgeConfig, bool) {
	chatID, users := chatConfigString(cfg, "chat_id"), chatConfigStringSet(cfg, "allowed_user_ids")
	if chatID == "" || len(users) == 0 {
		return TelegramBridgeConfig{}, false
	}
	allow, _ := cfg["allow_remote_decisions"].(bool)
	v, _ := cfg["poll_timeout_seconds"].(float64)
	return TelegramBridgeConfig{PluginID: DefaultTelegramPluginID, PollInterval: pollInterval, MaxBackoff: maxBackoff, PollTimeoutSec: cmp.Or(int(v), 25), Policy: plugins.IngressPolicy{AllowedUsers: users, AllowedChannelID: chatID, AllowRemoteDecisions: allow, RequirePrivateChatForDecisions: true}, RedactionMode: cmp.Or(pluginapi.NotifyRedactionMode(chatConfigString(cfg, "redaction_mode")), pluginapi.NotifyRedactionSummary), NotifyBudget: coordinator.BudgetConfig{DedupeCooldown: defaultTGNotifyCD}}, true
}

// Legacy Markdown/HTML/error compat helpers retained for untouched telegram_p0_fixes_test.go until R6.
func RenderMarkdownToTelegramHTML(md string) string {
	if md = strings.TrimSpace(strings.ReplaceAll(md, "\r\n", "\n")); md == "" {
		return ""
	}
	var out, code []string
	inCode := false
	for _, line := range strings.Split(md, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			if inCode {
				out, code, inCode = append(out, "<pre><code>"+html.EscapeString(strings.Join(code, "\n"))+"</code></pre>"), nil, false
			} else {
				inCode, code = true, code[:0]
			}
		} else if inCode {
			code = append(code, line)
		} else if m := tgHeadingRe.FindStringSubmatch(line); len(m) == 2 && strings.TrimSpace(m[1]) != "" {
			out = append(out, "<b>"+renderTelegramMDInline(strings.TrimSpace(m[1]))+"</b>")
		} else {
			out = append(out, renderTelegramMDInline(line))
		}
	}
	if inCode {
		out = append(out, "<pre><code>"+html.EscapeString(strings.Join(code, "\n"))+"</code></pre>")
	}
	return strings.Join(out, "\n")
}
func renderTelegramMDInline(raw string) string {
	var ph []string
	stash := func(s string) string { ph = append(ph, s); return "\x00TGPH" + strconv.Itoa(len(ph)-1) + "\x00" }
	s := tgInlineCodeRe.ReplaceAllStringFunc(strings.ReplaceAll(raw, "\x00", ""), func(m string) string { return stash("<code>" + html.EscapeString(m[1:len(m)-1]) + "</code>") })
	s = tgLinkRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := tgLinkRe.FindStringSubmatch(m)
		return stash(`<a href="` + html.EscapeString(sub[2]) + `">` + html.EscapeString(sub[1]) + `</a>`)
	})
	s = tgBoldUndRe.ReplaceAllStringFunc(tgBoldAstRe.ReplaceAllString(html.EscapeString(s), "<b>$1</b>"), func(m string) string {
		if sub := tgBoldUndRe.FindStringSubmatch(m); len(sub) == 4 && !tgDunderRe.MatchString(sub[2]) {
			return sub[1] + "<b>" + sub[2] + "</b>" + sub[3]
		}
		return m
	})
	s = tgItalicRe.ReplaceAllString(tgStrikeRe.ReplaceAllString(s, "<s>$1</s>"), "${1}<i>${2}</i>${3}")
	for i := len(ph) - 1; i >= 0; i-- {
		s = strings.ReplaceAll(s, "\x00TGPH"+strconv.Itoa(i)+"\x00", ph[i])
	}
	return s
}
func formatTelegramErrorReply(err error) string {
	msg := chatSanitizeErrLog(err)
	if msg == "" || msg == "error redacted by secret filter" {
		return "⚠️ Не удалось выполнить запрос."
	}
	for _, p := range [][2]any{{tgErrNoRowRe, "запись не найдена или уже обработана"}, {tgErrDupRe, "запрос уже обработан ранее"}, {tgErrDeadlRe, "превышено время ожидания ответа сервиса"}, {tgErrCancelRe, "операция отменена"}} {
		if p[0].(*regexp.Regexp).MatchString(msg) {
			return "⚠️ Ошибка: " + p[1].(string)
		}
	}
	return chatFormatErrorReply(errors.New(strings.TrimSpace(tgErrPrefixRe.ReplaceAllString(msg, ""))))
}
func chunkTelegramMessage(text, parseMode string, limit int) []string {
	if !strings.EqualFold(strings.TrimSpace(parseMode), telegramParseModeHTML) {
		return chatChunkText(text, limit)
	}
	if text = strings.TrimSpace(text); text == "" || limit <= 0 || utf8.RuneCountInString(text) <= limit {
		return map[bool][]string{true: {text}}[text != ""]
	}
	chunks, stack, buf, bufLen, closeLen, hasVis := []string(nil), [][2]string(nil), strings.Builder{}, 0, 0, false
	flush := func() {
		out := buf.String()
		for i := len(stack) - 1; i >= 0; i-- {
			out += "</" + stack[i][0] + ">"
		}
		if p := strings.TrimSpace(out); p != "" {
			chunks = append(chunks, p)
		}
		buf.Reset()
		bufLen, hasVis = 0, false
		for _, t := range stack {
			buf.WriteString(t[1])
			bufLen += utf8.RuneCountInString(t[1])
		}
	}
	for _, raw := range tgHTMLTokRe.FindAllString(text, -1) {
		isTag, tag, isClose := len(raw) >= 3 && raw[0] == '<' && raw[len(raw)-1] == '>', "", false
		if !hasVis && !isTag && strings.TrimSpace(raw) == "" {
			continue
		}
		if isTag {
			in := strings.TrimSpace(raw[1 : len(raw)-1])
			isClose = strings.HasPrefix(in, "/")
			tag, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(strings.TrimPrefix(in, "/"))), " ")
		}
		rLen := utf8.RuneCountInString(raw)
		if bufLen+rLen+closeLen+map[bool]int{true: len(tag) + 3}[isTag && !isClose] > limit && hasVis {
			flush()
		}
		buf.WriteString(raw)
		bufLen += rLen
		if isTag && !isClose {
			stack, closeLen = append(stack, [2]string{tag, raw}), closeLen+len(tag)+3
		} else if isClose {
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i][0] == tag {
					stack, closeLen = append(stack[:i], stack[i+1:]...), closeLen-len(tag)-3
					break
				}
			}
		} else if strings.TrimSpace(raw) != "" {
			hasVis = true
		}
	}
	if hasVis {
		flush()
	}
	return chunks
}
