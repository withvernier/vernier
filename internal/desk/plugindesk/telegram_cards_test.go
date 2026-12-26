package plugindesk

import (
	"context"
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
	// Cards must appear at the top before A2 review and A1 questions.
	idxCard11 := strings.Index(text, "[Карточка #11]")
	idxCard13 := strings.Index(text, "[Карточка #13]")
	idxReview := strings.Index(text, "review #55")
	if idxCard11 < 0 || idxCard13 < 0 || idxReview < 0 || idxCard11 > idxReview || idxCard13 > idxReview {
		t.Fatalf("cards should appear before A2 review in /pending:\n%s", text)
	}
	if strings.Contains(text, "Приватная карточка") || strings.Contains(text, "СЕКРЕТ") {
		t.Fatalf("private card leaked into /pending summary:\n%s", text)
	}
	// A1 capped to 5 newest (#108..#104 present, #101..#103 omitted).
	for _, wantID := range []string{"#108", "#107", "#106", "#105", "#104", telegramA1SwipeHint} {
		if !strings.Contains(text, wantID) {
			t.Fatalf("/pending missing %q:\n%s", wantID, text)
		}
	}
	for _, oldID := range []string{"#101", "#102", "#103"} {
		if strings.Contains(text, oldID) {
			t.Fatalf("stale A1 question %s should have been capped out:\n%s", oldID, text)
		}
	}
	// 2 public action cards + 1 public A2 review dispatched (private card dropped fail-closed).
	if len(notifs) != 3 {
		t.Fatalf("dispatched notifs = %d, want 3 (%+v)", len(notifs), notifs)
	}
	if notifs[0].Event.Kind != pluginapi.NotifyEventDecisionBlocked || notifs[0].Event.Attributes["review_id"] != "card:11" {
		t.Fatalf("unexpected card 11 notif: %+v", notifs[0].Event)
	}
	if notifs[1].Event.Kind != pluginapi.NotifyEventDecisionBlocked || notifs[1].Event.Attributes["review_id"] != "card:13" {
		t.Fatalf("unexpected card 13 notif: %+v", notifs[1].Event)
	}
	if notifs[2].Event.Attributes["review_id"] != "55" {
		t.Fatalf("unexpected review notif: %+v", notifs[2].Event)
	}
	if st := bridge.NotifyStats(); st.Sent != 3 {
		t.Fatalf("NotifyStats.Sent = %d, want 3", st.Sent)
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
