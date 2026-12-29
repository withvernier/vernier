package plugindesk

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type chatPollCountClient struct {
	fakeChatPluginClient
	calls  atomic.Int32
	onPoll func(call int32) (pluginapi.ChatPollOnceResult, error)
}

func (c *chatPollCountClient) PollOnce(ctx context.Context, pluginID string, params pluginapi.ChatPollOnceParams) (pluginapi.ChatPollOnceResult, error) {
	n := c.calls.Add(1)
	if c.onPoll != nil {
		return c.onPoll(n)
	}
	return c.fakeChatPluginClient.PollOnce(ctx, pluginID, params)
}

func TestTelegramBridgeStopReturnsOnContextTimeoutWithoutHanging(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)

	client := &chatPollCountClient{
		onPoll: func(call int32) (pluginapi.ChatPollOnceResult, error) {
			if call == 1 {
				return pluginapi.ChatPollOnceResult{
					NextCursor: "2",
					Events: []pluginapi.ChatInboundEvent{
						{Kind: pluginapi.ChatEventKindMessage, EventID: "1", MessageID: "10", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "долгий запрос"},
					},
				}, nil
			}
			return pluginapi.ChatPollOnceResult{NextCursor: "2"}, nil
		},
	}
	facade := &chatCmdTestFacade{
		promptFn: func(_ context.Context, _ string) (string, error) {
			close(started)
			<-release
			return "late", nil
		},
	}
	bridge, err := NewChatBridge(client, facade, ChatBridgeConfig{
		PluginID:     DefaultTelegramPluginID,
		PollInterval: 5 * time.Millisecond,
		Policy:       plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605"},
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	bridge.Start(context.Background())
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for prompt worker to start")
	}

	stopCtx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	err = bridge.Stop(stopCtx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop(stopCtx) = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(t0); elapsed > 500*time.Millisecond {
		t.Fatalf("Stop(stopCtx) hung for %v after deadline", elapsed)
	}
}

func TestTelegramBridgePollLoopSkipsIdleSleepAfterProcessedEvents(t *testing.T) {
	secondPollAt := make(chan time.Time, 1)
	client := &chatPollCountClient{
		onPoll: func(call int32) (pluginapi.ChatPollOnceResult, error) {
			switch call {
			case 1:
				return pluginapi.ChatPollOnceResult{
					NextCursor: "2",
					Events: []pluginapi.ChatInboundEvent{
						{Kind: pluginapi.ChatEventKindCommand, EventID: "1", MessageID: "11", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "status"},
					},
				}, nil
			case 2:
				select {
				case secondPollAt <- time.Now():
				default:
				}
				return pluginapi.ChatPollOnceResult{NextCursor: "2"}, nil
			default:
				return pluginapi.ChatPollOnceResult{NextCursor: "2"}, nil
			}
		},
	}
	bridge, err := NewChatBridge(client, &fakeDeskChatFacade{}, ChatBridgeConfig{
		PluginID:     DefaultTelegramPluginID,
		PollInterval: 2 * time.Second,
		Policy:       plugins.IngressPolicy{AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605"},
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	t0 := time.Now()
	bridge.Start(context.Background())
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = bridge.Stop(stopCtx)
	}()

	select {
	case ts := <-secondPollAt:
		if dt := ts.Sub(t0); dt > 400*time.Millisecond {
			t.Fatalf("second PollOnce waited %v (expected immediate re-poll without 2s idle pause)", dt)
		}
	case <-time.After(800 * time.Millisecond):
		t.Fatal("timed out waiting for immediate second PollOnce after processed event")
	}
}

func TestTelegramBridgeTaskPromptPrefixAndAwaitingReturnReason(t *testing.T) {
	ctx := context.Background()
	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "300",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "201", MessageID: "1", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "task", Text: "почему упал билд?"},
				{Kind: pluginapi.ChatEventKindCommand, EventID: "202", MessageID: "2", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "task", Text: "/task уже с префиксом"},
				{Kind: pluginapi.ChatEventKindDecision, EventID: "203", MessageID: "3", ActionEventID: "act-ret", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ReviewID: "42", Rev: 9, Decision: pluginapi.ChatDecisionReturn},
			},
		}}},
	}
	facade := &fakeDeskChatFacade{}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)

	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 3 {
		t.Fatalf("PollOnce = (%d, %v), want (3, nil)", n, err)
	}
	if len(facade.prompts) != 2 || facade.prompts[0] != "/task почему упал билд?" || facade.prompts[1] != "/task уже с префиксом" {
		t.Fatalf("prompts = %#v, want preserved /task prefix", facade.prompts)
	}
	if len(client.replies) != 3 {
		t.Fatalf("replies = %d, want 3", len(client.replies))
	}
	if client.replies[2].AwaitingInputKind != chatAwaitingReturnReason {
		t.Fatalf("return reason prompt reply missing AwaitingInputKind=%q: %+v", chatAwaitingReturnReason, client.replies[2])
	}
	if client.replies[2].ReviewID != "42" || client.replies[2].Rev != 9 {
		t.Fatalf("return reason prompt missing review correlation: %+v", client.replies[2])
	}
}

func TestTelegramBridgePendingIncludesA4MergesAndHonestA1Count(t *testing.T) {
	ctx := context.Background()
	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "400",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "301", MessageID: "10", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "pending"},
			},
		}}},
	}
	pending := []ChatPendingItem{
		{GateLevel: "A4", Kind: "merge", TaskKey: "VRN-1328", Part: "частей: 1", Title: "Wave C DB Tier 1", Rev: 100, Confidentiality: "public"},
		{GateLevel: "A2", Kind: "result", TaskKey: "VRN-1317", Part: "R2", Title: "ChatBridge P0", ReviewID: 55, Rev: 100, Confidentiality: "public"},
	}
	for i := 1; i <= 7; i++ {
		pending = append(pending, ChatPendingItem{
			GateLevel:       "A1",
			Kind:            "question",
			TaskKey:         fmt.Sprintf("VRN-%d", 1400+i),
			Title:           fmt.Sprintf("Вопрос %d", i),
			QuestionID:      fmt.Sprintf("%d", 100+i),
			Rev:             100,
			Confidentiality: "public",
		})
	}
	facade := &fakeDeskChatFacade{pendingItems: pending}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)

	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("PollOnce = (%d, %v), want (1, nil)", n, err)
	}
	if len(client.replies) != 1 || len(client.notifications) != 0 {
		t.Fatalf("replies=%d notifs=%d, want 1 reply and 0 notify/send", len(client.replies), len(client.notifications))
	}
	body := client.replies[0].Text
	for _, want := range []string{"Ожидают решения (9)", "Слияния (A4)", "VRN-1328", "показаны 5 из 7"} {
		if !strings.Contains(body, want) {
			t.Fatalf("/pending reply missing %q:\n%s", want, body)
		}
	}
}

func TestTelegramMarkdownToHTMLAndErrorSanitization(t *testing.T) {
	md := "# Сводка\n**Важно**: проверь `internal/desk/api.go` и *лог* ~~старый~~ [ссылка](https://example.com/a?x=1&y=2)\n```go\nif a < b && c > 0 {}\n```"
	got := RenderMarkdownToTelegramHTML(md)
	for _, want := range []string{
		"<b>Сводка</b>",
		"<b>Важно</b>",
		"<code>internal/desk/api.go</code>",
		"<i>лог</i>",
		"<s>старый</s>",
		`<a href="https://example.com/a?x=1&amp;y=2">ссылка</a>`,
		"<pre><code>if a &lt; b &amp;&amp; c &gt; 0 {}</code></pre>",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("RenderMarkdownToTelegramHTML missing %q:\n%s", want, got)
		}
	}

	pathErr := chatFormatErrorReply(errors.New("open /Users/alice/Projects/vernier/secret.txt: permission denied at internal/desk/api.go:42"))
	if strings.Contains(pathErr, "/Users/alice") || strings.Contains(pathErr, "api.go:42") {
		t.Fatalf("filesystem/source path leaked in error reply: %s", pathErr)
	}
	sqlErr := chatFormatErrorReply(errors.New(`ERROR: relation "secret_tbl" does not exist (SQLSTATE 42P01)`))
	if strings.Contains(sqlErr, "SQLSTATE") || strings.Contains(sqlErr, "secret_tbl") {
		t.Fatalf("raw SQL error leaked in error reply: %s", sqlErr)
	}
	if !strings.Contains(sqlErr, "базы данных") {
		t.Fatalf("expected sanitized DB error message, got: %s", sqlErr)
	}

	client := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "500",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindMessage, EventID: "401", MessageID: "20", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Text: "статус?"},
			},
		}}},
	}
	facade := &fakeDeskChatFacade{promptReply: "Готово: **VRN-1317** и `test`"}
	bridge := newTestChatBridgeCustom(t, client, facade, plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)
	if n, err := bridge.PollOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("PollOnce = (%d, %v)", n, err)
	}
	if len(client.replies) != 1 || client.replies[0].Format != pluginapi.ChatFormatMarkdown || !strings.Contains(client.replies[0].Text, "**VRN-1317**") {
		t.Fatalf("unexpected Markdown prompt reply: %+v", client.replies)
	}
}

func TestTelegramBridgeInterventionBudgetCooldownAndProcessedEvents(t *testing.T) {
	cfg, ok := buildChatBridgeConfig(DefaultTelegramPluginID, map[string]any{
		"channel_id":       "86481605",
		"allowed_user_ids": []string{"86481605"},
	}, time.Second, 5*time.Second, nil)
	if !ok {
		t.Fatal("buildChatBridgeConfig returned ok=false")
	}
	if cfg.NotifyBudget.DedupeCooldown <= 0 {
		t.Fatalf("NotifyBudget.DedupeCooldown = %v, want > 0", cfg.NotifyBudget.DedupeCooldown)
	}

	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	client := &fakeChatPluginClient{}
	bridge, err := NewChatBridge(client, &fakeDeskChatFacade{}, ChatBridgeConfig{
		PluginID:      DefaultTelegramPluginID,
		Policy:        cfg.Policy,
		RedactionMode: pluginapi.NotifyRedactionSummary,
		NotifyBudget:  coordinator.BudgetConfig{BudgetPct: 20, DedupeCooldown: 30 * time.Second},
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}
	bridge.RecordProcessedEvents(10)
	bridge.RecordProcessedEventKind("coordinator_card", 5)

	ev := pluginapi.NotifyEvent{
		SchemaVersion: pluginapi.NotifySchemaVersion,
		Kind:          pluginapi.NotifyEventDecisionBlocked,
		Priority:      pluginapi.NotifyPriorityP1,
		RiskLevel:     pluginapi.NotifyRiskMedium,
		RedactionMode: pluginapi.NotifyRedactionSummary,
		TaskKey:       "VRN-1317",
		DedupeKey:     "review:1:1",
		OccurredAt:    now,
		Title:         "Проверка бюджета",
	}
	if err := bridge.Notify(context.Background(), ev, "public"); err != nil {
		t.Fatalf("first Notify: %v", err)
	}
	if err := bridge.Notify(context.Background(), ev, "public"); err != nil {
		t.Fatalf("second Notify within cooldown: %v", err)
	}
	st := bridge.NotifyStats()
	if st.Sent != 1 || st.SuppressedCooldown != 1 {
		t.Fatalf("NotifyStats = %+v, want Sent=1 SuppressedCooldown=1", st)
	}
}

func TestTelegramBridgeReplyWithoutQuestionIDFallsBackToPrompt(t *testing.T) {
	ctx := context.Background()

	privClient := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "610",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindReply, EventID: "601", MessageID: "31", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, TaskKey: "VRN-1351", ReviewID: "card:88", Rev: 3, Text: "Какой контекст по карточке?"},
				{Kind: pluginapi.ChatEventKindReply, EventID: "602", MessageID: "32", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, TaskKey: "VRN-1351", QuestionID: "", Text: "Уточнение по задаче"},
				{Kind: pluginapi.ChatEventKindReply, EventID: "603", MessageID: "33", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, TaskKey: "VRN-1351", QuestionID: "q-42", Text: "Выбирай вариант B"},
			},
		}}},
	}
	privFacade := &fakeDeskChatFacade{}
	privBridge := newTestChatBridgeCustom(t, privClient, privFacade, plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)

	if n, err := privBridge.PollOnce(ctx); err != nil || n != 3 {
		t.Fatalf("private PollOnce = (%d, %v), want (3, nil)", n, err)
	}
	if len(privFacade.prompts) != 2 || privFacade.prompts[0] != "Какой контекст по карточке?" || privFacade.prompts[1] != "Уточнение по задаче" {
		t.Fatalf("private prompts = %#v, want 2 coordinator prompts", privFacade.prompts)
	}
	if len(privFacade.answers) != 1 || privFacade.answers[0] != "VRN-1351#q-42=Выбирай вариант B" {
		t.Fatalf("private answers = %#v, want 1 AnswerQuestion call for q-42", privFacade.answers)
	}
	if len(privClient.replies) != 3 {
		t.Fatalf("private replies = %d, want 3 (%+v)", len(privClient.replies), privClient.replies)
	}
	for i, r := range privClient.replies {
		if strings.Contains(r.Text, "reply requires question_id") {
			t.Fatalf("reply[%d] unexpectedly leaked validation error: %+v", i, r)
		}
	}
	if !strings.Contains(privClient.replies[0].Text, "Ответ Координатора") || !strings.Contains(privClient.replies[1].Text, "Ответ Координатора") {
		t.Fatalf("unexpected coordinator prompt replies: %+v", privClient.replies[:2])
	}
	if !strings.Contains(privClient.replies[2].Text, "Записан ответ на #q-42") {
		t.Fatalf("unexpected AnswerQuestion reply: %+v", privClient.replies[2])
	}

	const groupChID = "-100700001"
	groupClient := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "710",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindReply, EventID: "701", MessageID: "41", UserID: "86481605", ChannelID: groupChID, ChannelScope: pluginapi.ChatChannelScopeGroup, TaskKey: "VRN-1351", ReviewID: "card:88", Text: "Обсуждение карточки в группе"},
				{Kind: pluginapi.ChatEventKindReply, EventID: "702", MessageID: "42", UserID: "86481605", ChannelID: groupChID, ChannelScope: pluginapi.ChatChannelScopeGroup, TaskKey: "VRN-1351", QuestionID: "", Text: "Второе сообщение в группе"},
				{Kind: pluginapi.ChatEventKindReply, EventID: "703", MessageID: "43", UserID: "86481605", ChannelID: groupChID, ChannelScope: pluginapi.ChatChannelScopeGroup, TaskKey: "VRN-1351", QuestionID: "q-77", Text: "Ответ на вопрос в группе"},
			},
		}}},
	}
	groupFacade := &fakeDeskChatFacade{}
	groupBridge := newTestChatBridgeCustom(t, groupClient, groupFacade, plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: groupChID,
	}, pluginapi.NotifyRedactionSummary)

	if n, err := groupBridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("group PollOnce = (%d, %v), want (1, nil)", n, err)
	}
	if len(groupFacade.prompts) != 0 {
		t.Fatalf("group prompts = %#v, want empty (dropped)", groupFacade.prompts)
	}
	if len(groupFacade.answers) != 1 || groupFacade.answers[0] != "VRN-1351#q-77=Ответ на вопрос в группе" {
		t.Fatalf("group answers = %#v, want 1 AnswerQuestion call for q-77", groupFacade.answers)
	}
	if len(groupClient.replies) != 1 || !strings.Contains(groupClient.replies[0].Text, "Записан ответ на #q-77") {
		t.Fatalf("group replies = %+v, want only AnswerQuestion reply for q-77", groupClient.replies)
	}
}

func TestTelegramP0HardeningHTMLChunkingMarkdownSanitizeReplayAndCardTitle(t *testing.T) {
	nested := "Смотри [`internal/desk/api.go`](https://example.com/a) и __init__ / foo__bar__baz / __жирный текст__."
	rendered := RenderMarkdownToTelegramHTML(nested)
	if strings.Contains(rendered, "TGPH") || strings.Contains(rendered, "\x00") {
		t.Fatalf("placeholder leaked in rendered HTML: %q", rendered)
	}
	for _, want := range []string{
		`<a href="https://example.com/a"><code>internal/desk/api.go</code></a>`,
		"__init__",
		"foo__bar__baz",
		"<b>жирный текст</b>",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered HTML missing %q:\n%s", want, rendered)
		}
	}

	var manyCode strings.Builder
	for i := range 700 {
		if i > 0 {
			manyCode.WriteByte(' ')
		}
		fmt.Fprintf(&manyCode, "`c%d`", i)
	}
	renderedMany := RenderMarkdownToTelegramHTML(manyCode.String())
	if strings.Contains(renderedMany, "TGPH") || !strings.Contains(renderedMany, "<code>c699</code>") {
		t.Fatalf("many-token markdown render failed or leaked placeholder")
	}

	longHTML := "<b>Заголовок</b>\n<pre><code>" + strings.Repeat("line := a &amp; b\n", 300) + "</code></pre>"
	chunks := chunkTelegramMessage(longHTML, telegramParseModeHTML, 400)
	if len(chunks) < 2 {
		t.Fatalf("expected >= 2 HTML chunks, got %d", len(chunks))
	}
	for i, ch := range chunks {
		if strings.Count(ch, "<pre>") != strings.Count(ch, "</pre>") ||
			strings.Count(ch, "<code>") != strings.Count(ch, "</code>") ||
			strings.Count(ch, "<b>") != strings.Count(ch, "</b>") {
			t.Fatalf("chunk %d has unbalanced HTML tags:\n%s", i, ch)
		}
	}

	errCases := []struct {
		raw       string
		want      string
		forbidden string
	}{
		{"no rows in result set", "запись не найдена", "no rows"},
		{"plugins: duplicate ingress decision 42:7", "уже обработан", "plugins: duplicate"},
		{"context deadline exceeded", "время ожидания", "deadline exceeded"},
		{"telegram bridge: invalid question_id", "invalid question_id", "telegram bridge:"},
	}
	for _, tc := range errCases {
		got := formatTelegramErrorReply(errors.New(tc.raw))
		if !strings.Contains(got, tc.want) || strings.Contains(strings.ToLower(got), strings.ToLower(tc.forbidden)) {
			t.Fatalf("formatTelegramErrorReply(%q) = %q, want %q without %q", tc.raw, got, tc.want, tc.forbidden)
		}
	}

	ackClient := &fakeChatPluginClient{
		batches: []fakeChatPollBatch{{res: pluginapi.ChatPollOnceResult{
			NextCursor: "902",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindDecision, EventID: "901", MessageID: "77", ActionEventID: "cb-1", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ReviewID: "42", Rev: 7, Decision: pluginapi.ChatDecisionApprove},
				{Kind: pluginapi.ChatEventKindDecision, EventID: "902", MessageID: "77", ActionEventID: "cb-2", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ReviewID: "42", Rev: 7, Decision: pluginapi.ChatDecisionApprove},
			},
		}}},
	}
	bridge := newTestChatBridgeCustom(t, ackClient, &fakeDeskChatFacade{}, plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)
	if n, err := bridge.PollOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("PollOnce(replay callback) = (%d, %v), want (1, nil)", n, err)
	}
	if len(ackClient.acks) != 2 {
		t.Fatalf("acks = %d, want 2 (%+v)", len(ackClient.acks), ackClient.acks)
	}
	if !ackClient.acks[0].Accepted || ackClient.acks[1].Accepted || ackClient.acks[1].DecisionKey != "42:7" {
		t.Fatalf("unexpected replay acks: %+v", ackClient.acks)
	}

	if err := bridge.NotifyActionCard(context.Background(), ChatActionCard{ID: 51, TaskKey: "VRN-1354", Part: "R2", Title: "Запустить волну"}, "title-check"); err != nil {
		t.Fatalf("NotifyActionCard: %v", err)
	}
	if len(ackClient.notifications) != 1 || !strings.Contains(ackClient.notifications[0].Event.Title, "VRN-1354 R2 — Запустить волну") {
		t.Fatalf("unexpected action card notify title: %+v", ackClient.notifications)
	}
}
