package plugindesk

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"vernier/internal/coordinator"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

func newTestCardChatBridge(t *testing.T, client *fakeChatPluginClient, budget coordinator.BudgetConfig, now time.Time) *ChatBridge {
	t.Helper()
	b, err := NewChatBridge(client, &fakeDeskChatFacade{}, ChatBridgeConfig{
		PluginID:     "telegram",
		Policy:       plugins.IngressPolicy{AllowedUsers: map[string]bool{"101": true}, AllowedChannelID: "chat-1"},
		NotifyBudget: budget,
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	return b
}

func captureSlogWarnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestChatBridgeNotifyActionCardGateDecisionFormatAndDedupe(t *testing.T) {
	now := time.Date(2026, 12, 29, 6, 0, 0, 0, time.UTC)
	client := &fakeChatPluginClient{}
	b := newTestCardChatBridge(t, client, coordinator.BudgetConfig{Now: func() time.Time { return now }}, now)
	logs := captureSlogWarnings(t)

	card := ChatActionCard{
		ID:              42,
		Kind:            "gate_decision",
		RiskLevel:       "high",
		TaskKey:         "VRN-1391",
		Part:            "R1",
		Title:           "Утвердить план миграции",
		Summary:         "Проверить совместимость схемы перед запуском.",
		Confidentiality: "public",
	}
	if err := b.NotifyActionCard(context.Background(), card, "live"); err != nil {
		t.Fatalf("NotifyActionCard: %v", err)
	}
	if len(client.notifications) != 1 {
		t.Fatalf("notifications len = %d, want 1", len(client.notifications))
	}
	ev := client.notifications[0].Event
	if err := ev.Validate(); err != nil {
		t.Fatalf("ev.Validate(): %v", err)
	}
	if want := "[Карточка #42] VRN-1391 R1 — Утвердить план миграции"; ev.Title != want {
		t.Fatalf("Title = %q, want %q", ev.Title, want)
	}
	if ev.TaskKey != "VRN-1391" {
		t.Fatalf("TaskKey = %q, want VRN-1391", ev.TaskKey)
	}
	if ev.DedupeKey != "card:42:live" {
		t.Fatalf("DedupeKey = %q, want card:42:live", ev.DedupeKey)
	}
	if ev.Priority != pluginapi.NotifyPriorityP1 || ev.RiskLevel != pluginapi.NotifyRiskHigh {
		t.Fatalf("Priority/RiskLevel = %s/%s, want P1/high", ev.Priority, ev.RiskLevel)
	}
	if ev.Attributes["gate_level"] != "CARD" || ev.Attributes["review_id"] != "card:42" || ev.Attributes["card_kind"] != "gate_decision" {
		t.Fatalf("Attributes = %#v", ev.Attributes)
	}
	if logs.Len() != 0 {
		t.Fatalf("unexpected warn log on sent card: %s", logs.String())
	}
}

func TestChatBridgeNotifyActionCardPrivateFailClosed(t *testing.T) {
	now := time.Date(2026, 12, 29, 6, 0, 0, 0, time.UTC)
	client := &fakeChatPluginClient{}
	b := newTestCardChatBridge(t, client, coordinator.BudgetConfig{Now: func() time.Time { return now }}, now)
	logs := captureSlogWarnings(t)

	cases := []ChatActionCard{
		{ID: 10, Kind: "gate_decision", TaskKey: "VRN-10", Title: "Private", Confidentiality: "private"},
		{ID: 11, Kind: "gate_decision", TaskKey: "VRN-11", Title: "Mixed case private", Confidentiality: " Private "},
		{ID: 12, Kind: "gate_decision", TaskKey: "VRN-12", Title: "Unknown visibility", Confidentiality: "restricted"},
		{ID: 0, Kind: "gate_decision", TaskKey: "VRN-13", Title: "Zero ID", Confidentiality: "public"},
	}
	for _, card := range cases {
		if err := b.NotifyActionCard(context.Background(), card, "live"); err != nil {
			t.Fatalf("NotifyActionCard(%d): %v", card.ID, err)
		}
	}
	if len(client.notifications) != 0 {
		t.Fatalf("private/invalid cards leaked: %d notifications", len(client.notifications))
	}
	if st := b.NotifyStats(); st.Sent != 0 || st.SuppressedCooldown != 0 || st.DeferredDigest != 0 || st.BlockedSecret != 0 || st.RejectedInvalid != 0 {
		t.Fatalf("private cards affected stats: %+v", st)
	}
	if logs.Len() != 0 {
		t.Fatalf("private cards leaked into warn logs: %s", logs.String())
	}
}

func TestChatBridgeNotifyActionCardClampsTitleAndSummaryToValidateLimits(t *testing.T) {
	now := time.Date(2026, 12, 29, 6, 0, 0, 0, time.UTC)
	client := &fakeChatPluginClient{}
	b := newTestCardChatBridge(t, client, coordinator.BudgetConfig{Now: func() time.Time { return now }}, now)

	longTask := strings.Repeat("VRN", 30) // 90 runes > 64
	longPart := strings.Repeat("P", 50)   // 50 runes > 32
	longTitle := "Заголовок\nс переносом " + strings.Repeat("Ж", 320)
	longSummary := "Первая строка\r\nВторая\x00 строка\n" + strings.Repeat("Я", pluginapi.MaxNotifySummaryRunes+300)
	longSuffix := "live\n" + strings.Repeat("s", 200)

	card := ChatActionCard{
		ID:              987654321,
		Kind:            "proposal_review",
		RiskLevel:       "medium",
		TaskKey:         longTask,
		Part:            longPart,
		Title:           longTitle,
		Summary:         longSummary,
		Confidentiality: "public",
	}
	if err := b.NotifyActionCard(context.Background(), card, longSuffix); err != nil {
		t.Fatalf("NotifyActionCard(long fields): %v", err)
	}
	if len(client.notifications) != 1 {
		t.Fatalf("notifications len = %d, want 1", len(client.notifications))
	}
	ev := client.notifications[0].Event
	if err := ev.Validate(); err != nil {
		t.Fatalf("clamped event failed Validate(): %v", err)
	}
	if !strings.HasPrefix(ev.Title, "[Карточка #987654321] ") {
		t.Fatalf("Title lost card prefix: %q", ev.Title)
	}
	if n := utf8.RuneCountInString(ev.Title); n > pluginapi.MaxNotifyTitleRunes {
		t.Fatalf("Title rune count = %d, want <= %d", n, pluginapi.MaxNotifyTitleRunes)
	}
	if n := utf8.RuneCountInString(ev.Summary); n > pluginapi.MaxNotifySummaryRunes {
		t.Fatalf("Summary rune count = %d, want <= %d", n, pluginapi.MaxNotifySummaryRunes)
	}
	if !strings.Contains(ev.Summary, "\n") || strings.ContainsRune(ev.Summary, '\x00') || strings.ContainsRune(ev.Summary, '\r') {
		t.Fatalf("Summary normalization broken: %q", ev.Summary)
	}
	if n := utf8.RuneCountInString(ev.TaskKey); n > chatNotifyTaskKeyMaxRunes {
		t.Fatalf("TaskKey rune count = %d, want <= %d", n, chatNotifyTaskKeyMaxRunes)
	}
	if n := utf8.RuneCountInString(ev.DedupeKey); n > chatNotifyDedupeKeyMaxRunes {
		t.Fatalf("DedupeKey rune count = %d, want <= %d", n, chatNotifyDedupeKeyMaxRunes)
	}
}

func TestChatBridgeNotifyActionCardWithoutTaskKey(t *testing.T) {
	now := time.Date(2026, 12, 29, 6, 0, 0, 0, time.UTC)
	client := &fakeChatPluginClient{}
	b := newTestCardChatBridge(t, client, coordinator.BudgetConfig{Now: func() time.Time { return now }}, now)

	cases := []struct {
		name      string
		card      ChatActionCard
		wantTitle string
	}{
		{
			name:      "title only",
			card:      ChatActionCard{ID: 101, Kind: "triage_intake", RiskLevel: "medium", Title: "Разбор нового интейка", Summary: "Детали интейка"},
			wantTitle: "[Карточка #101] Разбор нового интейка",
		},
		{
			name:      "whitespace title falls back to summary",
			card:      ChatActionCard{ID: 102, Kind: "recovery_action", RiskLevel: "high", Title: "  \n\t ", Summary: "Перезапустить зависший воркер"},
			wantTitle: "[Карточка #102] Перезапустить зависший воркер",
		},
		{
			name:      "empty title and summary",
			card:      ChatActionCard{ID: 103, Kind: "harness_improvement", RiskLevel: "high"},
			wantTitle: "[Карточка #103]",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := len(client.notifications)
			if err := b.NotifyActionCard(context.Background(), tc.card, "live"); err != nil {
				t.Fatalf("NotifyActionCard: %v", err)
			}
			if len(client.notifications) != before+1 {
				t.Fatalf("notifications len = %d, want %d", len(client.notifications), before+1)
			}
			ev := client.notifications[before].Event
			if err := ev.Validate(); err != nil {
				t.Fatalf("Validate(): %v", err)
			}
			if ev.TaskKey != "" {
				t.Fatalf("TaskKey = %q, want empty", ev.TaskKey)
			}
			if ev.Title != tc.wantTitle {
				t.Fatalf("Title = %q, want %q", ev.Title, tc.wantTitle)
			}
			msgID := client.notifications[before]
			_ = msgID
			corr, ok := b.LookupCorrelation("notif-" + string(rune('0'+before+1)))
			if !ok || corr.ReviewID != ev.Attributes["review_id"] {
				t.Fatalf("LookupCorrelation = (%+v, %v), want review_id=%s", corr, ok, ev.Attributes["review_id"])
			}
		})
	}
}

func TestChatBridgeNotifyLogsWarnOnNonSentStatuses(t *testing.T) {
	now := time.Date(2026, 12, 29, 6, 0, 0, 0, time.UTC)
	client := &fakeChatPluginClient{}
	b := newTestCardChatBridge(t, client, coordinator.BudgetConfig{
		BudgetPct:      15,
		Window:         10 * time.Minute,
		DedupeCooldown: 60 * time.Second,
		Now:            func() time.Time { return now },
	}, now)
	logs := captureSlogWarnings(t)

	// Seed 10 processed events and 2 P1 cards so budget (20% > 15%) is exceeded.
	b.RecordProcessedEvents(10)
	for _, id := range []int64{201, 202} {
		if err := b.NotifyActionCard(context.Background(), ChatActionCard{ID: id, RiskLevel: "high", TaskKey: "VRN-200", Title: "High risk card"}, "live"); err != nil {
			t.Fatalf("seed card %d: %v", id, err)
		}
	}
	if logs.Len() != 0 {
		t.Fatalf("unexpected warn logs on sent cards: %s", logs.String())
	}

	// 1. SuppressedCooldown: duplicate of card 201 within cooldown.
	logs.Reset()
	if err := b.NotifyActionCard(context.Background(), ChatActionCard{ID: 201, RiskLevel: "high", TaskKey: "VRN-200", Title: "High risk card"}, "live"); err != nil {
		t.Fatalf("SuppressedCooldown card returned err: %v", err)
	}
	if !strings.Contains(logs.String(), "status=suppressed_cooldown") || !strings.Contains(logs.String(), "dedupe_key=card:201:live") {
		t.Fatalf("expected suppressed_cooldown warn log, got: %s", logs.String())
	}

	// 2. DeferredDigest: low-risk P2 card while budget exceeded.
	logs.Reset()
	if err := b.NotifyActionCard(context.Background(), ChatActionCard{ID: 203, RiskLevel: "low", TaskKey: "VRN-201", Title: "Low risk card"}, "live"); err != nil {
		t.Fatalf("DeferredDigest card returned err: %v", err)
	}
	if !strings.Contains(logs.String(), "status=deferred_digest") || !strings.Contains(logs.String(), "dedupe_key=card:203:live") {
		t.Fatalf("expected deferred_digest warn log, got: %s", logs.String())
	}

	// 3. BlockedSecret: outbound secret must be blocked and NOT leaked into logs.
	logs.Reset()
	secret := "ghp_" + strings.Repeat("aB12", 9)
	err := b.NotifyActionCard(context.Background(), ChatActionCard{ID: 204, RiskLevel: "high", TaskKey: "VRN-202", Title: "Secret leak", Summary: "token=" + secret}, "live")
	if !errors.Is(err, plugins.ErrOutboundSecretBlocked) {
		t.Fatalf("BlockedSecret err = %v, want ErrOutboundSecretBlocked", err)
	}
	if !strings.Contains(logs.String(), "status=blocked_secret") || strings.Contains(logs.String(), secret) {
		t.Fatalf("expected sanitized blocked_secret warn log, got: %s", logs.String())
	}

	// 4. RejectedInvalid: invalid event schema rejected by NotifyEvent.Validate().
	logs.Reset()
	err = b.Notify(context.Background(), pluginapi.NotifyEvent{
		SchemaVersion: pluginapi.NotifySchemaVersion,
		Kind:          pluginapi.NotifyEventKind("invalid.kind"),
		Priority:      pluginapi.NotifyPriorityP1,
		RedactionMode: pluginapi.NotifyRedactionSummary,
		OccurredAt:    now,
		Title:         "Bad kind",
		DedupeKey:     "bad:1",
	}, string(plugins.NotifyVisibilityPublic))
	if !errors.Is(err, pluginapi.ErrInvalidNotifyEvent) {
		t.Fatalf("RejectedInvalid err = %v, want ErrInvalidNotifyEvent", err)
	}
	if !strings.Contains(logs.String(), "status=rejected_invalid") || !strings.Contains(logs.String(), "dedupe_key=bad:1") {
		t.Fatalf("expected rejected_invalid warn log, got: %s", logs.String())
	}
}
