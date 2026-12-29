package plugindesk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

func newTestChatRuntimeForBridge(t *testing.T, projectID string, client ChatPluginClient, facade DeskChatFacade, policy plugins.IngressPolicy, redaction pluginapi.NotifyRedactionMode) (*Runtime, *ChatBridge, func()) {
	t.Helper()
	src := newFakeChatPluginSource()
	desc := makeChatPluginDesc(DefaultTelegramPluginID, policy.AllowedChannelID, true, true, nil)
	users := make([]string, 0, len(policy.AllowedUsers))
	for u, ok := range policy.AllowedUsers {
		if ok {
			users = append(users, u)
		}
	}
	desc.Config["allowed_user_ids"] = users
	desc.Config["allow_remote_decisions"] = policy.AllowRemoteDecisions
	desc.Config["redaction_mode"] = string(redaction)
	src.setPlugin(desc, nil)
	mgr := NewChatBridgeManager(ChatBridgeManagerConfig{
		ProjectID: projectID, Source: src, Facade: facade, PollInterval: time.Hour,
		ClientFactory: func(_ *plugins.Registry, _ ChatPluginDescriptor, _ ChatBridgeConfig) (ChatPluginClient, func(context.Context) error, error) {
			return client, nil, nil
		},
	})
	mgr.ReconcileAll(context.Background())
	b := mgr.Bridge(DefaultTelegramPluginID)
	if b == nil {
		_ = mgr.Close(context.Background())
		t.Fatal("expected ChatBridgeManager to start bridge")
	}
	return NewRuntimeWithChatManager(projectID, mgr), b, func() { _ = mgr.Close(context.Background()) }
}

func TestTelegramAskOptionsWireAndRedaction(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx := context.Background()

	client := &fakeChatPluginClient{}
	rt, bridge, closeRT := newTestChatRuntimeForBridge(t, "proj-ask", client, &fakeDeskChatFacade{}, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)
	defer closeRT()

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
	bridge.mu.Lock()
	_, privCached := bridge.questionOpts["778"]
	bridge.mu.Unlock()
	if privCached {
		t.Fatal("private A1 options must not be cached")
	}

	secretPayload := payload
	secretPayload.QuestionID = 779
	secretPayload.Options = []string{"OK", "leak=" + syntheticTestSecret()}
	if err := rt.NotifyDeskEventSync(ctx, secretPayload); !errors.Is(err, plugins.ErrOutboundSecretBlocked) {
		t.Fatalf("NotifyDeskEventSync(secret option) err = %v, want ErrOutboundSecretBlocked", err)
	}

	client.mu.Lock()
	notifs := slices.Clone(client.notifications)
	client.mu.Unlock()
	if len(notifs) != 1 {
		t.Fatalf("dispatched notifs = %d, want 1", len(notifs))
	}
	rpc := &capturingChatNotifyRPC{}
	rpcClient := NewRegistryChatClient(nil, rpc)
	if _, err := rpcClient.SendNotification(ctx, DefaultTelegramPluginID, notifs[0]); err != nil {
		t.Fatalf("SendNotification(summary): %v", err)
	}
	var sentParams pluginapi.NotifySendParams
	if err := json.Unmarshal(rpc.payloads[0], &sentParams); err != nil {
		t.Fatalf("unmarshal summary NotifySendParams: %v", err)
	}
	ev := sentParams.Event
	if ev.Attributes["gate_level"] != "A1" || ev.Attributes["question_id"] != "777" || ev.TaskKey != "VRN-1318" ||
		ev.Title != "Какой формат ответа?" || ev.Summary != "Нужно выбрать JSON или YAML для API." ||
		ev.Attributes["option_1"] != "JSON" || ev.Attributes["option_2"] != "YAML" || ev.Attributes["option_3"] != "TOML" ||
		ev.Attributes["recommended_idx"] != "2" {
		t.Fatalf("unexpected summary notify payload: %+v", ev)
	}

	metaClient := &fakeChatPluginClient{}
	metaRT, metaBridge, closeMeta := newTestChatRuntimeForBridge(t, "proj-ask-meta", metaClient, &fakeDeskChatFacade{}, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionMetadataOnly)
	defer closeMeta()
	if err := metaRT.NotifyDeskEventSync(ctx, payload); err != nil {
		t.Fatalf("NotifyDeskEventSync(metadata_only): %v", err)
	}
	metaClient.mu.Lock()
	metaNotifs := slices.Clone(metaClient.notifications)
	metaClient.mu.Unlock()
	if len(metaNotifs) != 1 {
		t.Fatalf("metadata_only notifs = %d, want 1", len(metaNotifs))
	}
	metaBridge.mu.Lock()
	_, metaCached := metaBridge.questionOpts["777"]
	metaBridge.mu.Unlock()
	if metaCached {
		t.Fatal("metadata_only must not cache question options")
	}
	metaRPC := &capturingChatNotifyRPC{}
	metaRPCClient := NewRegistryChatClient(nil, metaRPC)
	if _, err := metaRPCClient.SendNotification(ctx, DefaultTelegramPluginID, metaNotifs[0]); err != nil {
		t.Fatalf("SendNotification(metadata_only): %v", err)
	}
	var rawMeta pluginapi.NotifySendParams
	if err := json.Unmarshal(metaRPC.payloads[0], &rawMeta); err != nil {
		t.Fatalf("unmarshal metadata_only wire: %v", err)
	}
	if rawMeta.Event.Title != "" || rawMeta.Event.Summary != "" {
		t.Fatalf("metadata_only leaked title/summary: %+v", rawMeta.Event)
	}
	if btns := BuildChatQuestionOptionButtons("777", payload.Options, payload.Recommended); len(btns) != 3 || btns[1][0].Style != pluginapi.ChatButtonStylePrimary || btns[1][0].ActionData != "q:777:2" {
		t.Fatalf("unexpected BuildChatQuestionOptionButtons: %+v", btns)
	}
}

func TestTelegramQuestionCallbackAnswerAndAck(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeChatPluginClient{}
	facade := &fakeDeskChatFacade{
		questionOpts: map[string][]string{
			"88": {"PostgreSQL", "SQLite"},
		},
	}
	rt, bridge, closeRT := newTestChatRuntimeForBridge(t, "proj-ask-cb", client, facade, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)
	defer closeRT()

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
	client.batches = []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
		NextCursor: "3006",
		Events: []pluginapi.ChatInboundEvent{
			{Kind: pluginapi.ChatEventKindAction, EventID: "3001", MessageID: "901", ActionEventID: "cb-77", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, TaskKey: "VRN-1318", QuestionID: "77", ActionData: "q:77:2"},
			{Kind: pluginapi.ChatEventKindAction, EventID: "3002", MessageID: "902", ActionEventID: "cb-88", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, TaskKey: "VRN-1318", ActionData: "q:88:1"},
			{Kind: pluginapi.ChatEventKindAction, EventID: "3003", MessageID: "903", ActionEventID: "cb-oob", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, TaskKey: "VRN-1318", ActionData: "q:88:3"},
			{Kind: pluginapi.ChatEventKindAction, EventID: "3004", MessageID: "904", ActionEventID: "cb-bad", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "q:bad:1"},
			{Kind: pluginapi.ChatEventKindAction, EventID: "3005", MessageID: "905", ActionEventID: "cb-missing", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "q:999:1"},
		},
	}}}
	client.mu.Unlock()

	if n, err := bridge.PollOnce(ctx); err != nil || n != 2 {
		t.Fatalf("PollOnce = (%d, %v), want (2, nil)", n, err)
	}
	wantAnswers := []string{"VRN-1318#77=YAML", "VRN-1318#88=PostgreSQL"}
	if !slices.Equal(facade.answers, wantAnswers) {
		t.Fatalf("AnswerQuestion calls = %+v, want %+v", facade.answers, wantAnswers)
	}
	client.mu.Lock()
	acks := slices.Clone(client.acks)
	client.mu.Unlock()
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
	bridge.mu.Lock()
	_, stillCached := bridge.questionOpts["77"]
	bridge.mu.Unlock()
	if stillCached {
		t.Fatal("answered question #77 should be evicted from cache")
	}
}

func TestTelegramQuestionCallbackPolicyFailClosed(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cases := []struct {
		name   string
		policy plugins.IngressPolicy
		chID   string
		scope  pluginapi.ChatChannelScope
	}{
		{
			name:   "remote_decisions_disabled",
			policy: plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: false},
			chID:   "86481605",
			scope:  pluginapi.ChatChannelScopePrivate,
		},
		{
			name:   "multi_user_policy",
			policy: plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true, "999999": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: true},
			chID:   "86481605",
			scope:  pluginapi.ChatChannelScopePrivate,
		},
		{
			name:   "group_chat",
			policy: plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "-100555", AllowRemoteDecisions: true},
			chID:   "-100555",
			scope:  pluginapi.ChatChannelScopeGroup,
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeChatPluginClient{
				batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
					NextCursor: fmt.Sprintf("%d", 4000+i),
					Events: []pluginapi.ChatInboundEvent{
						{
							Kind: pluginapi.ChatEventKindAction, EventID: fmt.Sprintf("q-%d", i), MessageID: "700",
							ActionEventID: "cb-deny", UserID: "86481605", ChannelID: tc.chID, ChannelScope: tc.scope,
							TaskKey: "VRN-1318", QuestionID: "77", ActionData: "q:77:1", Text: "JSON",
						},
					},
				}}},
			}
			fa := &fakeDeskChatFacade{questionOpts: map[string][]string{"77": {"JSON", "YAML"}}}
			fb := newTestChatBridgeCustom(t, fc, fa, tc.policy, pluginapi.NotifyRedactionSummary)

			if n, err := fb.PollOnce(ctx); err != nil || n != 0 {
				t.Fatalf("PollOnce(%s) = (%d, %v), want (0, nil)", tc.name, n, err)
			}
			if len(fa.answers) != 0 {
				t.Fatalf("fail-closed %s must not call AnswerQuestion, got %d calls", tc.name, len(fa.answers))
			}
			if len(fc.replies) != 0 {
				t.Fatalf("fail-closed %s must not send chat reply, got %+v", tc.name, fc.replies)
			}
			if len(fc.acks) != 1 || fc.acks[0].Accepted || !strings.Contains(fc.acks[0].AckText, "Ошибка") {
				t.Fatalf("fail-closed %s expected rejected ack, got %+v", tc.name, fc.acks)
			}
		})
	}
}

type noOptsChatFacade struct {
	UnimplementedDeskChatFacade
	answers []string
}

func (f *noOptsChatFacade) AnswerQuestion(_ context.Context, tk, qid, text string) (string, error) {
	f.answers = append(f.answers, fmt.Sprintf("%s#%s=%s", tk, qid, text))
	return "ok", nil
}

func TestTelegramQuestionOptionsCachedBeforeDispatchTimeout(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeChatPluginClient{notifyErr: context.DeadlineExceeded}
	facade := &noOptsChatFacade{}
	rt, bridge, closeRT := newTestChatRuntimeForBridge(t, "proj-timeout", client, facade, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)
	defer closeRT()

	err := rt.NotifyDeskEventSync(ctx, DeskNotifyPayload{
		Level: "A1", Action: "ask", TaskKey: "VRN-1381", QuestionID: 91,
		Title: "Выбор хранилища", Options: []string{"PostgreSQL", "SQLite"}, Rev: 10,
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("NotifyDeskEventSync(timeout) err = %v, want context.DeadlineExceeded", err)
	}
	bridge.mu.Lock()
	opts, ok := bridge.questionOpts["91"]
	bridge.mu.Unlock()
	if !ok || !slices.Equal(opts, []string{"PostgreSQL", "SQLite"}) {
		t.Fatalf("cached options for #91 = (%v, %v), want [PostgreSQL SQLite]", opts, ok)
	}
	_ = rt.NotifyDeskEventSync(ctx, DeskNotifyPayload{
		Level: "A1", Action: "ask", TaskKey: "VRN-1381", QuestionID: 92,
		Title: "Секретный вопрос", Options: []string{"SecretA", "SecretB"}, Rev: 11, Private: true,
	})
	bridge.mu.Lock()
	_, privCached := bridge.questionOpts["92"]
	bridge.mu.Unlock()
	if privCached {
		t.Fatal("private question #92 must not be cached")
	}

	client.mu.Lock()
	client.batches = []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
		NextCursor: "5002",
		Events: []pluginapi.ChatInboundEvent{{
			Kind: pluginapi.ChatEventKindAction, EventID: "5001", MessageID: "801",
			ActionEventID: "cb-91", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate,
			TaskKey: "VRN-1381", QuestionID: "91", ActionData: "q:91:2",
		}},
	}}}
	client.mu.Unlock()

	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("PollOnce(after timeout) = (%d, %v), want (1, nil)", n, err)
	}
	want := []string{"VRN-1381#91=SQLite"}
	if !slices.Equal(facade.answers, want) {
		t.Fatalf("answers = %+v, want %+v", facade.answers, want)
	}
}
