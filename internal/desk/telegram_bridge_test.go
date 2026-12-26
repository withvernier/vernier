package desk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/coordinator"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type fakeTelegramPollBatch struct {
	res TelegramPollOnceResult
	err error
}

type fakeTelegramPluginClient struct {
	mu            sync.Mutex
	batches       []fakeTelegramPollBatch
	pollOffsets   []int64
	pollCalls     int
	replies       []TelegramReplyParams
	notifications []pluginapi.NotifySendParams
	pollNotifyCh  chan int
	replyNotifyCh chan int
}

func (f *fakeTelegramPluginClient) PollOnce(ctx context.Context, _ string, params TelegramPollOnceParams) (TelegramPollOnceResult, error) {
	if err := ctx.Err(); err != nil {
		return TelegramPollOnceResult{}, err
	}
	f.mu.Lock()
	f.pollCalls++
	callNum := f.pollCalls
	f.pollOffsets = append(f.pollOffsets, params.Offset)
	var batch fakeTelegramPollBatch
	if len(f.batches) > 0 {
		batch = f.batches[0]
		f.batches = f.batches[1:]
	}
	ch := f.pollNotifyCh
	f.mu.Unlock()
	if ch != nil {
		select {
		case ch <- callNum:
		default:
		}
	}
	return batch.res, batch.err
}

func (f *fakeTelegramPluginClient) Reply(_ context.Context, _ string, params TelegramReplyParams) (TelegramReplyResult, error) {
	f.mu.Lock()
	f.replies = append(f.replies, params)
	id := int64(len(f.replies))
	ch := f.replyNotifyCh
	f.mu.Unlock()
	if ch != nil {
		select {
		case ch <- int(id):
		default:
		}
	}
	return TelegramReplyResult{MessageID: id, ExternalID: fmt.Sprintf("%d", id)}, nil
}

func (f *fakeTelegramPluginClient) SendNotification(_ context.Context, _ string, params pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notifications = append(f.notifications, params)
	return pluginapi.NotifySendResult{Delivered: true, MessageID: fmt.Sprintf("msg-%d", len(f.notifications)), Provider: DefaultTelegramPluginID}, nil
}

func (f *fakeTelegramPluginClient) snapshot() (replies []TelegramReplyParams, notifs []pluginapi.NotifySendParams, offsets []int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.replies), slices.Clone(f.notifications), slices.Clone(f.pollOffsets)
}

type fakeDecisionCall struct {
	reviewID int64
	rev      int64
	action   string
	reason   string
}

type fakeAnswerCall struct {
	taskKey    string
	questionID string
	text       string
}

type fakeTelegramDeskActions struct {
	mu           sync.Mutex
	prompts      []string
	answers      []fakeAnswerCall
	statusCalls  int
	stoppedTasks []string
	decisions    []fakeDecisionCall
}

func (a *fakeTelegramDeskActions) SendCoordinatorPrompt(_ context.Context, text string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.prompts = append(a.prompts, text)
	return "Координатор принял: " + text, nil
}

func (a *fakeTelegramDeskActions) AnswerQuestion(_ context.Context, taskKey, questionID, text string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.answers = append(a.answers, fakeAnswerCall{taskKey: taskKey, questionID: questionID, text: text})
	return fmt.Sprintf("Ответ на %s/%s сохранён", taskKey, questionID), nil
}

func (a *fakeTelegramDeskActions) GetShiftStatus(_ context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.statusCalls++
	return "Смена активна: 2 запуска, 1 решение", nil
}

func (a *fakeTelegramDeskActions) StopTaskRun(_ context.Context, taskKey string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stoppedTasks = append(a.stoppedTasks, taskKey)
	return "Остановлен запуск " + taskKey, nil
}

func (a *fakeTelegramDeskActions) DecideReview(_ context.Context, reviewID, rev int64, action, reason string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.decisions = append(a.decisions, fakeDecisionCall{reviewID: reviewID, rev: rev, action: action, reason: reason})
	return fmt.Sprintf("review #%d -> %s (%s)", reviewID, action, reason), nil
}

func (a *fakeTelegramDeskActions) totalCalls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.prompts) + len(a.answers) + a.statusCalls + len(a.stoppedTasks) + len(a.decisions)
}

func newTestTelegramBridge(t *testing.T, client TelegramPluginClient, actions TelegramDeskActions, policy plugins.IngressPolicy, redaction pluginapi.NotifyRedactionMode) *TelegramBridge {
	t.Helper()
	b, err := NewTelegramBridge(client, actions, TelegramBridgeConfig{
		PollInterval:  10 * time.Millisecond,
		MaxBackoff:    40 * time.Millisecond,
		Policy:        policy,
		RedactionMode: redaction,
		NotifyBudget:  coordinator.BudgetConfig{BudgetPct: 100},
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge: %v", err)
	}
	return b
}

func syntheticTestSecret() string {
	return "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
}

func TestTelegramBridgeAuthorizedCommandsAndChat(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeTelegramPluginClient{
		batches: []fakeTelegramPollBatch{
			{res: TelegramPollOnceResult{
				NextOffset: 106,
				Events: []TelegramInboundEvent{
					{Kind: "command", UpdateID: 101, MessageID: 11, UserID: "86481605", ChatID: "86481605", Command: "status"},
					{Kind: "task_prompt", UpdateID: 102, MessageID: 12, UserID: "86481605", ChatID: "86481605", Text: "Добавь кэш для RAG"},
					{Kind: "coordinator_chat", UpdateID: 103, MessageID: 13, UserID: "86481605", ChatID: "86481605", Text: "Какие задачи блокируют релиз?"},
					{Kind: "reply", UpdateID: 104, MessageID: 14, UserID: "86481605", ChatID: "86481605", TaskKey: "VRN-1270", QuestionID: "77", Text: "Берём вариант B"},
					{Kind: "command", UpdateID: 105, MessageID: 15, UserID: "86481605", ChatID: "86481605", Command: "stop", TaskKey: "VRN-1270"},
				},
			}},
			{res: TelegramPollOnceResult{NextOffset: 106}},
		},
	}
	actions := &fakeTelegramDeskActions{}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)

	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 5 {
		t.Fatalf("PollOnce = (%d, %v), want (5, nil)", n, err)
	}
	if _, err := bridge.PollOnce(ctx); err != nil {
		t.Fatalf("second PollOnce: %v", err)
	}

	if actions.statusCalls != 1 {
		t.Fatalf("statusCalls = %d, want 1", actions.statusCalls)
	}
	if !slices.Equal(actions.prompts, []string{"Добавь кэш для RAG", "Какие задачи блокируют релиз?"}) {
		t.Fatalf("prompts = %#v", actions.prompts)
	}
	if len(actions.answers) != 1 || actions.answers[0] != (fakeAnswerCall{taskKey: "VRN-1270", questionID: "77", text: "Берём вариант B"}) {
		t.Fatalf("answers = %#v", actions.answers)
	}
	if !slices.Equal(actions.stoppedTasks, []string{"VRN-1270"}) {
		t.Fatalf("stoppedTasks = %#v", actions.stoppedTasks)
	}

	replies, _, offsets := client.snapshot()
	if len(replies) != 5 {
		t.Fatalf("replies count = %d, want 5", len(replies))
	}
	if !slices.Equal(offsets, []int64{0, 106}) {
		t.Fatalf("monotonic offsets = %v, want [0 106]", offsets)
	}
	if replies[0].ReplyToMessageID != 11 || !strings.Contains(replies[0].Text, "Смена активна") {
		t.Fatalf("unexpected status reply: %+v", replies[0])
	}
	if replies[4].ReplyToMessageID != 15 || !strings.Contains(replies[4].Text, "VRN-1270") {
		t.Fatalf("unexpected stop reply: %+v", replies[4])
	}
}

func TestTelegramBridgeDropsUnauthorizedAndSecrets(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	tok := syntheticTestSecret()
	client := &fakeTelegramPluginClient{
		batches: []fakeTelegramPollBatch{
			{res: TelegramPollOnceResult{
				NextOffset: 205,
				Events: []TelegramInboundEvent{
					{Kind: "command", UpdateID: 201, MessageID: 21, UserID: "99999", ChatID: "86481605", Command: "status"},
					{Kind: "task_prompt", UpdateID: 202, MessageID: 22, UserID: "86481605", ChatID: "77777", Text: "Чужой чат"},
					{Kind: "coordinator_chat", UpdateID: 203, MessageID: 23, UserID: "86481605", ChatID: "86481605", Text: "token=" + tok[:4] + "\u200B" + tok[4:]},
				},
			}},
		},
	}
	actions := &fakeTelegramDeskActions{}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)

	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 0 {
		t.Fatalf("PollOnce = (%d, %v), want (0, nil)", n, err)
	}
	if actions.totalCalls() != 0 {
		t.Fatalf("expected 0 desk actions for unauthorized/secret events, got %d", actions.totalCalls())
	}
	replies, _, _ := client.snapshot()
	if len(replies) != 0 {
		t.Fatalf("expected 0 replies for dropped events, got %+v", replies)
	}
}

func TestTelegramBridgeRemoteDecisionsAndReplay(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeTelegramPluginClient{
		batches: []fakeTelegramPollBatch{
			{res: TelegramPollOnceResult{
				NextOffset: 306,
				Events: []TelegramInboundEvent{
					{Kind: "decision_callback", UpdateID: 301, MessageID: 31, UserID: "86481605", ChatID: "86481605", ReviewID: "42", Rev: 7, Action: "approve"},
					// Replay of the exact same update_id -> rejected.
					{Kind: "decision_callback", UpdateID: 301, MessageID: 31, UserID: "86481605", ChatID: "86481605", ReviewID: "42", Rev: 7, Action: "approve"},
					// Replay of (review_id=42, rev=7) with a new update_id -> rejected.
					{Kind: "decision_callback", UpdateID: 302, MessageID: 32, UserID: "86481605", ChatID: "86481605", ReviewID: "42", Rev: 7, Action: "return"},
					// Opt-in return with awaiting_reason=true asks for reason first, then return_reason applies DecideReview.
					{Kind: "decision_callback", UpdateID: 303, MessageID: 33, UserID: "86481605", ChatID: "86481605", ReviewID: "43", Rev: 9, Action: "return", AwaitingReason: true},
					{Kind: "return_reason", UpdateID: 304, MessageID: 34, UserID: "86481605", ChatID: "86481605", ReviewID: "43", Rev: 9, Text: "Нужен тест на крайний случай"},
					// Replayed return_reason for (review_id=43, rev=9) -> rejected.
					{Kind: "return_reason", UpdateID: 305, MessageID: 35, UserID: "86481605", ChatID: "86481605", ReviewID: "43", Rev: 9, Text: "Повтор"},
				},
			}},
		},
	}
	actions := &fakeTelegramDeskActions{}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 3 {
		t.Fatalf("PollOnce = (%d, %v), want (3, nil)", n, err)
	}
	wantDecisions := []fakeDecisionCall{
		{reviewID: 42, rev: 7, action: "approve", reason: ""},
		{reviewID: 43, rev: 9, action: "return", reason: "Нужен тест на крайний случай"},
	}
	if !slices.Equal(actions.decisions, wantDecisions) {
		t.Fatalf("decisions = %+v, want %+v", actions.decisions, wantDecisions)
	}
	replies, _, _ := client.snapshot()
	if len(replies) != 3 {
		t.Fatalf("replies count = %d, want 3 (%+v)", len(replies), replies)
	}
	if !strings.Contains(replies[0].Text, "review #42 -> approve") ||
		!strings.Contains(replies[1].Text, "причиной возврата") ||
		!strings.Contains(replies[2].Text, "review #43 -> return") {
		t.Fatalf("unexpected decision replies: %+v", replies)
	}
}

func TestTelegramBridgeDecisionSecurityGatesFailClosed(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cases := []struct {
		name   string
		policy plugins.IngressPolicy
		event  TelegramInboundEvent
	}{
		{
			name: "remote_decisions_disabled",
			policy: plugins.IngressPolicy{
				AllowedUsers:         map[string]bool{"86481605": true},
				AllowedChannelID:     "86481605",
				AllowRemoteDecisions: false,
			},
			event: TelegramInboundEvent{Kind: "decision_callback", UpdateID: 401, MessageID: 41, UserID: "86481605", ChatID: "86481605", ReviewID: "50", Rev: 2, Action: "approve"},
		},
		{
			name: "group_chat_explicit",
			policy: plugins.IngressPolicy{
				AllowedUsers:         map[string]bool{"86481605": true},
				AllowedChannelID:     "86481605",
				AllowRemoteDecisions: true,
			},
			event: TelegramInboundEvent{Kind: "decision_callback", UpdateID: 402, MessageID: 42, UserID: "86481605", ChatID: "86481605", ChatType: "group", ReviewID: "51", Rev: 3, Action: "approve"},
		},
		{
			name: "group_chat_negative_id",
			policy: plugins.IngressPolicy{
				AllowedUsers:         map[string]bool{"86481605": true},
				AllowedChannelID:     "-100123456",
				AllowRemoteDecisions: true,
			},
			event: TelegramInboundEvent{Kind: "decision_callback", UpdateID: 403, MessageID: 43, UserID: "86481605", ChatID: "-100123456", ReviewID: "52", Rev: 4, Action: "return", AwaitingReason: true},
		},
		{
			name: "multi_user_allowlist_blocks_decisions",
			policy: plugins.IngressPolicy{
				AllowedUsers:         map[string]bool{"86481605": true, "111111": true},
				AllowedChannelID:     "86481605",
				AllowRemoteDecisions: true,
			},
			event: TelegramInboundEvent{Kind: "return_reason", UpdateID: 404, MessageID: 44, UserID: "86481605", ChatID: "86481605", ReviewID: "53", Rev: 5, Text: "reason"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeTelegramPluginClient{batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{NextOffset: tc.event.UpdateID + 1, Events: []TelegramInboundEvent{tc.event}}}}}
			actions := &fakeTelegramDeskActions{}
			bridge := newTestTelegramBridge(t, client, actions, tc.policy, pluginapi.NotifyRedactionSummary)

			n, err := bridge.PollOnce(ctx)
			if err != nil || n != 0 {
				t.Fatalf("PollOnce = (%d, %v), want (0, nil)", n, err)
			}
			if len(actions.decisions) != 0 {
				t.Fatalf("expected 0 DecideReview calls, got %+v", actions.decisions)
			}
			replies, _, _ := client.snapshot()
			if len(replies) != 0 {
				t.Fatalf("expected 0 replies on blocked decision, got %+v", replies)
			}
		})
	}
}

func TestTelegramBridgeNotifyIFCAndDelivery(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeTelegramPluginClient{}
	actions := &fakeTelegramDeskActions{}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)

	privateEv := pluginapi.NotifyEvent{
		Kind:      pluginapi.NotifyEventDecisionBlocked,
		Priority:  pluginapi.NotifyPriorityP0,
		TaskKey:   "VRN-1279",
		Title:     "Приватная заметка",
		Summary:   "Не должно уйти наружу",
		DedupeKey: "priv:1",
	}
	if err := bridge.Notify(ctx, privateEv, "private"); err != nil {
		t.Fatalf("Notify private returned error: %v", err)
	}
	_, notifs, _ := client.snapshot()
	if len(notifs) != 0 {
		t.Fatalf("private notification leaked to plugin: %+v", notifs)
	}
	if st := bridge.NotifyStats(); st.Sent != 0 || st.RejectedInvalid != 0 {
		t.Fatalf("private event leaked into dispatcher stats: %+v", st)
	}

	publicEv := pluginapi.NotifyEvent{
		Kind:      pluginapi.NotifyEventDecisionBlocked,
		Priority:  pluginapi.NotifyPriorityP0,
		TaskKey:   "VRN-1279",
		Title:     "Требуется решение по VRN-1279",
		Summary:   "Ожидает приёмки R1",
		DedupeKey: "pub:1",
	}
	if err := bridge.Notify(ctx, publicEv, "public"); err != nil {
		t.Fatalf("Notify public failed: %v", err)
	}
	_, notifs, _ = client.snapshot()
	if len(notifs) != 1 || notifs[0].Event.Kind != pluginapi.NotifyEventDecisionBlocked || notifs[0].Event.TaskKey != "VRN-1279" {
		t.Fatalf("unexpected delivered notifications: %+v", notifs)
	}

	// Outbound secret in summary is blocked fail-closed.
	secretEv := publicEv
	secretEv.DedupeKey = "pub:secret"
	secretEv.Summary = "token=" + syntheticTestSecret()
	if err := bridge.Notify(ctx, secretEv, "public"); !errors.Is(err, plugins.ErrOutboundSecretBlocked) {
		t.Fatalf("expected ErrOutboundSecretBlocked, got %v", err)
	}
	_, notifs, _ = client.snapshot()
	if len(notifs) != 1 {
		t.Fatalf("secret notification must not be delivered, got %d deliveries", len(notifs))
	}

	// metadata_only mode strips Title and Summary before plugin IPC.
	metaClient := &fakeTelegramPluginClient{}
	metaBridge := newTestTelegramBridge(t, metaClient, actions, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionMetadataOnly)
	if err := metaBridge.Notify(ctx, publicEv, "public"); err != nil {
		t.Fatalf("Notify metadata_only failed: %v", err)
	}
	_, metaNotifs, _ := metaClient.snapshot()
	if len(metaNotifs) != 1 || metaNotifs[0].Event.Title != "" || metaNotifs[0].Event.Summary != "" {
		t.Fatalf("metadata_only failed to strip free text: %+v", metaNotifs)
	}
}

func TestTelegramBridgeStartStopBackoffNoLeak(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	replyCh := make(chan int, 16)
	client := &fakeTelegramPluginClient{
		replyNotifyCh: replyCh,
		batches: []fakeTelegramPollBatch{
			{err: errors.New("transient network error")},
			{res: TelegramPollOnceResult{
				NextOffset: 502,
				Events: []TelegramInboundEvent{
					{Kind: "command", UpdateID: 501, MessageID: 51, UserID: "86481605", ChatID: "86481605", Command: "status"},
				},
			}},
		},
	}
	actions := &fakeTelegramDeskActions{}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)

	bridge.Start(ctx)
	bridge.Start(ctx) // idempotent

	select {
	case <-replyCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for background poll and reply after transient backoff")
	}
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer stopCancel()
	if err := bridge.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := bridge.Stop(stopCtx); err != nil {
		t.Fatalf("second Stop: %v", err)
	}

	actions.mu.Lock()
	gotStatus := actions.statusCalls
	actions.mu.Unlock()
	if gotStatus != 1 {
		t.Fatalf("background statusCalls = %d, want 1", gotStatus)
	}
	replies, _, _ := client.snapshot()
	if len(replies) != 1 {
		t.Fatalf("background replies = %d, want 1", len(replies))
	}
}

type fakeRPCInvoker struct {
	mu      sync.Mutex
	methods []string
}

func (f *fakeRPCInvoker) Call(_ context.Context, method string, _ any, out any) error {
	f.mu.Lock()
	f.methods = append(f.methods, method)
	f.mu.Unlock()
	switch ptr := out.(type) {
	case *TelegramPollOnceResult:
		*ptr = TelegramPollOnceResult{NextOffset: 9}
	case *TelegramReplyResult:
		*ptr = TelegramReplyResult{MessageID: 88, ExternalID: "88"}
	case *telegramPluginNotifyResp:
		*ptr = telegramPluginNotifyResp{Status: "delivered", ExternalID: "99"}
	}
	return nil
}

func TestTelegramBridgeRegistryAdapterAndAppActionsGuards(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	rpc := &fakeRPCInvoker{}
	adapter := NewRegistryTelegramClient(nil, rpc)
	if res, err := adapter.PollOnce(ctx, DefaultTelegramPluginID, TelegramPollOnceParams{}); err != nil || res.NextOffset != 9 {
		t.Fatalf("adapter.PollOnce = (%+v, %v)", res, err)
	}
	if res, err := adapter.Reply(ctx, DefaultTelegramPluginID, TelegramReplyParams{Text: "Готово"}); err != nil || res.MessageID != 88 {
		t.Fatalf("adapter.Reply = (%+v, %v)", res, err)
	}
	if _, err := adapter.Reply(ctx, DefaultTelegramPluginID, TelegramReplyParams{Text: "leak=" + syntheticTestSecret()}); !errors.Is(err, plugins.ErrOutboundSecretBlocked) {
		t.Fatalf("adapter.Reply secret = %v, want ErrOutboundSecretBlocked", err)
	}
	if res, err := adapter.SendNotification(ctx, DefaultTelegramPluginID, pluginapi.NotifySendParams{
		Event: pluginapi.NotifyEvent{
			SchemaVersion: pluginapi.NotifySchemaVersion,
			Kind:          pluginapi.NotifyEventDecisionBlocked,
			Priority:      pluginapi.NotifyPriorityP0,
			RedactionMode: pluginapi.NotifyRedactionSummary,
			OccurredAt:    time.Now().UTC(),
			Title:         "Решение",
		},
	}); err != nil || !res.Delivered || res.MessageID != "99" {
		t.Fatalf("adapter.SendNotification = (%+v, %v)", res, err)
	}
	if !slices.Equal(rpc.methods, []string{telegramMethodPollOnce, telegramMethodReply, pluginapi.MethodNotifySend}) {
		t.Fatalf("rpc methods = %v", rpc.methods)
	}

	// Uninitialized App actions fail closed without panicking.
	appActs := NewAppTelegramActions(&App{})
	if _, err := appActs.SendCoordinatorPrompt(ctx, "hi"); err == nil {
		t.Fatal("expected error for uninitialized App.SendCoordinatorPrompt")
	}
	if _, err := appActs.AnswerQuestion(ctx, "VRN-1", "1", "ok"); err == nil {
		t.Fatal("expected error for uninitialized App.AnswerQuestion")
	}
	if _, err := appActs.GetShiftStatus(ctx); err == nil {
		t.Fatal("expected error for uninitialized App.GetShiftStatus")
	}
	if _, err := appActs.StopTaskRun(ctx, "VRN-1"); err == nil {
		t.Fatal("expected error for uninitialized App.StopTaskRun")
	}
	if _, err := appActs.DecideReview(ctx, 1, 1, "approve", ""); err == nil {
		t.Fatal("expected error for uninitialized App.DecideReview")
	}
}
