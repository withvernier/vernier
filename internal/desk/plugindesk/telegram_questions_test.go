package plugindesk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type fakeQuestionTelegramClient struct {
	fakeTelegramPluginClient
	ackMu sync.Mutex
	acks  []TelegramAckCallbackParams
}

func (c *fakeQuestionTelegramClient) AckCallback(_ context.Context, _ string, params TelegramAckCallbackParams) error {
	c.ackMu.Lock()
	c.acks = append(c.acks, params)
	c.ackMu.Unlock()
	return nil
}

func (c *fakeQuestionTelegramClient) snapshotAcks() []TelegramAckCallbackParams {
	c.ackMu.Lock()
	defer c.ackMu.Unlock()
	return slices.Clone(c.acks)
}

type fakeQuestionDeskActions struct {
	fakeTelegramDeskActions
	optMu   sync.Mutex
	options map[string][]string
	optErr  error
}

func (a *fakeQuestionDeskActions) GetQuestionOptions(_ context.Context, questionID string) ([]string, error) {
	a.optMu.Lock()
	defer a.optMu.Unlock()
	if a.optErr != nil {
		return nil, a.optErr
	}
	return slices.Clone(a.options[questionID]), nil
}

func TestTelegramAskOptionsWireAndRedaction(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := context.Background()

	// 1. summary mode: options, recommended, title, and body reach notify/send flat wire payload.
	client := &fakeQuestionTelegramClient{}
	bridge := newTestTelegramBridge(t, client, &fakeTelegramDeskActions{}, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)
	rt := NewRuntimeWithTelegramBridge("proj-ask", bridge)

	payload := DeskNotifyPayload{
		Level:       "A1",
		Action:      "ask",
		TaskKey:     "VRN-1318",
		Title:       "Какой формат ответа?",
		Body:        "Нужно выбрать JSON или YAML для API.",
		Options:     []string{"JSON", "YAML", "TOML"},
		Recommended: 2,
		QuestionID:  777,
		Rev:         13680,
	}
	if err := rt.NotifyDeskEventSync(ctx, payload); err != nil {
		t.Fatalf("NotifyDeskEventSync(summary): %v", err)
	}

	// Private A1 question must be hard-dropped fail-closed by 2D IFC.
	sentBeforePrivate := bridge.NotifyStats().Sent
	privPayload := payload
	privPayload.QuestionID = 778
	privPayload.Title = "Секретный вопрос"
	privPayload.Options = []string{"Секрет1", "Секрет2"}
	privPayload.Private = true
	if err := rt.NotifyDeskEventSync(ctx, privPayload); err != nil {
		t.Fatalf("NotifyDeskEventSync(private): %v", err)
	}
	if bridge.NotifyStats().Sent != sentBeforePrivate {
		t.Fatalf("private A1 mutated NotifyStats.Sent: got %d, want %d", bridge.NotifyStats().Sent, sentBeforePrivate)
	}
	if _, cached := bridge.questionOpts.get("778"); cached {
		t.Fatal("private A1 options must not be cached")
	}

	// Secret inside an option must fail closed before outbound RPC.
	secretPayload := payload
	secretPayload.QuestionID = 779
	secretPayload.Options = []string{"OK", "leak=" + syntheticTestSecret()}
	if err := rt.NotifyDeskEventSync(ctx, secretPayload); !errors.Is(err, plugins.ErrOutboundSecretBlocked) {
		t.Fatalf("NotifyDeskEventSync(secret option) err = %v, want ErrOutboundSecretBlocked", err)
	}

	_, notifs, _ := client.snapshot()
	if len(notifs) != 1 {
		t.Fatalf("dispatched notifs = %d, want 1", len(notifs))
	}
	rpc := &capturingNotifyRPC{}
	rpcClient := NewRegistryTelegramClient(nil, rpc)
	if _, err := rpcClient.SendNotification(ctx, DefaultTelegramPluginID, notifs[0]); err != nil {
		t.Fatalf("SendNotification(summary): %v", err)
	}
	flat := decodeStrictFlatNotify(t, rpc.payloads[0])
	if flat.GateLevel != "A1" || flat.QuestionID != "777" || flat.TaskKey != "VRN-1318" ||
		flat.Title != "Какой формат ответа?" || flat.Summary != "Нужно выбрать JSON или YAML для API." ||
		!slices.Equal(flat.Options, []string{"JSON", "YAML", "TOML"}) || flat.Recommended != 2 {
		t.Fatalf("unexpected summary flat notify payload: %+v", flat)
	}

	// 2. metadata_only mode: strips title, summary, options, and recommended before IPC.
	metaClient := &fakeQuestionTelegramClient{}
	metaBridge := newTestTelegramBridge(t, metaClient, &fakeTelegramDeskActions{}, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionMetadataOnly)
	metaRT := NewRuntimeWithTelegramBridge("proj-ask", metaBridge)
	if err := metaRT.NotifyDeskEventSync(ctx, payload); err != nil {
		t.Fatalf("NotifyDeskEventSync(metadata_only): %v", err)
	}
	_, metaNotifs, _ := metaClient.snapshot()
	if len(metaNotifs) != 1 {
		t.Fatalf("metadata_only notifs = %d, want 1", len(metaNotifs))
	}
	if _, cached := metaBridge.questionOpts.get("777"); cached {
		t.Fatal("metadata_only must not cache question options")
	}
	metaRPC := &capturingNotifyRPC{}
	metaRPCClient := NewRegistryTelegramClient(nil, metaRPC)
	if _, err := metaRPCClient.SendNotification(ctx, DefaultTelegramPluginID, metaNotifs[0]); err != nil {
		t.Fatalf("SendNotification(metadata_only): %v", err)
	}
	var rawWire map[string]any
	if err := json.Unmarshal(metaRPC.payloads[0], &rawWire); err != nil {
		t.Fatalf("unmarshal metadata_only wire: %v", err)
	}
	for _, forbidden := range []string{"title", "summary", "options", "recommended"} {
		if _, exists := rawWire[forbidden]; exists {
			t.Fatalf("metadata_only wire payload leaked %q: %v", forbidden, rawWire)
		}
	}

	// Defense-in-depth: buildTelegramFlatNotifyEvent itself strips options/recommended in metadata_only.
	directMeta := buildTelegramFlatNotifyEvent(pluginapi.NotifyEvent{
		Kind:          pluginapi.NotifyEventDecisionBlocked,
		RedactionMode: pluginapi.NotifyRedactionMetadataOnly,
		TaskKey:       "VRN-1318",
		Title:         "Не должно попасть",
		Summary:       "Не должно попасть",
		Attributes: map[string]string{
			"gate_level":      "A1",
			"question_id":     "777",
			"option_1":        "JSON",
			"recommended_idx": "1",
		},
	})
	if directMeta.Title != "" || directMeta.Summary != "" || len(directMeta.Options) != 0 || directMeta.Recommended != 0 {
		t.Fatalf("buildTelegramFlatNotifyEvent(metadata_only) leaked free text/options: %+v", directMeta)
	}
}

func TestTelegramQuestionCallbackAnswerAndAck(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeQuestionTelegramClient{}
	actions := &fakeQuestionDeskActions{
		options: map[string][]string{
			"88": {"PostgreSQL", "SQLite"},
		},
	}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)
	rt := NewRuntimeWithTelegramBridge("proj-ask", bridge)

	// Dispatch A1 question #77 so its options are cached in TelegramBridge.
	if err := rt.NotifyDeskEventSync(ctx, DeskNotifyPayload{
		Level:       "A1",
		Action:      "ask",
		TaskKey:     "VRN-1318",
		Title:       "Формат вывода?",
		Body:        "Выберите один вариант.",
		Options:     []string{"JSON", "YAML", "TOML"},
		Recommended: 2,
		QuestionID:  77,
		Rev:         13681,
	}); err != nil {
		t.Fatalf("NotifyDeskEventSync: %v", err)
	}

	client.mu.Lock()
	client.batches = []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
		NextOffset: 3006,
		Events: []TelegramInboundEvent{
			// 1. Valid callback using cached options (q:77:2 -> "YAML").
			{Kind: "question_callback", UpdateID: 3001, MessageID: 901, CallbackQueryID: "cb-77", UserID: "86481605", ChatID: "86481605", TaskKey: "VRN-1318", QuestionID: "77", Action: "q:77:2"},
			// 2. Valid callback using Desk fallback GetQuestionOptions (q:88:1 -> "PostgreSQL").
			{Kind: "command", UpdateID: 3002, MessageID: 902, CallbackQueryID: "cb-88", UserID: "86481605", ChatID: "86481605", TaskKey: "VRN-1318", Command: "answer_question", Action: "q:88:1"},
			// 3. Out-of-range option index -> rejected.
			{Kind: "question_callback", UpdateID: 3003, MessageID: 903, CallbackQueryID: "cb-oob", UserID: "86481605", ChatID: "86481605", TaskKey: "VRN-1318", Action: "q:88:3"},
			// 4. Mismatched QuestionID -> rejected.
			{Kind: "question_callback", UpdateID: 3004, MessageID: 904, CallbackQueryID: "cb-mismatch", UserID: "86481605", ChatID: "86481605", QuestionID: "99", Action: "q:88:1"},
			// 5. Unknown question with no fallback option text -> rejected.
			{Kind: "question_callback", UpdateID: 3005, MessageID: 905, CallbackQueryID: "cb-missing", UserID: "86481605", ChatID: "86481605", Action: "q:999:1"},
		},
	}}}
	client.mu.Unlock()

	if n, err := bridge.PollOnce(ctx); err != nil || n != 2 {
		t.Fatalf("PollOnce = (%d, %v), want (2, nil)", n, err)
	}

	actions.mu.Lock()
	gotAnswers := slices.Clone(actions.answers)
	actions.mu.Unlock()
	wantAnswers := []fakeAnswerCall{
		{taskKey: "VRN-1318", questionID: "77", text: "YAML"},
		{taskKey: "VRN-1318", questionID: "88", text: "PostgreSQL"},
	}
	if !slices.Equal(gotAnswers, wantAnswers) {
		t.Fatalf("AnswerQuestion calls = %+v, want %+v", gotAnswers, wantAnswers)
	}

	acks := client.snapshotAcks()
	if len(acks) != 5 {
		t.Fatalf("acks = %d, want 5: %+v", len(acks), acks)
	}
	if !acks[0].Accepted || acks[0].DecisionKey != "q:77" || acks[0].AckText != "Ответ принят" {
		t.Fatalf("unexpected ack[0]: %+v", acks[0])
	}
	if !acks[1].Accepted || acks[1].DecisionKey != "q:88" || acks[1].AckText != "Ответ принят" {
		t.Fatalf("unexpected ack[1]: %+v", acks[1])
	}
	for _, idx := range []int{2, 3, 4} {
		if acks[idx].Accepted {
			t.Fatalf("ack[%d] should be rejected, got %+v", idx, acks[idx])
		}
	}
	if _, stillCached := bridge.questionOpts.get("77"); stillCached {
		t.Fatal("answered question #77 should be evicted from cache")
	}
}

func TestTelegramQuestionCallbackPolicyFailClosed(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cases := []struct {
		name     string
		policy   plugins.IngressPolicy
		chatID   string
		chatType string
	}{
		{
			name:     "remote_decisions_disabled",
			policy:   plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: false},
			chatID:   "86481605",
			chatType: "private",
		},
		{
			name:     "multi_user_policy",
			policy:   plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true, "999999": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: true},
			chatID:   "86481605",
			chatType: "private",
		},
		{
			name:     "group_chat",
			policy:   plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "-100555", AllowRemoteDecisions: true},
			chatID:   "-100555",
			chatType: "group",
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeQuestionTelegramClient{
				fakeTelegramPluginClient: fakeTelegramPluginClient{
					batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
						NextOffset: int64(4000 + i),
						Events: []TelegramInboundEvent{
							{
								Kind: "question_callback", UpdateID: int64(4000 + i), MessageID: 700,
								CallbackQueryID: "cb-deny", UserID: "86481605", ChatID: tc.chatID, ChatType: tc.chatType,
								TaskKey: "VRN-1318", QuestionID: "77", Action: "q:77:1", Text: "JSON",
							},
						},
					}}},
				},
			}
			fa := &fakeQuestionDeskActions{options: map[string][]string{"77": {"JSON", "YAML"}}}
			fb := newTestTelegramBridge(t, fc, fa, tc.policy, pluginapi.NotifyRedactionSummary)

			if n, err := fb.PollOnce(ctx); err != nil || n != 0 {
				t.Fatalf("PollOnce(%s) = (%d, %v), want (0, nil)", tc.name, n, err)
			}
			fa.mu.Lock()
			ansCount := len(fa.answers)
			fa.mu.Unlock()
			if ansCount != 0 {
				t.Fatalf("fail-closed %s must not call AnswerQuestion, got %d calls", tc.name, ansCount)
			}
			replies, _, _ := fc.snapshot()
			if len(replies) != 0 {
				t.Fatalf("fail-closed %s must not send chat reply, got %+v", tc.name, replies)
			}
			acks := fc.snapshotAcks()
			if len(acks) != 1 || acks[0].Accepted || !strings.Contains(acks[0].AckText, "Ошибка") {
				t.Fatalf("fail-closed %s expected rejected ack, got %+v", tc.name, acks)
			}
		})
	}
}

type timeoutQuestionTelegramClient struct {
	fakeQuestionTelegramClient
}

func (c *timeoutQuestionTelegramClient) SendNotification(context.Context, string, pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	return pluginapi.NotifySendResult{}, context.DeadlineExceeded
}

func TestTelegramQuestionOptionsCachedBeforeDispatchTimeout(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &timeoutQuestionTelegramClient{
		fakeQuestionTelegramClient: fakeQuestionTelegramClient{
			fakeTelegramPluginClient: fakeTelegramPluginClient{
				batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
					NextOffset: 5002,
					Events: []TelegramInboundEvent{{
						Kind: "question_callback", UpdateID: 5001, MessageID: 801,
						CallbackQueryID: "cb-91", UserID: "86481605", ChatID: "86481605", ChatType: "private",
						TaskKey: "VRN-1381", QuestionID: "91", Action: "q:91:2",
					}},
				}}},
			},
		},
	}
	// Plain fakeTelegramDeskActions does NOT implement GetQuestionOptions — resolution must hit cache.
	actions := &fakeTelegramDeskActions{}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)
	rt := NewRuntimeWithTelegramBridge("proj-timeout", bridge)

	err := rt.NotifyDeskEventSync(ctx, DeskNotifyPayload{
		Level: "A1", Action: "ask", TaskKey: "VRN-1381", QuestionID: 91,
		Title: "Выбор хранилища", Options: []string{"PostgreSQL", "SQLite"}, Rev: 10,
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("NotifyDeskEventSync(timeout) err = %v, want context.DeadlineExceeded", err)
	}
	if opts, ok := bridge.questionOpts.get("91"); !ok || !slices.Equal(opts, []string{"PostgreSQL", "SQLite"}) {
		t.Fatalf("cached options for #91 = (%v, %v), want [PostgreSQL SQLite]", opts, ok)
	}
	// Private question must never be cached even before dispatch.
	_ = rt.NotifyDeskEventSync(ctx, DeskNotifyPayload{
		Level: "A1", Action: "ask", TaskKey: "VRN-1381", QuestionID: 92,
		Title: "Секретный вопрос", Options: []string{"SecretA", "SecretB"}, Rev: 11, Private: true,
	})
	if _, ok := bridge.questionOpts.get("92"); ok {
		t.Fatal("private question #92 must not be cached")
	}

	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("PollOnce(after timeout) = (%d, %v), want (1, nil)", n, err)
	}
	actions.mu.Lock()
	answers := slices.Clone(actions.answers)
	actions.mu.Unlock()
	want := []fakeAnswerCall{{taskKey: "VRN-1381", questionID: "91", text: "SQLite"}}
	if !slices.Equal(answers, want) {
		t.Fatalf("answers = %+v, want %+v", answers, want)
	}
}
