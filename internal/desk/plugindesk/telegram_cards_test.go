package plugindesk

import (
	"bytes"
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

	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type recordedCardDecision struct {
	cardID   int64
	decision string
}

type fakeTelegramCardActions struct {
	fakeTelegramExtendedActions
	cardMu        sync.Mutex
	cards         []TelegramActionCard
	cardsErr      error
	decideReply   string
	decideErr     error
	cardDecisions []recordedCardDecision
}

func (a *fakeTelegramCardActions) ListPendingCards(_ context.Context) ([]TelegramActionCard, error) {
	a.cardMu.Lock()
	defer a.cardMu.Unlock()
	if a.cardsErr != nil {
		return nil, a.cardsErr
	}
	return slices.Clone(a.cards), nil
}

func (a *fakeTelegramCardActions) DecideActionCard(_ context.Context, cardID int64, decision string) (string, error) {
	a.cardMu.Lock()
	defer a.cardMu.Unlock()
	if a.decideErr != nil {
		return "", a.decideErr
	}
	a.cardDecisions = append(a.cardDecisions, recordedCardDecision{cardID: cardID, decision: decision})
	return a.decideReply, nil
}

func (a *fakeTelegramCardActions) snapshotCardDecisions() []recordedCardDecision {
	a.cardMu.Lock()
	defer a.cardMu.Unlock()
	return slices.Clone(a.cardDecisions)
}

func TestTelegramPendingCardsCapA1AndSwipeHint(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeTelegramExtendedClient{
		fakeTelegramPluginClient: fakeTelegramPluginClient{
			batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
				NextOffset: 2002,
				Events: []TelegramInboundEvent{
					{Kind: "command", UpdateID: 2001, MessageID: 201, UserID: "86481605", ChatID: "86481605", Command: "pending"},
				},
			}}},
		},
	}
	pendingItems := []TelegramPendingItem{
		{GateLevel: "A2", Kind: "result", TaskKey: "VRN-1295", Part: "R1", Title: "Приёмка R1", ReviewID: 55, Rev: 120, Confidentiality: "public"},
	}
	for i := 1; i <= 8; i++ {
		pendingItems = append(pendingItems, TelegramPendingItem{
			GateLevel:       "A1",
			Kind:            "question",
			TaskKey:         fmt.Sprintf("VRN-%d", 1200+i),
			Title:           fmt.Sprintf("Вопрос #%d", i),
			QuestionID:      fmt.Sprintf("%d", 100+i),
			Rev:             120,
			Confidentiality: "public",
		})
	}
	actions := &fakeTelegramCardActions{
		fakeTelegramExtendedActions: fakeTelegramExtendedActions{mode: "armed", pending: pendingItems},
		cards: []TelegramActionCard{
			{ID: 11, Kind: "unblock_conflict", RiskLevel: "medium", TaskKey: "VRN-1295", Part: "R1", Title: "Слить work/vrn-1295-r1 в main", Summary: "Готово к слиянию", Confidentiality: "public"},
			{ID: 12, Kind: "dispatch_batch", RiskLevel: "high", Title: "Приватная карточка", Summary: "СЕКРЕТ", Confidentiality: "private"},
			{ID: 13, Kind: "dispatch_batch", RiskLevel: "low", Title: "Запустить 2 совместимые части", Summary: "VRN-1296 R1 + R2", Confidentiality: "public"},
		},
	}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("PollOnce = (%d, %v), want (1, nil)", n, err)
	}
	replies, notifs, _ := client.snapshot()
	if len(replies) != 1 {
		t.Fatalf("replies = %d, want 1", len(replies))
	}
	text := replies[0].Text
	if replies[0].ParseMode != telegramParseModeHTML {
		t.Fatalf("/pending ParseMode = %q, want %q", replies[0].ParseMode, telegramParseModeHTML)
	}
	// Cards must appear at the top before A2 review and A1 questions.
	idxCard11 := strings.Index(text, "<b>Карточка #11</b>")
	idxCard13 := strings.Index(text, "<b>Карточка #13</b>")
	idxReview := strings.Index(text, "review #55")
	if idxCard11 < 0 || idxCard13 < 0 || idxReview < 0 || idxCard11 > idxReview || idxCard13 > idxReview {
		t.Fatalf("cards should appear before A2 review in /pending:\n%s", text)
	}
	if strings.Contains(text, "Приватная карточка") || strings.Contains(text, "СЕКРЕТ") {
		t.Fatalf("private card leaked into /pending summary:\n%s", text)
	}
	// A1 capped to 5 newest (#108..#104 present, #101..#103 omitted).
	for _, wantID := range []string{"#108", "#107", "#106", "#105", "#104", "показаны 5 из 8", telegramA1SwipeHint} {
		if !strings.Contains(text, wantID) {
			t.Fatalf("/pending missing %q:\n%s", wantID, text)
		}
	}
	for _, oldID := range []string{"#101", "#102", "#103"} {
		if strings.Contains(text, oldID) {
			t.Fatalf("stale A1 question %s should have been capped out:\n%s", oldID, text)
		}
	}
	// Single compact HTML reply with ZERO N+1 notify/send storm.
	if len(notifs) != 0 {
		t.Fatalf("dispatched notifs = %d, want 0 (no N+1 storm): %+v", len(notifs), notifs)
	}
	if !strings.Contains(text, "<b>⚡ Карточки Координатора</b>") || !strings.Contains(text, "<b>📋 Приёмка (A2)</b>") {
		t.Fatalf("missing compact HTML section headers:\n%s", text)
	}
	if !strings.Contains(text, "<code>VRN-1295 R1</code>") {
		t.Fatalf("missing monospace task ref in card line:\n%s", text)
	}
	if strings.Contains(text, "<id>") || strings.Contains(text, "<текст>") {
		t.Fatalf("unescaped angle brackets in /pending HTML:\n%s", text)
	}
	if st := bridge.NotifyStats(); st.Sent != 0 {
		t.Fatalf("NotifyStats.Sent = %d, want 0", st.Sent)
	}
}

func TestTelegramDecideCardApproveDismissAndFailClosed(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Authorized single-user private chat with AllowRemoteDecisions=true -> succeeds.
	client := &fakeTelegramExtendedClient{
		fakeTelegramPluginClient: fakeTelegramPluginClient{
			batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
				NextOffset: 2103,
				Events: []TelegramInboundEvent{
					{Kind: "command", UpdateID: 2101, MessageID: 301, UserID: "86481605", ChatID: "86481605", Command: "decide_card", ReviewID: "42", Action: "approve", Text: "approve"},
					{Kind: "command", UpdateID: 2102, MessageID: 302, UserID: "86481605", ChatID: "86481605", Command: "decide_card", ReviewID: "43", Action: "dismiss", Text: "dismiss"},
				},
			}}},
		},
	}
	actions := &fakeTelegramCardActions{}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	if n, err := bridge.PollOnce(ctx); err != nil || n != 2 {
		t.Fatalf("PollOnce(allowed) = (%d, %v), want (2, nil)", n, err)
	}
	wantDecs := []recordedCardDecision{{cardID: 42, decision: "approve"}, {cardID: 43, decision: "dismiss"}}
	if got := actions.snapshotCardDecisions(); !slices.Equal(got, wantDecs) {
		t.Fatalf("card decisions = %+v, want %+v", got, wantDecs)
	}
	replies, _, _ := client.snapshot()
	if len(replies) != 2 || replies[0].Text != "✅ Карточка #42 принята." || replies[1].Text != "❌ Карточка #43 отклонена." {
		t.Fatalf("unexpected decide_card replies: %+v", replies)
	}

	// 2. Fail-closed when AllowRemoteDecisions=false, multi-user, or group chat.
	failCases := []struct {
		name   string
		policy plugins.IngressPolicy
		chatID string
	}{
		{
			name:   "remote_decisions_disabled",
			policy: plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: false},
			chatID: "86481605",
		},
		{
			name:   "multi_user_policy",
			policy: plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true, "999": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: true},
			chatID: "86481605",
		},
		{
			name:   "group_chat",
			policy: plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "-100555", AllowRemoteDecisions: true},
			chatID: "-100555",
		},
	}
	for i, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeTelegramExtendedClient{
				fakeTelegramPluginClient: fakeTelegramPluginClient{
					batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
						NextOffset: int64(2200 + i),
						Events: []TelegramInboundEvent{
							{Kind: "command", UpdateID: int64(2200 + i), MessageID: 400, UserID: "86481605", ChatID: tc.chatID, Command: "decide_card", ReviewID: "99", Action: "approve", Text: "approve"},
						},
					}}},
				},
			}
			fa := &fakeTelegramCardActions{}
			fb := newTestTelegramBridge(t, fc, fa, tc.policy, pluginapi.NotifyRedactionSummary)
			if n, err := fb.PollOnce(ctx); err != nil || n != 0 {
				t.Fatalf("PollOnce(%s) = (%d, %v), want (0, nil)", tc.name, n, err)
			}
			if got := fa.snapshotCardDecisions(); len(got) != 0 {
				t.Fatalf("fail-closed %s must not execute card decision: %+v", tc.name, got)
			}
			r, _, _ := fc.snapshot()
			if len(r) != 0 {
				t.Fatalf("fail-closed %s must not reply: %+v", tc.name, r)
			}
		})
	}
}

func TestTelegramNotifyActionCardIFCAndQuickAnswer(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeTelegramExtendedClient{
		fakeTelegramPluginClient: fakeTelegramPluginClient{
			batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
				NextOffset: 2302,
				Events: []TelegramInboundEvent{
					{Kind: "coordinator_chat", UpdateID: 2301, MessageID: 501, UserID: "86481605", ChatID: "86481605", Text: "ответ #77 Да, используем 35s"},
				},
			}}},
		},
	}
	actions := &fakeTelegramCardActions{}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	if err := bridge.NotifyActionCard(ctx, TelegramActionCard{ID: 88, TaskKey: "VRN-1296", Title: "Публичная карточка", Confidentiality: "public"}, "live"); err != nil {
		t.Fatalf("NotifyActionCard(public): %v", err)
	}
	if err := bridge.NotifyActionCard(ctx, TelegramActionCard{ID: 89, TaskKey: "VRN-1296", Title: "Приватная карточка", Confidentiality: "private"}, "live"); err != nil {
		t.Fatalf("NotifyActionCard(private): %v", err)
	}
	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("PollOnce(quick answer) = (%d, %v), want (1, nil)", n, err)
	}
	replies, notifs, _ := client.snapshot()
	if len(notifs) != 1 || notifs[0].Event.Attributes["review_id"] != "card:88" {
		t.Fatalf("notifs = %+v, want only public card:88", notifs)
	}
	if len(replies) != 1 || !strings.Contains(replies[0].Text, "77") {
		t.Fatalf("quick answer reply = %+v", replies)
	}
	actions.mu.Lock()
	defer actions.mu.Unlock()
	if len(actions.answers) != 1 || actions.answers[0] != (fakeAnswerCall{questionID: "77", text: "Да, используем 35s"}) {
		t.Fatalf("answers = %+v, want [{questionID:77 text:Да, используем 35s}]", actions.answers)
	}
	if len(actions.prompts) != 0 {
		t.Fatalf("quick answer must not forward to coordinator prompt: %v", actions.prompts)
	}
}

type capturingNotifyRPC struct {
	mu       sync.Mutex
	methods  []string
	payloads [][]byte
}

func (c *capturingNotifyRPC) Call(_ context.Context, method string, params, out any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.methods = append(c.methods, method)
	c.payloads = append(c.payloads, raw)
	seq := len(c.payloads)
	c.mu.Unlock()
	if resp, ok := out.(*telegramPluginNotifyResp); ok {
		*resp = telegramPluginNotifyResp{Status: "delivered", ExternalID: fmt.Sprintf("tg-%d", seq)}
	}
	return nil
}

func decodeStrictFlatNotify(t *testing.T, raw []byte) telegramFlatNotifyEvent {
	t.Helper()
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("unmarshal raw notify payload: %v (%s)", err, string(raw))
	}
	if _, wrapped := top["event"]; wrapped {
		t.Fatalf("notify/send payload must be flat, got wrapped event envelope: %s", string(raw))
	}
	var flat telegramFlatNotifyEvent
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&flat); err != nil {
		t.Fatalf("strict flat notify decode failed: %v (%s)", err, string(raw))
	}
	return flat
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
		ProjectID:   "proj-tg-flat",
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

	rpc := &capturingNotifyRPC{}
	client := NewRegistryTelegramClient(reg, rpc)
	bridge := newTestTelegramBridge(t, client, &fakeTelegramCardActions{}, plugins.IngressPolicy{
		AllowedUsers:         map[string]bool{"86481605": true},
		AllowedChannelID:     "86481605",
		AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	if err := bridge.NotifyActionCard(ctx, TelegramActionCard{
		ID: 42, Kind: "dispatch_batch", RiskLevel: "medium", TaskKey: "VRN-1301", Part: "R2",
		Title: "Починить notify/send", Summary: "Починить notify/send", Confidentiality: "public",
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
	// Private card and secret payload must fail closed before RPC.
	if err := bridge.NotifyActionCard(ctx, TelegramActionCard{
		ID: 43, TaskKey: "VRN-1301", Title: "Секрет", Confidentiality: "private",
	}, "live"); err != nil {
		t.Fatalf("NotifyActionCard(private): %v", err)
	}
	if err := bridge.NotifyActionCard(ctx, TelegramActionCard{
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
	cardFlat := decodeStrictFlatNotify(t, payloads[0])
	if cardFlat.EventType != string(pluginapi.NotifyEventDecisionBlocked) || cardFlat.GateLevel != "CARD" ||
		cardFlat.ReviewID != "card:42" || cardFlat.ChatType != "private" || cardFlat.TaskKey != "VRN-1301" || cardFlat.Summary != "" {
		t.Fatalf("unexpected flat card payload: %+v", cardFlat)
	}
	revFlat := decodeStrictFlatNotify(t, payloads[1])
	if revFlat.EventType != string(pluginapi.NotifyEventDecisionBlocked) || revFlat.GateLevel != "A2" ||
		revFlat.ReviewID != "55" || revFlat.Rev != 120 || revFlat.ChatType != "private" || revFlat.Summary != "Готово к ревью" {
		t.Fatalf("unexpected flat review payload: %+v", revFlat)
	}
}

func TestTelegramActionCardNoDupSummaryAndDynamicRisk(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client := &fakeTelegramExtendedClient{}
	bridge := newTestTelegramBridge(t, client, &fakeTelegramCardActions{}, plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	cases := []struct {
		card        TelegramActionCard
		wantPrio    pluginapi.NotifyPriority
		wantRisk    pluginapi.NotifyRiskLevel
		wantSummary string
	}{
		{
			card:     TelegramActionCard{ID: 1, RiskLevel: "low", TaskKey: "VRN-1301", Title: "Запустить R2", Summary: ""},
			wantPrio: pluginapi.NotifyPriorityP2, wantRisk: pluginapi.NotifyRiskLow, wantSummary: "",
		},
		{
			card:     TelegramActionCard{ID: 2, RiskLevel: "medium", TaskKey: "VRN-1301", Title: "Слить ветку", Summary: "  слить   ветку "},
			wantPrio: pluginapi.NotifyPriorityP1, wantRisk: pluginapi.NotifyRiskMedium, wantSummary: "",
		},
		{
			card:     TelegramActionCard{ID: 3, RiskLevel: "high", TaskKey: "VRN-1301", Title: "Срочный фикс", Summary: "Нужно подтверждение"},
			wantPrio: pluginapi.NotifyPriorityP1, wantRisk: pluginapi.NotifyRiskHigh, wantSummary: "Нужно подтверждение",
		},
		{
			card:     TelegramActionCard{ID: 4, RiskLevel: "critical", TaskKey: "VRN-1301", Title: "Авария"},
			wantPrio: pluginapi.NotifyPriorityP0, wantRisk: pluginapi.NotifyRiskHigh, wantSummary: "",
		},
		{
			card:     TelegramActionCard{ID: 5, RiskLevel: "", TaskKey: "VRN-1301", Summary: "Только краткое описание"},
			wantPrio: pluginapi.NotifyPriorityP2, wantRisk: "", wantSummary: "",
		},
	}
	for _, tc := range cases {
		if err := bridge.NotifyActionCard(ctx, tc.card, "test"); err != nil {
			t.Fatalf("NotifyActionCard(#%d): %v", tc.card.ID, err)
		}
	}
	// Fail-closed privacy checks (including zero-width obfuscation and non-public labels).
	for i, conf := range []string{"private", "PRIVATE", "pri\u200Bvate", "confidential"} {
		if err := bridge.NotifyActionCard(ctx, TelegramActionCard{
			ID: int64(100 + i), TaskKey: "VRN-1301", Title: "Скрытая карточка", Confidentiality: conf,
		}, "priv"); err != nil {
			t.Fatalf("NotifyActionCard(%q): %v", conf, err)
		}
	}

	_, notifs, _ := client.snapshot()
	if len(notifs) != len(cases) {
		t.Fatalf("delivered notifs = %d, want %d", len(notifs), len(cases))
	}
	for i, tc := range cases {
		ev := notifs[i].Event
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

	client := &fakeTelegramExtendedClient{
		fakeTelegramPluginClient: fakeTelegramPluginClient{
			batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
				NextOffset: 2402,
				Events: []TelegramInboundEvent{
					{Kind: "command", UpdateID: 2401, MessageID: 601, UserID: "86481605", ChatID: "86481605", Command: "pending"},
				},
			}}},
		},
	}
	actions := &fakeTelegramCardActions{
		fakeTelegramExtendedActions: fakeTelegramExtendedActions{
			mode: "armed",
			pending: []TelegramPendingItem{
				{GateLevel: "A3", TaskKey: "VRN-1301", Part: "R2", Title: "Блокер <script> & alert", QuestionID: "9", Confidentiality: "public"},
				{GateLevel: "A3", TaskKey: "VRN-9001", Title: "Скрытый A3", QuestionID: "10", Confidentiality: "pri\u200Bvate"},
				{GateLevel: "A2", TaskKey: "VRN-1302", Part: "R1", Title: "Ревью 1 < 2 & ok", ReviewID: 71, Rev: 12, Confidentiality: "public"},
				{GateLevel: "A2", TaskKey: "VRN-9002", Title: "Скрытый A2", ReviewID: 72, Rev: 12, Confidentiality: "confidential"},
				{GateLevel: "A1", TaskKey: "VRN-1303", Title: "Вопрос A & B > C?", QuestionID: "81", Confidentiality: "public"},
				{GateLevel: "A1", TaskKey: "VRN-9003", Title: "Скрытый A1", QuestionID: "82", Confidentiality: "private"},
			},
		},
		cards: []TelegramActionCard{
			{ID: 21, TaskKey: "VRN-1301", Part: "R2", Title: "Карточка <b>raw</b> & safe", Confidentiality: "public"},
			{ID: 22, TaskKey: "VRN-9004", Title: "Скрытая карточка", Confidentiality: "pri\u200Bvate"},
		},
	}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("PollOnce = (%d, %v), want (1, nil)", n, err)
	}
	replies, notifs, _ := client.snapshot()
	if len(replies) != 1 || len(notifs) != 0 {
		t.Fatalf("got replies=%d notifs=%d, want 1 compact HTML reply and 0 notify pushes", len(replies), len(notifs))
	}
	if replies[0].ParseMode != telegramParseModeHTML {
		t.Fatalf("ParseMode = %q, want %q", replies[0].ParseMode, telegramParseModeHTML)
	}
	txt := replies[0].Text
	for _, want := range []string{
		"<b>Ожидают решения (4)</b>",
		"Карточка &lt;b&gt;raw&lt;/b&gt; &amp; safe",
		"Блокер &lt;script&gt; &amp; alert",
		"Ревью 1 &lt; 2 &amp; ok",
		"Вопрос A &amp; B &gt; C?",
	} {
		if !strings.Contains(txt, want) {
			t.Fatalf("/pending HTML missing %q:\n%s", want, txt)
		}
	}
	for _, forbidden := range []string{"VRN-9001", "VRN-9002", "VRN-9003", "VRN-9004", "Скрытый", "Скрытая", "<script>"} {
		if strings.Contains(txt, forbidden) {
			t.Fatalf("/pending HTML leaked %q:\n%s", forbidden, txt)
		}
	}
}
