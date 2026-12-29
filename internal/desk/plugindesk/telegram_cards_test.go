package plugindesk

import (
	"context"
	"encoding/json"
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

func newTestChatBridgeCustom(t *testing.T, client ChatPluginClient, facade DeskChatFacade, policy plugins.IngressPolicy, redaction pluginapi.NotifyRedactionMode) *ChatBridge {
	t.Helper()
	b, err := NewChatBridge(client, facade, ChatBridgeConfig{
		PluginID:      DefaultTelegramPluginID,
		PollInterval:  10 * time.Millisecond,
		MaxBackoff:    40 * time.Millisecond,
		Policy:        policy,
		RedactionMode: redaction,
		NotifyBudget:  coordinator.BudgetConfig{BudgetPct: 100},
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	return b
}

func TestTelegramPendingCardsCapA1AndSwipeHint(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "2002",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "2001", MessageID: "201", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "pending"},
			},
		}}},
	}
	pendingItems := []ChatPendingItem{
		{GateLevel: "A2", Kind: "result", TaskKey: "VRN-1295", Part: "R1", Title: "Приёмка R1", ReviewID: 55, Rev: 120, Confidentiality: "public"},
	}
	for i := 1; i <= 8; i++ {
		pendingItems = append(pendingItems, ChatPendingItem{
			GateLevel:       "A1",
			Kind:            "question",
			TaskKey:         fmt.Sprintf("VRN-%d", 1200+i),
			Title:           fmt.Sprintf("Вопрос #%d", i),
			QuestionID:      fmt.Sprintf("%d", 100+i),
			Rev:             120,
			Confidentiality: "public",
		})
	}
	facade := &fakeDeskChatFacade{
		pendingItems: pendingItems,
		pendingCards: []ChatActionCard{
			{ID: 11, Kind: "unblock_conflict", RiskLevel: "medium", TaskKey: "VRN-1295", Part: "R1", Title: "Слить work/vrn-1295-r1 в main", Summary: "Готово к слиянию", Confidentiality: "public"},
			{ID: 12, Kind: "dispatch_batch", RiskLevel: "high", Title: "Приватная карточка", Summary: "СЕКРЕТ", Confidentiality: "private"},
			{ID: 13, Kind: "dispatch_batch", RiskLevel: "low", Title: "Запустить 2 совместимые части", Summary: "VRN-1296 R1 + R2", Confidentiality: "public"},
		},
	}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("PollOnce = (%d, %v), want (1, nil)", n, err)
	}
	if len(client.replies) != 1 {
		t.Fatalf("replies = %d, want 1", len(client.replies))
	}
	text := client.replies[0].Text
	if client.replies[0].Format != pluginapi.ChatFormatMarkdown {
		t.Fatalf("/pending Format = %q, want %q", client.replies[0].Format, pluginapi.ChatFormatMarkdown)
	}
	idxCard11 := strings.Index(text, "**Карточка #11**")
	idxCard13 := strings.Index(text, "**Карточка #13**")
	idxReview := strings.Index(text, "review #55")
	if idxCard11 < 0 || idxCard13 < 0 || idxReview < 0 || idxCard11 > idxReview || idxCard13 > idxReview {
		t.Fatalf("cards should appear before A2 review in /pending:\n%s", text)
	}
	if strings.Contains(text, "Приватная карточка") || strings.Contains(text, "СЕКРЕТ") {
		t.Fatalf("private card leaked into /pending summary:\n%s", text)
	}
	for _, wantID := range []string{"#108", "#107", "#106", "#105", "#104", "показаны 5 из 8", chatA1ReplyHint} {
		if !strings.Contains(text, wantID) {
			t.Fatalf("/pending missing %q:\n%s", wantID, text)
		}
	}
	for _, oldID := range []string{"#101", "#102", "#103"} {
		if strings.Contains(text, oldID) {
			t.Fatalf("stale A1 question %s should have been capped out:\n%s", oldID, text)
		}
	}
	if len(client.notifications) != 0 {
		t.Fatalf("dispatched notifs = %d, want 0 (no N+1 storm): %+v", len(client.notifications), client.notifications)
	}
	if !strings.Contains(text, "**⚡ Карточки Координатора**") || !strings.Contains(text, "**📋 Приёмка (A2)**") {
		t.Fatalf("missing compact Markdown section headers:\n%s", text)
	}
	if !strings.Contains(text, "`VRN-1295 R1`") {
		t.Fatalf("missing monospace task ref in card line:\n%s", text)
	}
	if strings.Contains(text, "<b>") || strings.Contains(text, "<code>") {
		t.Fatalf("unexpected raw HTML tags in /pending Markdown:\n%s", text)
	}
	if st := bridge.NotifyStats(); st.Sent != 0 {
		t.Fatalf("NotifyStats.Sent = %d, want 0", st.Sent)
	}
}

func TestTelegramDecideCardApproveDismissAndFailClosed(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "2103",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindAction, EventID: "2101", MessageID: "301", ActionEventID: "cb-42", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "c:42:approve"},
				{Kind: pluginapi.ChatEventKindAction, EventID: "2102", MessageID: "302", ActionEventID: "cb-43", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "c:43:dismiss"},
			},
		}}},
	}
	facade := &fakeDeskChatFacade{}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	if n, err := bridge.PollOnce(ctx); err != nil || n != 2 {
		t.Fatalf("PollOnce(allowed) = (%d, %v), want (2, nil)", n, err)
	}
	wantDecs := []string{"42:approve", "43:dismiss"}
	if !slices.Equal(facade.cardDecisions, wantDecs) {
		t.Fatalf("card decisions = %+v, want %+v", facade.cardDecisions, wantDecs)
	}
	if len(client.replies) != 2 || client.replies[0].Text != "✅ Карточка #42 принята." || client.replies[1].Text != "❌ Карточка #43 отклонена." {
		t.Fatalf("unexpected decide_card replies: %+v", client.replies)
	}

	failCases := []struct {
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
			policy: plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true, "999": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: true},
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
	for i, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeChatPluginClient{
				batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
					NextCursor: fmt.Sprintf("%d", 2200+i),
					Events: []pluginapi.ChatInboundEvent{
						{Kind: pluginapi.ChatEventKindAction, EventID: fmt.Sprintf("e-%d", i), MessageID: "400", ActionEventID: "cb-99", UserID: "86481605", ChannelID: tc.chID, ChannelScope: tc.scope, ActionData: "c:99:approve"},
					},
				}}},
			}
			fa := &fakeDeskChatFacade{}
			fb := newTestChatBridgeCustom(t, fc, fa, tc.policy, pluginapi.NotifyRedactionSummary)
			if n, err := fb.PollOnce(ctx); err != nil || n != 0 {
				t.Fatalf("PollOnce(%s) = (%d, %v), want (0, nil)", tc.name, n, err)
			}
			if len(fa.cardDecisions) != 0 {
				t.Fatalf("fail-closed %s must not execute card decision: %+v", tc.name, fa.cardDecisions)
			}
			if len(fc.replies) != 0 {
				t.Fatalf("fail-closed %s must not reply: %+v", tc.name, fc.replies)
			}
		})
	}
}

func TestTelegramNotifyActionCardIFCAndQuickAnswer(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "2302",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindMessage, EventID: "2301", MessageID: "501", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "ответ #77 Да, используем 35s"},
			},
		}}},
	}
	facade := &fakeDeskChatFacade{}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	if err := bridge.NotifyActionCard(ctx, ChatActionCard{ID: 88, TaskKey: "VRN-1296", Title: "Публичная карточка", Confidentiality: "public"}, "live"); err != nil {
		t.Fatalf("NotifyActionCard(public): %v", err)
	}
	if err := bridge.NotifyActionCard(ctx, ChatActionCard{ID: 89, TaskKey: "VRN-1296", Title: "Приватная карточка", Confidentiality: "private"}, "live"); err != nil {
		t.Fatalf("NotifyActionCard(private): %v", err)
	}
	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("PollOnce(quick answer) = (%d, %v), want (1, nil)", n, err)
	}
	if len(client.notifications) != 1 || client.notifications[0].Event.Attributes["review_id"] != "card:88" {
		t.Fatalf("notifs = %+v, want only public card:88", client.notifications)
	}
	if client.notifications[0].Event.Attributes["gate_level"] != "CARD" {
		t.Fatalf("gate_level = %q, want CARD", client.notifications[0].Event.Attributes["gate_level"])
	}
	if len(client.replies) != 1 || !strings.Contains(client.replies[0].Text, "77") {
		t.Fatalf("quick answer reply = %+v", client.replies)
	}
	if len(facade.answers) != 1 || facade.answers[0] != "#77=Да, используем 35s" {
		t.Fatalf("answers = %+v, want [#77=Да, используем 35s]", facade.answers)
	}
	if len(facade.prompts) != 0 {
		t.Fatalf("quick answer must not forward to coordinator prompt: %v", facade.prompts)
	}
	if btns := BuildChatActionCardButtons(88); len(btns) != 1 || len(btns[0]) != 2 || btns[0][0].ActionData != "c:88:approve" {
		t.Fatalf("unexpected BuildChatActionCardButtons(88): %+v", btns)
	}
	if btns := BuildChatActionCardButtons(0); btns != nil {
		t.Fatalf("expected nil buttons for non-positive cardID, got %+v", btns)
	}
}

type capturingChatNotifyRPC struct {
	mu       sync.Mutex
	methods  []string
	payloads [][]byte
}

func (c *capturingChatNotifyRPC) Call(_ context.Context, method string, params, out any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.methods = append(c.methods, method)
	c.payloads = append(c.payloads, raw)
	seq := len(c.payloads)
	c.mu.Unlock()
	if resp, ok := out.(*pluginapi.NotifySendResult); ok {
		*resp = pluginapi.NotifySendResult{Delivered: true, MessageID: fmt.Sprintf("chat-%d", seq), Provider: DefaultTelegramPluginID}
	}
	return nil
}

func decodeStrictFlatNotify(t *testing.T, raw []byte) pluginapi.NotifySendParams {
	t.Helper()
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("unmarshal raw notify payload: %v (%s)", err, string(raw))
	}
	if _, hasEvent := top["event"]; !hasEvent {
		t.Fatalf("notify/send payload missing canonical event envelope: %s", string(raw))
	}
	var params pluginapi.NotifySendParams
	if err := json.Unmarshal(raw, &params); err != nil {
		t.Fatalf("decode NotifySendParams failed: %v (%s)", err, string(raw))
	}
	return params
}

func TestTelegramBridgeRealRegistryNotifySend(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	manifest := testTelegramManifest()
	pluginsDir, binPath := setupTestPluginFixtureWithManifest(t, "telegram", DefaultTelegramPluginID, manifest)
	reg, err := plugins.NewRegistry(plugins.RegistryOptions{
		Discover:    plugins.DiscoverOptions{UserDir: pluginsDir},
		ScratchRoot: t.TempDir(),
		ProjectID:   "proj-chat-notify",
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	defer func() { _ = reg.Shutdown(context.Background()) }()

	binSHA, err := plugins.ComputeFileSHA256(binPath)
	if err != nil {
		t.Fatalf("ComputeFileSHA256: %v", err)
	}
	toolSHA, err := plugins.ComputeToolSchemaSHA256(manifest)
	if err != nil {
		t.Fatalf("ComputeToolSchemaSHA256: %v", err)
	}
	permSHA, err := plugins.ComputePermissionsDigest(manifest.Permissions)
	if err != nil {
		t.Fatalf("ComputePermissionsDigest: %v", err)
	}
	if err := reg.Trust(DefaultTelegramPluginID, plugins.TrustPin{
		PluginID: DefaultTelegramPluginID, Version: manifest.Version,
		BinarySHA256: binSHA, ToolSchemaSHA256: toolSHA, PermissionsDigest: permSHA,
	}); err != nil {
		t.Fatalf("reg.Trust: %v", err)
	}
	if err := reg.Enable(DefaultTelegramPluginID); err != nil {
		t.Fatalf("reg.Enable: %v", err)
	}

	rpc := &capturingChatNotifyRPC{}
	client := NewRegistryChatClient(reg, rpc)
	bridge := newTestChatBridgeCustom(t, client, &fakeDeskChatFacade{}, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	if err := bridge.NotifyActionCard(ctx, ChatActionCard{
		ID: 42, Kind: "dispatch_batch", RiskLevel: "medium", TaskKey: "VRN-1301", Part: "R2",
		Title: "Починить notify/send", Summary: "Детали карточки", Confidentiality: "public",
	}, "live"); err != nil {
		t.Fatalf("NotifyActionCard with real Registry: %v", err)
	}
	if err := bridge.Notify(ctx, pluginapi.NotifyEvent{
		Kind: pluginapi.NotifyEventDecisionBlocked, Priority: pluginapi.NotifyPriorityP1,
		RiskLevel: pluginapi.NotifyRiskHigh, TaskKey: "VRN-1301", DedupeKey: "review:55:120",
		Title: "Приёмка R2", Summary: "Готово к ревью",
		Attributes: map[string]string{"gate_level": "A2", "review_id": "55", "rev": "120", "chat_type": "private"},
	}, "public"); err != nil {
		t.Fatalf("Notify review with real Registry: %v", err)
	}
	if err := bridge.NotifyActionCard(ctx, ChatActionCard{
		ID: 43, TaskKey: "VRN-1301", Title: "Секрет", Confidentiality: "private",
	}, "live"); err != nil {
		t.Fatalf("NotifyActionCard(private): %v", err)
	}
	if err := bridge.NotifyActionCard(ctx, ChatActionCard{
		ID: 44, TaskKey: "VRN-1301", Title: "leak=" + syntheticTestSecret(), Confidentiality: "public",
	}, "live"); !errors.Is(err, plugins.ErrOutboundSecretBlocked) {
		t.Fatalf("NotifyActionCard(secret) err = %v, want ErrOutboundSecretBlocked", err)
	}

	rpc.mu.Lock()
	methods, payloads := slices.Clone(rpc.methods), slices.Clone(rpc.payloads)
	rpc.mu.Unlock()
	if !slices.Equal(methods, []string{pluginapi.MethodNotifySend, pluginapi.MethodNotifySend}) {
		t.Fatalf("rpc methods = %v, want 2x %s", methods, pluginapi.MethodNotifySend)
	}
	cardParams := decodeStrictFlatNotify(t, payloads[0])
	if cardParams.Event.Kind != pluginapi.NotifyEventDecisionBlocked || cardParams.Event.Attributes["gate_level"] != "CARD" ||
		cardParams.Event.Attributes["review_id"] != "card:42" || cardParams.Event.TaskKey != "VRN-1301" {
		t.Fatalf("unexpected card NotifySendParams: %+v", cardParams)
	}
	revParams := decodeStrictFlatNotify(t, payloads[1])
	if revParams.Event.Attributes["gate_level"] != "A2" || revParams.Event.Attributes["review_id"] != "55" ||
		revParams.Event.Attributes["rev"] != "120" || revParams.Event.Summary != "Готово к ревью" {
		t.Fatalf("unexpected review NotifySendParams: %+v", revParams)
	}
}

func TestTelegramActionCardNoDupSummaryAndDynamicRisk(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeChatPluginClient{}
	bridge := newTestChatBridgeCustom(t, client, &fakeDeskChatFacade{}, plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	cases := []struct {
		card        ChatActionCard
		wantPrio    pluginapi.NotifyPriority
		wantRisk    pluginapi.NotifyRiskLevel
		wantSummary string
	}{
		{
			card:     ChatActionCard{ID: 1, RiskLevel: "low", TaskKey: "VRN-1301", Title: "Запустить R2", Summary: ""},
			wantPrio: pluginapi.NotifyPriorityP2, wantRisk: pluginapi.NotifyRiskLow, wantSummary: "",
		},
		{
			card:     ChatActionCard{ID: 2, RiskLevel: "medium", TaskKey: "VRN-1301", Title: "Слить ветку", Summary: "краткое"},
			wantPrio: pluginapi.NotifyPriorityP1, wantRisk: pluginapi.NotifyRiskMedium, wantSummary: "краткое",
		},
		{
			card:     ChatActionCard{ID: 3, RiskLevel: "high", TaskKey: "VRN-1301", Title: "Срочный фикс", Summary: "Нужно подтверждение"},
			wantPrio: pluginapi.NotifyPriorityP1, wantRisk: pluginapi.NotifyRiskHigh, wantSummary: "Нужно подтверждение",
		},
		{
			card:     ChatActionCard{ID: 4, RiskLevel: "critical", TaskKey: "VRN-1301", Title: "Авария"},
			wantPrio: pluginapi.NotifyPriorityP0, wantRisk: pluginapi.NotifyRiskHigh, wantSummary: "",
		},
		{
			card:     ChatActionCard{ID: 5, RiskLevel: "", TaskKey: "VRN-1301", Summary: "Только краткое описание"},
			wantPrio: pluginapi.NotifyPriorityP2, wantRisk: "", wantSummary: "Только краткое описание",
		},
	}
	for _, tc := range cases {
		if err := bridge.NotifyActionCard(ctx, tc.card, "test"); err != nil {
			t.Fatalf("NotifyActionCard(#%d): %v", tc.card.ID, err)
		}
	}
	for i, conf := range []string{"private", "PRIVATE", "pri\u200Bvate", "confidential"} {
		if err := bridge.NotifyActionCard(ctx, ChatActionCard{
			ID: int64(100 + i), TaskKey: "VRN-1301", Title: "Скрытая карточка", Confidentiality: conf,
		}, "priv"); err != nil {
			t.Fatalf("NotifyActionCard(%q): %v", conf, err)
		}
	}

	if len(client.notifications) != len(cases) {
		t.Fatalf("delivered notifs = %d, want %d", len(client.notifications), len(cases))
	}
	for i, tc := range cases {
		ev := client.notifications[i].Event
		if ev.Priority != tc.wantPrio || ev.RiskLevel != tc.wantRisk || ev.Summary != tc.wantSummary {
			t.Fatalf("card #%d got (prio=%q risk=%q summary=%q), want (%q, %q, %q)",
				tc.card.ID, ev.Priority, ev.RiskLevel, ev.Summary, tc.wantPrio, tc.wantRisk, tc.wantSummary)
		}
	}
}

func TestTelegramPendingCompactHTMLEscapingAndFailClosed(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "2402",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "2401", MessageID: "601", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "pending"},
			},
		}}},
	}
	facade := &fakeDeskChatFacade{
		pendingItems: []ChatPendingItem{
			{GateLevel: "A3", TaskKey: "VRN-1301", Part: "R2", Title: "Блокер alert", QuestionID: "9", Confidentiality: "public"},
			{GateLevel: "A3", TaskKey: "VRN-9001", Title: "Скрытый A3", QuestionID: "10", Confidentiality: "pri\u200Bvate"},
			{GateLevel: "A2", TaskKey: "VRN-1302", Part: "R1", Title: "Ревью 1 & ok", ReviewID: 71, Rev: 12, Confidentiality: "public"},
			{GateLevel: "A2", TaskKey: "VRN-9002", Title: "Скрытый A2", ReviewID: 72, Rev: 12, Confidentiality: "confidential"},
			{GateLevel: "A1", TaskKey: "VRN-1303", Title: "Вопрос A & B?", QuestionID: "81", Confidentiality: "public"},
			{GateLevel: "A1", TaskKey: "VRN-9003", Title: "Скрытый A1", QuestionID: "82", Confidentiality: "private"},
		},
		pendingCards: []ChatActionCard{
			{ID: 21, TaskKey: "VRN-1301", Part: "R2", Title: "Карточка safe", Confidentiality: "public"},
			{ID: 22, TaskKey: "VRN-9004", Title: "Скрытая карточка", Confidentiality: "pri\u200Bvate"},
		},
	}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("PollOnce = (%d, %v), want (1, nil)", n, err)
	}
	if len(client.replies) != 1 || len(client.notifications) != 0 {
		t.Fatalf("got replies=%d notifs=%d, want 1 compact Markdown reply and 0 notify pushes", len(client.replies), len(client.notifications))
	}
	if client.replies[0].Format != pluginapi.ChatFormatMarkdown {
		t.Fatalf("Format = %q, want %q", client.replies[0].Format, pluginapi.ChatFormatMarkdown)
	}
	txt := client.replies[0].Text
	assertNoHTMLTags(t, "pending", txt)
	for _, want := range []string{
		"**Ожидают решения (4)**",
		"Карточка safe",
		"Блокер alert",
		"Ревью 1 & ok",
		"Вопрос A & B?",
	} {
		if !strings.Contains(txt, want) {
			t.Fatalf("/pending Markdown missing %q:\n%s", want, txt)
		}
	}
	for _, forbidden := range []string{"VRN-9001", "VRN-9002", "VRN-9003", "VRN-9004", "Скрытый", "Скрытая"} {
		if strings.Contains(txt, forbidden) {
			t.Fatalf("/pending Markdown leaked %q:\n%s", forbidden, txt)
		}
	}
}
