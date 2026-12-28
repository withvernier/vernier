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

type pollCountClient struct {
	fakeTelegramPluginClient
	calls  atomic.Int32
	onPoll func(call int32) (TelegramPollOnceResult, error)
}

func (c *pollCountClient) PollOnce(ctx context.Context, pluginID string, params TelegramPollOnceParams) (TelegramPollOnceResult, error) {
	n := c.calls.Add(1)
	if c.onPoll != nil {
		return c.onPoll(n)
	}
	return c.fakeTelegramPluginClient.PollOnce(ctx, pluginID, params)
}

func TestTelegramBridgeStopReturnsOnContextTimeoutWithoutHanging(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)

	client := &pollCountClient{
		onPoll: func(call int32) (TelegramPollOnceResult, error) {
			if call == 1 {
				return TelegramPollOnceResult{
					NextOffset: 2,
					Events: []TelegramInboundEvent{
						{Kind: "coordinator_chat", UpdateID: 1, MessageID: 10, UserID: "86481605", ChatID: "86481605", Text: "долгий запрос"},
					},
				}, nil
			}
			return TelegramPollOnceResult{NextOffset: 2}, nil
		},
	}
	actions := &fakeTelegramExtendedActions{
		promptFn: func(_ context.Context, _ string) (string, error) {
			close(started)
			<-release // intentionally ignores ctx cancellation to verify Stop(ctx) honors deadline
			return "late", nil
		},
	}
	bridge, err := NewTelegramBridge(client, actions, TelegramBridgeConfig{
		PollInterval: 5 * time.Millisecond,
		Policy: plugins.IngressPolicy{
			AllowedUsers:     map[string]bool{"86481605": true},
			AllowedChannelID: "86481605",
		},
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge: %v", err)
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
	client := &pollCountClient{
		onPoll: func(call int32) (TelegramPollOnceResult, error) {
			switch call {
			case 1:
				return TelegramPollOnceResult{
					NextOffset: 2,
					Events: []TelegramInboundEvent{
						{Kind: "command", UpdateID: 1, MessageID: 11, UserID: "86481605", ChatID: "86481605", Command: "status"},
					},
				}, nil
			case 2:
				select {
				case secondPollAt <- time.Now():
				default:
				}
				return TelegramPollOnceResult{NextOffset: 2}, nil
			default:
				return TelegramPollOnceResult{NextOffset: 2}, nil
			}
		},
	}
	bridge, err := NewTelegramBridge(client, &fakeTelegramDeskActions{}, TelegramBridgeConfig{
		PollInterval: 2 * time.Second,
		Policy: plugins.IngressPolicy{
			AllowedUsers:     map[string]bool{"86481605": true},
			AllowedChannelID: "86481605",
		},
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge: %v", err)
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
	client := &fakeTelegramPluginClient{
		batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
			NextOffset: 300,
			Events: []TelegramInboundEvent{
				{Kind: "task_prompt", UpdateID: 201, MessageID: 1, UserID: "86481605", ChatID: "86481605", Text: "почему упал билд?"},
				{Kind: "task_prompt", UpdateID: 202, MessageID: 2, UserID: "86481605", ChatID: "86481605", Text: "/task уже с префиксом"},
				{Kind: "decision_callback", UpdateID: 203, MessageID: 3, UserID: "86481605", ChatID: "86481605", ChatType: "private", ReviewID: "42", Rev: 9, Action: "return", AwaitingReason: true},
			},
		}}},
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
	if len(actions.prompts) != 2 || actions.prompts[0] != "/task почему упал билд?" || actions.prompts[1] != "/task уже с префиксом" {
		t.Fatalf("prompts = %#v, want preserved /task prefix", actions.prompts)
	}
	replies, _, _ := client.snapshot()
	if len(replies) != 3 {
		t.Fatalf("replies = %d, want 3", len(replies))
	}
	if !replies[2].AwaitingReturnReason {
		t.Fatalf("return reason prompt reply missing AwaitingReturnReason=true: %+v", replies[2])
	}
	if replies[2].ReviewID != "42" || replies[2].Rev != 9 {
		t.Fatalf("return reason prompt missing review correlation: %+v", replies[2])
	}
}

func TestTelegramBridgePendingIncludesA4MergesAndHonestA1Count(t *testing.T) {
	ctx := context.Background()
	client := &fakeTelegramExtendedClient{
		fakeTelegramPluginClient: fakeTelegramPluginClient{
			batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
				NextOffset: 400,
				Events: []TelegramInboundEvent{
					{Kind: "command", UpdateID: 301, MessageID: 10, UserID: "86481605", ChatID: "86481605", Command: "pending"},
				},
			}}},
		},
	}
	pending := []TelegramPendingItem{
		{GateLevel: "A4", Kind: "merge", TaskKey: "VRN-1328", Part: "частей: 1", Title: "Wave C DB Tier 1", Rev: 100, Confidentiality: "public"},
		{GateLevel: "A2", Kind: "result", TaskKey: "VRN-1317", Part: "R2", Title: "Telegram P0", ReviewID: 55, Rev: 100, Confidentiality: "public"},
	}
	for i := 1; i <= 7; i++ {
		pending = append(pending, TelegramPendingItem{
			GateLevel:       "A1",
			Kind:            "question",
			TaskKey:         fmt.Sprintf("VRN-%d", 1400+i),
			Title:           fmt.Sprintf("Вопрос %d", i),
			QuestionID:      fmt.Sprintf("%d", 100+i),
			Rev:             100,
			Confidentiality: "public",
		})
	}
	actions := &fakeTelegramExtendedActions{pending: pending}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)

	if n, err := bridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("PollOnce = (%d, %v), want (1, nil)", n, err)
	}
	replies, notifs, _ := client.snapshot()
	if len(replies) != 1 || len(notifs) != 0 {
		t.Fatalf("replies=%d notifs=%d, want 1 reply and 0 notify/send", len(replies), len(notifs))
	}
	body := replies[0].Text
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

	pathErr := formatTelegramErrorReply(errors.New("open /Users/alice/Projects/vernier/secret.txt: permission denied at internal/desk/api.go:42"))
	if strings.Contains(pathErr, "/Users/alice") || strings.Contains(pathErr, "api.go:42") {
		t.Fatalf("filesystem/source path leaked in error reply: %s", pathErr)
	}
	sqlErr := formatTelegramErrorReply(errors.New(`ERROR: relation "secret_tbl" does not exist (SQLSTATE 42P01)`))
	if strings.Contains(sqlErr, "SQLSTATE") || strings.Contains(sqlErr, "secret_tbl") {
		t.Fatalf("raw SQL error leaked in error reply: %s", sqlErr)
	}
	if !strings.Contains(sqlErr, "базы данных") {
		t.Fatalf("expected sanitized DB error message, got: %s", sqlErr)
	}

	// Verify coordinator prompt replies render Markdown as Telegram HTML.
	client := &fakeTelegramExtendedClient{
		fakeTelegramPluginClient: fakeTelegramPluginClient{
			batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
				NextOffset: 500,
				Events: []TelegramInboundEvent{
					{Kind: "coordinator_chat", UpdateID: 401, MessageID: 20, UserID: "86481605", ChatID: "86481605", Text: "статус?"},
				},
			}}},
		},
	}
	actions := &fakeTelegramExtendedActions{
		promptFn: func(_ context.Context, _ string) (string, error) {
			return "Готово: **VRN-1317** и `test`", nil
		},
	}
	bridge := newTestTelegramBridge(t, client, actions, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)
	if n, err := bridge.PollOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("PollOnce = (%d, %v)", n, err)
	}
	replies, _, _ := client.snapshot()
	if len(replies) != 1 || replies[0].ParseMode != telegramParseModeHTML || !strings.Contains(replies[0].Text, "<b>VRN-1317</b>") {
		t.Fatalf("unexpected Markdown-rendered prompt reply: %+v", replies)
	}
}

func TestTelegramBridgeInterventionBudgetCooldownAndProcessedEvents(t *testing.T) {
	cfg, ok := buildTelegramBridgeConfig(map[string]any{
		"chat_id":          "86481605",
		"allowed_user_ids": []string{"86481605"},
	}, time.Second, 5*time.Second)
	if !ok {
		t.Fatal("buildTelegramBridgeConfig returned ok=false")
	}
	if cfg.NotifyBudget.DedupeCooldown <= 0 {
		t.Fatalf("NotifyBudget.DedupeCooldown = %v, want > 0", cfg.NotifyBudget.DedupeCooldown)
	}

	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	client := &fakeTelegramPluginClient{}
	bridge, err := NewTelegramBridge(client, &fakeTelegramDeskActions{}, TelegramBridgeConfig{
		Policy:        cfg.Policy,
		RedactionMode: pluginapi.NotifyRedactionSummary,
		NotifyBudget:  coordinator.BudgetConfig{BudgetPct: 20, DedupeCooldown: 30 * time.Second},
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge: %v", err)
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

	// 1. Private chat: Kind="reply" with empty or whitespace QuestionID falls back to
	// IngressKindPrompt (SendCoordinatorPrompt) without "reply requires question_id",
	// while non-empty QuestionID still routes through IngressKindReply -> AnswerQuestion.
	privClient := &fakeTelegramPluginClient{
		batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
			NextOffset: 610,
			Events: []TelegramInboundEvent{
				{Kind: "reply", UpdateID: 601, MessageID: 31, UserID: "86481605", ChatID: "86481605", ChatType: "private", TaskKey: "VRN-1351", ReviewID: "card:88", Rev: 3, Text: "Какой контекст по карточке?"},
				{Kind: "reply", UpdateID: 602, MessageID: 32, UserID: "86481605", ChatID: "86481605", ChatType: "private", TaskKey: "VRN-1351", QuestionID: "   ", Text: "Уточнение по задаче"},
				{Kind: "reply", UpdateID: 603, MessageID: 33, UserID: "86481605", ChatID: "86481605", ChatType: "private", TaskKey: "VRN-1351", QuestionID: "q-42", Text: "Выбирай вариант B"},
			},
		}}},
	}
	privActions := &fakeTelegramDeskActions{}
	privBridge := newTestTelegramBridge(t, privClient, privActions, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: "86481605",
	}, pluginapi.NotifyRedactionSummary)

	if n, err := privBridge.PollOnce(ctx); err != nil || n != 3 {
		t.Fatalf("private PollOnce = (%d, %v), want (3, nil)", n, err)
	}
	if len(privActions.prompts) != 2 || privActions.prompts[0] != "Какой контекст по карточке?" || privActions.prompts[1] != "Уточнение по задаче" {
		t.Fatalf("private prompts = %#v, want 2 coordinator prompts", privActions.prompts)
	}
	if len(privActions.answers) != 1 || privActions.answers[0] != (fakeAnswerCall{taskKey: "VRN-1351", questionID: "q-42", text: "Выбирай вариант B"}) {
		t.Fatalf("private answers = %#v, want 1 AnswerQuestion call for q-42", privActions.answers)
	}
	privReplies, _, _ := privClient.snapshot()
	if len(privReplies) != 3 {
		t.Fatalf("private replies = %d, want 3 (%+v)", len(privReplies), privReplies)
	}
	for i, r := range privReplies {
		if strings.Contains(r.Text, "reply requires question_id") {
			t.Fatalf("reply[%d] unexpectedly leaked validation error: %+v", i, r)
		}
	}
	if !strings.Contains(privReplies[0].Text, "Координатор принял: Какой контекст по карточке?") || !strings.Contains(privReplies[1].Text, "Координатор принял: Уточнение по задаче") {
		t.Fatalf("unexpected coordinator prompt replies: %+v", privReplies[:2])
	}
	if !strings.Contains(privReplies[2].Text, "Ответ на VRN-1351/q-42 сохранён") {
		t.Fatalf("unexpected AnswerQuestion reply: %+v", privReplies[2])
	}

	// 2. Non-private (group) chat: Kind="reply" without QuestionID must fail-closed (dropped),
	// whereas a real A1 reply with QuestionID still reaches AnswerQuestion.
	const groupChatID = "-100700001"
	groupClient := &fakeTelegramPluginClient{
		batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
			NextOffset: 710,
			Events: []TelegramInboundEvent{
				{Kind: "reply", UpdateID: 701, MessageID: 41, UserID: "86481605", ChatID: groupChatID, ChatType: "group", TaskKey: "VRN-1351", ReviewID: "card:88", Text: "Обсуждение карточки в группе"},
				{Kind: "reply", UpdateID: 702, MessageID: 42, UserID: "86481605", ChatID: groupChatID, TaskKey: "VRN-1351", QuestionID: "  ", Text: "Неявный group chat по chat_id"},
				{Kind: "reply", UpdateID: 703, MessageID: 43, UserID: "86481605", ChatID: groupChatID, ChatType: "group", TaskKey: "VRN-1351", QuestionID: "q-77", Text: "Ответ на вопрос в группе"},
			},
		}}},
	}
	groupActions := &fakeTelegramDeskActions{}
	groupBridge := newTestTelegramBridge(t, groupClient, groupActions, plugins.IngressPolicy{
		AllowedUsers:     map[string]bool{"86481605": true},
		AllowedChannelID: groupChatID,
	}, pluginapi.NotifyRedactionSummary)

	if n, err := groupBridge.PollOnce(ctx); err != nil || n != 1 {
		t.Fatalf("group PollOnce = (%d, %v), want (1, nil)", n, err)
	}
	if len(groupActions.prompts) != 0 {
		t.Fatalf("group prompts = %#v, want empty (dropped)", groupActions.prompts)
	}
	if len(groupActions.answers) != 1 || groupActions.answers[0] != (fakeAnswerCall{taskKey: "VRN-1351", questionID: "q-77", text: "Ответ на вопрос в группе"}) {
		t.Fatalf("group answers = %#v, want 1 AnswerQuestion call for q-77", groupActions.answers)
	}
	groupReplies, _, _ := groupClient.snapshot()
	if len(groupReplies) != 1 || !strings.Contains(groupReplies[0].Text, "Ответ на VRN-1351/q-77 сохранён") {
		t.Fatalf("group replies = %+v, want only AnswerQuestion reply for q-77", groupReplies)
	}
}

type fakeAckCallbackClient struct {
	fakeTelegramPluginClient
	acks []TelegramAckCallbackParams
}

func (c *fakeAckCallbackClient) AckCallback(_ context.Context, _ string, params TelegramAckCallbackParams) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.acks = append(c.acks, params)
	return nil
}

func TestTelegramP0HardeningHTMLChunkingMarkdownSanitizeReplayAndCardTitle(t *testing.T) {
	// 1. RenderMarkdownToTelegramHTML: nested inline code inside links (no TGPH leak) + __dunder__ preserved.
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

	// Many inline code tokens (> 700) must not overflow placeholder encoding.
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

	// 2. HTML-aware chunking balances <pre><code> and <b> across chunk boundaries without cutting tags.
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

	// 3. Raw Go/pgx/bridge error sanitization.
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

	// 4. ErrIngressReplay callback acks with Accepted=true (removes stale buttons) and clean toast.
	ackClient := &fakeAckCallbackClient{
		fakeTelegramPluginClient: fakeTelegramPluginClient{
			batches: []fakeTelegramPollBatch{{res: TelegramPollOnceResult{
				NextOffset: 902,
				Events: []TelegramInboundEvent{
					{Kind: "decision_callback", UpdateID: 901, MessageID: 77, CallbackQueryID: "cb-1", UserID: "86481605", ChatID: "86481605", ChatType: "private", ReviewID: "42", Rev: 7, Action: "approve"},
					{Kind: "decision_callback", UpdateID: 902, MessageID: 77, CallbackQueryID: "cb-2", UserID: "86481605", ChatID: "86481605", ChatType: "private", ReviewID: "42", Rev: 7, Action: "approve"},
				},
			}}},
		},
	}
	bridge := newTestTelegramBridge(t, ackClient, &fakeTelegramDeskActions{}, plugins.IngressPolicy{
		AllowedUsers: map[string]bool{"86481605": true}, AllowedChannelID: "86481605", AllowRemoteDecisions: true,
	}, pluginapi.NotifyRedactionSummary)
	if n, err := bridge.PollOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("PollOnce(replay callback) = (%d, %v), want (1, nil)", n, err)
	}
	if len(ackClient.acks) != 2 {
		t.Fatalf("acks = %d, want 2 (%+v)", len(ackClient.acks), ackClient.acks)
	}
	replayAck := ackClient.acks[1]
	if !replayAck.Accepted || replayAck.AwaitingReason || replayAck.AckText != "Уже обработано ранее" {
		t.Fatalf("replay ack = %+v, want Accepted=true AwaitingReason=false AckText='Уже обработано ранее'", replayAck)
	}

	// 5. Action Card notify title must not include redundant [Карточка #N] prefix.
	title := formatActionCardNotifyTitle(TelegramActionCard{ID: 51, TaskKey: "VRN-1354", Part: "R2", Title: "Запустить волну"})
	if strings.Contains(title, "[Карточка #51]") || title != "VRN-1354 R2 — Запустить волну" {
		t.Fatalf("formatActionCardNotifyTitle = %q, want 'VRN-1354 R2 — Запустить волну'", title)
	}
}
