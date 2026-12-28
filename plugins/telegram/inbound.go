package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"vernier/pkg/pluginapi"
)

const (
	MethodNotifySend           = "notify/send"
	MethodTelegramReply        = "telegram/reply"
	MethodTelegramPollOnce     = "telegram/poll_once"
	NotifyStatusDelivered      = "delivered"
	NotifyStatusRetryableError = "retryable_error"
	NotifyStatusPermanentError = "permanent_error"
	KindDecisionCallback       = "decision_callback"
	KindCommand                = "command"
	KindTaskPrompt             = "task_prompt"
	KindReturnReason           = "return_reason"
	KindReply                  = "reply"
	KindCoordinatorChat        = "coordinator_chat"
	DefaultTaskPrefix          = "VRN"
	maxInboundTextRunes        = 4000
	defaultCorrelationLimit    = 512
	defaultSeenDecisionsCap    = 1024
)

var (
	chatIDRe                  = regexp.MustCompile(`^-?[1-9][0-9]{0,20}$`)
	userIDRe                  = regexp.MustCompile(`^[1-9][0-9]{0,20}$`)
	taskPrefixRe              = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}$`)
	taskKeyRe, fallbackTaskRe = compileTaskRegexes(DefaultTaskPrefix)
)

// NormalizeTaskPrefix trims and uppercases raw, falling back to DefaultTaskPrefix when invalid.
func NormalizeTaskPrefix(raw string) string {
	if norm := strings.ToUpper(strings.TrimSpace(raw)); taskPrefixRe.MatchString(norm) {
		return norm
	}
	return DefaultTaskPrefix
}

func compileTaskRegexes(prefix string) (*regexp.Regexp, *regexp.Regexp) {
	p := regexp.QuoteMeta(NormalizeTaskPrefix(prefix))
	return regexp.MustCompile(`^(?i)` + p + `-[1-9][0-9]*$`), regexp.MustCompile(`(?i)\b(` + p + `-[1-9][0-9]*)\b`)
}

// PluginConfig holds validated runtime configuration for vrn-plugin-telegram.
type PluginConfig struct {
	ChatID               string   `json:"chat_id"`
	AllowedUserIDs       []string `json:"allowed_user_ids"`
	RedactionMode        string   `json:"redaction_mode"`
	AllowRemoteDecisions bool     `json:"allow_remote_decisions"`
	PollTimeoutSeconds   int      `json:"poll_timeout_seconds"`
	TaskPrefix           string   `json:"task_prefix,omitempty"`
	BotToken             string   `json:"-"`
}

// ConfigFromInit extracts PluginConfig from validated pluginapi.InitContext and fd:3 secrets.
func ConfigFromInit(init pluginapi.InitContext, fdSecrets map[string]string) (PluginConfig, error) {
	raw, err := json.Marshal(init.Config)
	if err != nil {
		return PluginConfig{}, errors.New("telegram: invalid config map")
	}
	cfg := PluginConfig{RedactionMode: RedactionSummary, PollTimeoutSeconds: DefaultPollTimeoutSeconds}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return PluginConfig{}, errors.New("telegram: malformed config fields")
	}
	cfg.ChatID, cfg.RedactionMode, cfg.TaskPrefix = strings.TrimSpace(cfg.ChatID), strings.TrimSpace(cfg.RedactionMode), NormalizeTaskPrefix(cfg.TaskPrefix)
	if !chatIDRe.MatchString(cfg.ChatID) || (cfg.RedactionMode != RedactionSummary && cfg.RedactionMode != RedactionMetadataOnly) || cfg.PollTimeoutSeconds < 5 || cfg.PollTimeoutSeconds > 50 {
		return PluginConfig{}, errors.New("telegram: invalid chat_id, redaction_mode, or poll_timeout_seconds")
	}
	cleanUsers, seen := make([]string, 0, len(cfg.AllowedUserIDs)), make(map[string]struct{}, len(cfg.AllowedUserIDs))
	for _, u := range cfg.AllowedUserIDs {
		if u = strings.TrimSpace(u); !userIDRe.MatchString(u) {
			return PluginConfig{}, errors.New("telegram: invalid user ID in allowed_user_ids")
		}
		if _, dup := seen[u]; !dup {
			seen[u] = struct{}{}
			cleanUsers = append(cleanUsers, u)
		}
	}
	if len(cleanUsers) == 0 {
		return PluginConfig{}, errors.New("telegram: allowed_user_ids must be non-empty")
	}
	token := strings.TrimSpace(init.Secrets["bot_token"])
	if token == "" {
		token = strings.TrimSpace(fdSecrets["bot_token"])
	}
	if !botTokenRe.MatchString(token) {
		return PluginConfig{}, errors.New("telegram: missing or invalid bot_token secret")
	}
	cfg.AllowedUserIDs, cfg.BotToken = cleanUsers, token
	return cfg, nil
}

type CorrelationEntry struct {
	MessageID            int64
	TaskKey              string
	QuestionID           string
	ReviewID             string
	Rev                  int64
	AwaitingReturnReason bool
}

type InboundEvent struct {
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

// InboundRouter enforces fail-closed allowlist, replay protection, and routing.
type InboundRouter struct {
	cfg                       PluginConfig
	allowedUsers              map[string]struct{}
	bot                       *BotClient
	taskKeyRe, fallbackTaskRe *regexp.Regexp
	deferCallbackAck          bool
	mu                        sync.Mutex
	lastUpdateID              int64
	pendingReturnMsgID        int64
	corrMap                   map[int64]CorrelationEntry
	corrOrder                 []int64
	seenDecisions             map[string]struct{}
	seenOrder                 []string
}

func NewInboundRouter(cfg PluginConfig, bot *BotClient) *InboundRouter {
	cfg.TaskPrefix = NormalizeTaskPrefix(cfg.TaskPrefix)
	allowed := make(map[string]struct{}, len(cfg.AllowedUserIDs))
	for _, u := range cfg.AllowedUserIDs {
		allowed[u] = struct{}{}
	}
	keyRe, fbRe := compileTaskRegexes(cfg.TaskPrefix)
	return &InboundRouter{cfg: cfg, allowedUsers: allowed, bot: bot, taskKeyRe: keyRe, fallbackTaskRe: fbRe, corrMap: map[int64]CorrelationEntry{}, seenDecisions: map[string]struct{}{}}
}

func (r *InboundRouter) CanAcceptRemoteDecision(chatType string) bool {
	return r != nil && r.cfg.AllowRemoteDecisions && chatType == "private" && len(r.allowedUsers) == 1
}
func (r *InboundRouter) NextOffset() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lastUpdateID <= 0 {
		return 0
	}
	return r.lastUpdateID + 1
}
func (r *InboundRouter) TrackMessage(entry CorrelationEntry) {
	if r == nil || entry.MessageID <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.trackMessageLocked(entry)
}
func (r *InboundRouter) trackMessageLocked(entry CorrelationEntry) {
	if _, exists := r.corrMap[entry.MessageID]; !exists {
		if len(r.corrOrder) >= defaultCorrelationLimit {
			delete(r.corrMap, r.corrOrder[0])
			r.corrOrder = r.corrOrder[1:]
		}
		r.corrOrder = append(r.corrOrder, entry.MessageID)
	}
	r.corrMap[entry.MessageID] = entry
}

func (r *InboundRouter) RouteUpdate(ctx context.Context, upd TelegramUpdate) (*InboundEvent, error) {
	if r == nil {
		return nil, errors.New("telegram: router not initialized")
	}
	r.mu.Lock()
	if upd.UpdateID > 0 && upd.UpdateID <= r.lastUpdateID {
		r.mu.Unlock()
		return nil, nil
	}
	if upd.UpdateID > r.lastUpdateID {
		r.lastUpdateID = upd.UpdateID
	}
	r.mu.Unlock()
	if upd.CallbackQuery != nil {
		return r.routeCallback(ctx, upd.UpdateID, upd.CallbackQuery)
	}
	if upd.Message != nil {
		return r.routeMessage(ctx, upd.UpdateID, upd.Message), nil
	}
	return nil, nil
}

func (r *InboundRouter) isAuthorized(chatID, userID string) bool {
	_, ok := r.allowedUsers[userID]
	return ok && chatID == r.cfg.ChatID
}

func (r *InboundRouter) routeCallback(ctx context.Context, updateID int64, cb *CallbackQuery) (*InboundEvent, error) {
	if cb == nil || cb.Message == nil {
		return nil, nil
	}
	chatID, userID := strconv.FormatInt(cb.Message.Chat.ID, 10), strconv.FormatInt(cb.From.ID, 10)
	if !r.isAuthorized(chatID, userID) {
		return nil, nil
	}
	if cardID, action, ok := parseCardCallback(cb.Data); ok {
		return r.routeCardCallback(ctx, updateID, cb, chatID, userID, cardID, action)
	}
	if letterID, rev, action, ok := parseProposalCallback(cb.Data); ok {
		return r.routeProposalCallback(ctx, updateID, cb, chatID, userID, letterID, rev, action)
	}
	if qid, idx, ok := ParseQuestionCallback(cb.Data); ok {
		return r.routeQuestionCallback(ctx, updateID, cb, chatID, userID, qid, idx)
	}
	if action, value, ok := ParseWaveCallback(cb.Data); ok {
		return r.routeWaveCallback(ctx, updateID, cb, chatID, userID, action, value)
	}
	if ev, handled, err := r.routeMergeReloadCallback(ctx, updateID, cb, chatID, userID); handled {
		return ev, err
	}
	if ev, handled, err := r.routeDeveloperCallback(ctx, updateID, cb, chatID, userID); handled {
		return ev, err
	}
	reviewID, rev, action, ok := parseDecisionCallback(cb.Data)
	if !ok {
		return nil, nil
	}
	if !r.CanAcceptRemoteDecision(cb.Message.Chat.Type) {
		if r.bot != nil {
			_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, "Удалённые решения отключены в настройках Vernier")
		}
		return nil, nil
	}
	key := reviewID + ":" + strconv.FormatInt(rev, 10)
	r.mu.Lock()
	if _, seen := r.seenDecisions[key]; seen {
		r.mu.Unlock()
		if r.bot != nil {
			_ = r.bot.ClearReplyMarkup(ctx, chatID, cb.Message.MessageID)
			_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, "Решение уже обработано")
		}
		return nil, nil
	}
	corr := r.corrMap[cb.Message.MessageID]
	if !r.deferCallbackAck {
		if len(r.seenOrder) >= defaultSeenDecisionsCap {
			delete(r.seenDecisions, r.seenOrder[0])
			r.seenOrder = r.seenOrder[1:]
		}
		r.seenOrder, r.seenDecisions[key] = append(r.seenOrder, key), struct{}{}
		if action == "return" {
			corr.MessageID, corr.ReviewID, corr.Rev, corr.AwaitingReturnReason = cb.Message.MessageID, reviewID, rev, true
			r.trackMessageLocked(corr)
			r.pendingReturnMsgID = cb.Message.MessageID
		}
	}
	r.mu.Unlock()
	if !r.deferCallbackAck && r.bot != nil {
		_ = r.bot.ClearReplyMarkup(ctx, chatID, cb.Message.MessageID)
		ack := "Принято"
		if action == "return" {
			ack = "Ответьте на сообщение с причиной возврата"
		}
		_ = r.bot.AnswerCallbackQuery(ctx, cb.ID, ack)
	}
	return &InboundEvent{Kind: KindDecisionCallback, UpdateID: updateID, MessageID: cb.Message.MessageID, CallbackQueryID: cb.ID, UserID: userID, ChatID: chatID, ChatType: cb.Message.Chat.Type, TaskKey: corr.TaskKey, ReviewID: reviewID, Rev: rev, Action: action, AwaitingReason: action == "return"}, nil
}

func (r *InboundRouter) routeMessage(ctx context.Context, updateID int64, msg *Message) *InboundEvent {
	if msg == nil || msg.From == nil || msg.From.IsBot {
		return nil
	}
	chatID, userID := strconv.FormatInt(msg.Chat.ID, 10), strconv.FormatInt(msg.From.ID, 10)
	if !r.isAuthorized(chatID, userID) {
		return nil
	}
	text := clampRunes(sanitizeMessageText(msg.Text), maxInboundTextRunes)
	if text == "" {
		r.replyMediaUnsupported(ctx, chatID, msg)
		return nil
	}
	replyToID := replyToMessageID(msg)
	if ev := parseSlashCommand(updateID, msg.MessageID, userID, chatID, text, r.taskKeyRe); ev != nil {
		ev.ChatType, ev.ReplyToMessageID = msg.Chat.Type, replyToID
		return ev
	}
	if r.replyInvalidSlash(ctx, chatID, msg.MessageID, text) {
		return nil
	}
	if msg.ReplyToMessage != nil {
		if ev := r.routeTrackedReply(updateID, msg.MessageID, msg.ReplyToMessage, userID, chatID, text); ev != nil {
			ev.ChatType, ev.ReplyToMessageID = msg.Chat.Type, replyToID
			return ev
		}
	}
	if msg.Chat.Type == "private" {
		return &InboundEvent{Kind: KindCoordinatorChat, UpdateID: updateID, MessageID: msg.MessageID, ReplyToMessageID: replyToID, UserID: userID, ChatID: chatID, ChatType: msg.Chat.Type, Text: text}
	}
	return nil
}

func (r *InboundRouter) routeTrackedReply(updateID, msgID int64, replyTo *Message, userID, chatID, text string) *InboundEvent {
	if replyTo == nil {
		return nil
	}
	replyToID := replyTo.MessageID
	r.mu.Lock()
	entry, ok := r.corrMap[replyToID]
	kind := KindReply
	if ok && entry.AwaitingReturnReason {
		entry.AwaitingReturnReason, kind = false, KindReturnReason
		r.corrMap[replyToID] = entry
		if r.pendingReturnMsgID == replyToID {
			r.pendingReturnMsgID = 0
		}
	}
	r.mu.Unlock()
	if !ok {
		if entry, ok = extractFallbackCorrelation(replyTo.Text, r.fallbackTaskRe); !ok {
			return nil
		}
		if entry.AwaitingReturnReason {
			kind = KindReturnReason
		}
	}
	if kind == KindReply && strings.TrimSpace(entry.QuestionID) == "" {
		return nil
	}
	ev := &InboundEvent{Kind: kind, UpdateID: updateID, MessageID: msgID, UserID: userID, ChatID: chatID, TaskKey: entry.TaskKey, ReviewID: entry.ReviewID, Rev: entry.Rev, Text: text}
	if kind == KindReply {
		ev.QuestionID = strings.TrimSpace(entry.QuestionID)
	}
	return ev
}

func parseDecisionCallback(data string) (string, int64, string, bool) {
	if !strings.HasPrefix(data, CallbackPrefix) {
		return "", 0, "", false
	}
	parts := strings.Split(strings.TrimPrefix(data, CallbackPrefix), ":")
	if len(parts) != 3 || !reviewIDRe.MatchString(parts[0]) || (parts[2] != "approve" && parts[2] != "return") {
		return "", 0, "", false
	}
	rev, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || rev <= 0 {
		return "", 0, "", false
	}
	return parts[0], rev, parts[2], true
}

type (
	NotifySendResult struct {
		Status     string `json:"status"`
		ExternalID string `json:"external_id,omitempty"`
		Error      string `json:"error,omitempty"`
	}
	TelegramReplyParams struct {
		Text                  string                `json:"text"`
		ParseMode             string                `json:"parse_mode,omitempty"`
		ReplyToMessageID      int64                 `json:"reply_to_message_id,omitempty"`
		TaskKey               string                `json:"task_key,omitempty"`
		QuestionID            string                `json:"question_id,omitempty"`
		ReviewID              string                `json:"review_id,omitempty"`
		Rev                   int64                 `json:"rev,omitempty"`
		AwaitingReturnReason  bool                  `json:"awaiting_return_reason,omitempty"`
		ReplyMarkup           *InlineKeyboardMarkup `json:"reply_markup,omitempty"`
		DisableWebPagePreview bool                  `json:"disable_web_page_preview,omitempty"`
	}
	TelegramReplyResult struct {
		MessageID  int64  `json:"message_id"`
		ExternalID string `json:"external_id"`
	}
	TelegramPollOnceParams struct {
		Offset         int64 `json:"offset,omitempty"`
		TimeoutSeconds *int  `json:"timeout_seconds,omitempty"`
	}
	TelegramPollOnceResult struct {
		Events     []InboundEvent `json:"events"`
		NextOffset int64          `json:"next_offset"`
	}
)

// Plugin wires BotClient and InboundRouter to a pluginapi.Server.
type Plugin struct {
	server        *pluginapi.Server
	fdSecrets     map[string]string
	baseURLForTst string
	mu            sync.RWMutex
	cfg           PluginConfig
	bot           *BotClient
	router        *InboundRouter
}

func NewPlugin(fdSecrets map[string]string) (*Plugin, error) {
	return newPluginWithBaseURL(fdSecrets, DefaultAPIBaseURL)
}
func NewPluginServer(fdSecrets map[string]string) (*pluginapi.Server, error) {
	p, err := NewPlugin(fdSecrets)
	if err != nil {
		return nil, err
	}
	return p.server, nil
}

func newPluginWithBaseURL(fdSecrets map[string]string, baseURL string) (*Plugin, error) {
	manifest, err := LoadManifest()
	if err != nil {
		return nil, err
	}
	p := &Plugin{fdSecrets: maps.Clone(fdSecrets), baseURLForTst: baseURL}
	srv, err := pluginapi.NewServer(manifest, pluginapi.ServerOptions{Secrets: maps.Clone(fdSecrets), OnInitialize: p.onInitialize, OnHealth: p.onHealth, OnShutdown: p.onShutdown})
	if err != nil {
		return nil, err
	}
	for method, fn := range map[string]pluginapi.HandlerFunc{
		MethodNotifySend:          p.handleNotifySend,
		MethodTelegramReply:       p.handleTelegramReply,
		MethodTelegramPollOnce:    p.handleTelegramPollOnce,
		MethodTelegramChatAction:  p.handleTelegramChatAction,
		MethodTelegramAckCallback: p.handleTelegramAckCallback,
		MethodTelegramEditMessage: p.handleTelegramEditMessage,
	} {
		if err := srv.Handle(method, fn); err != nil {
			return nil, err
		}
	}
	if err := p.registerChatInteractiveHandlers(srv); err != nil {
		return nil, err
	}
	p.server = srv
	return p, nil
}

func (p *Plugin) Server() *pluginapi.Server { return p.server }
func (p *Plugin) requireState() (PluginConfig, *BotClient, *InboundRouter, error) {
	p.mu.RLock()
	cfg, bot, router := p.cfg, p.bot, p.router
	p.mu.RUnlock()
	if bot == nil || router == nil {
		return PluginConfig{}, nil, nil, pluginapi.NewRPCError(pluginapi.ErrCodeNotInitialized, "telegram plugin not initialized")
	}
	return cfg, bot, router, nil
}
func (p *Plugin) onInitialize(ctx context.Context, init pluginapi.InitContext) error {
	cfg, err := ConfigFromInit(init, p.fdSecrets)
	if err != nil {
		return pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
	}
	baseURL := p.baseURLForTst
	if baseURL == "" {
		baseURL = DefaultAPIBaseURL
	}
	bot, err := newBotClientWithBaseURL(baseURL, cfg.BotToken, DefaultRequestTimeout)
	if err != nil {
		return pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, err.Error())
	}
	router := NewInboundRouter(cfg, bot)
	router.deferCallbackAck = true
	p.mu.Lock()
	p.cfg, p.bot, p.router, p.fdSecrets = cfg, bot, router, nil
	p.mu.Unlock()
	p.registerBotCommandsBestEffort(ctx, bot)
	return nil
}

func (p *Plugin) onHealth(ctx context.Context) (pluginapi.HealthResult, error) {
	_, bot, _, err := p.requireState()
	if err != nil {
		return pluginapi.HealthResult{Status: pluginapi.HealthStatusDegraded, Message: "telegram plugin not initialized"}, nil
	}
	me, err := bot.GetMe(ctx)
	if err != nil {
		return pluginapi.HealthResult{Status: pluginapi.HealthStatusUnhealthy, Message: err.Error()}, nil
	}
	return pluginapi.HealthResult{Status: pluginapi.HealthStatusOK, Message: "ready", Details: map[string]any{"configured": true, "bot_id": me.ID, "bot_username": me.Username}}, nil
}

func (p *Plugin) onShutdown(_ context.Context) error {
	p.mu.Lock()
	bot := p.bot
	p.bot, p.router, p.fdSecrets = nil, nil, nil
	p.mu.Unlock()
	if bot != nil {
		bot.CloseIdleConnections()
	}
	return nil
}
func (p *Plugin) handleNotifySend(ctx context.Context, raw json.RawMessage) (any, error) {
	var payload NotifySendPayload
	if err := decodeStrictRPC(raw, &payload); err != nil || strings.TrimSpace(payload.EventType) == "" {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid notify/send params")
	}
	ev := payload.NotifyEvent
	cfg, bot, router, err := p.requireState()
	if err != nil {
		return nil, err
	}
	kb := selectNotifyKeyboardWithProposal(ev, cfg, router)
	msgID, err := bot.SendMessage(ctx, SendMessageParams{ChatID: cfg.ChatID, Text: FormatHTMLNotifyPayload(payload, cfg.RedactionMode), ParseMode: ParseModeHTML, ReplyMarkup: kb, DisableWebPagePreview: true})
	if err != nil {
		status := NotifyStatusPermanentError
		if apiErr := new(APIError); errors.As(err, &apiErr) && apiErr.Retryable {
			status = NotifyStatusRetryableError
		}
		return NotifySendResult{Status: status, Error: err.Error()}, nil
	}
	router.TrackMessage(CorrelationEntry{MessageID: msgID, TaskKey: sanitizeSingleLine(ev.TaskKey), QuestionID: sanitizeSingleLine(ev.QuestionID), ReviewID: sanitizeSingleLine(ev.ReviewID), Rev: ev.Rev})
	return NotifySendResult{Status: NotifyStatusDelivered, ExternalID: strconv.FormatInt(msgID, 10)}, nil
}

func (p *Plugin) handleTelegramReply(ctx context.Context, raw json.RawMessage) (any, error) {
	var params TelegramReplyParams
	if err := decodeStrictRPC(raw, &params); err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid telegram/reply params")
	}
	parseMode, ok := normalizeParseMode(params.ParseMode)
	if !ok {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "unsupported parse_mode")
	}
	text := sanitizeOutboundText(params.Text, parseMode, maxReplyTotalRunes)
	if text == "" {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "text is required")
	}
	cfg, bot, router, err := p.requireState()
	if err != nil {
		return nil, err
	}
	msgID, err := bot.SendMessage(ctx, SendMessageParams{ChatID: cfg.ChatID, Text: text, ParseMode: parseMode, ReplyToMessageID: params.ReplyToMessageID, ReplyMarkup: params.ReplyMarkup, DisableWebPagePreview: params.DisableWebPagePreview})
	if err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeUnavailable, err.Error())
	}
	if params.TaskKey != "" || params.QuestionID != "" || params.ReviewID != "" || params.AwaitingReturnReason {
		router.TrackMessage(CorrelationEntry{MessageID: msgID, TaskKey: sanitizeSingleLine(params.TaskKey), QuestionID: sanitizeSingleLine(params.QuestionID), ReviewID: sanitizeSingleLine(params.ReviewID), Rev: params.Rev, AwaitingReturnReason: params.AwaitingReturnReason})
	}
	return TelegramReplyResult{MessageID: msgID, ExternalID: strconv.FormatInt(msgID, 10)}, nil
}

func (p *Plugin) handleTelegramPollOnce(ctx context.Context, raw json.RawMessage) (any, error) {
	var params TelegramPollOnceParams
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && string(trimmed) != "null" {
		if err := decodeStrictRPC(raw, &params); err != nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "invalid telegram/poll_once params")
		}
	}
	cfg, bot, router, err := p.requireState()
	if err != nil {
		return nil, err
	}
	offset, timeoutSec := params.Offset, cfg.PollTimeoutSeconds
	if offset <= 0 {
		offset = router.NextOffset()
	}
	if params.TimeoutSeconds != nil {
		if *params.TimeoutSeconds < 0 || *params.TimeoutSeconds > 50 {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInvalidParams, "timeout_seconds must be in [0..50]")
		}
		timeoutSec = *params.TimeoutSeconds
	}
	updates, err := bot.GetUpdates(ctx, offset, timeoutSec)
	if err != nil {
		return nil, pluginapi.NewRPCError(pluginapi.ErrCodeUnavailable, err.Error())
	}
	events := make([]InboundEvent, 0, len(updates))
	for _, upd := range updates {
		ev, err := router.RouteUpdate(ctx, upd)
		if err != nil {
			return nil, pluginapi.NewRPCError(pluginapi.ErrCodeInternal, err.Error())
		}
		if ev != nil {
			events = append(events, *ev)
		}
	}
	return TelegramPollOnceResult{Events: events, NextOffset: router.NextOffset()}, nil
}
