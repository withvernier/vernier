package desk

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/desk/runtime"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

type fakeDeskChatRPCInvoker struct {
	mu      sync.Mutex
	methods []string
}

func (f *fakeDeskChatRPCInvoker) Call(_ context.Context, method string, _ any, out any) error {
	f.mu.Lock()
	f.methods = append(f.methods, method)
	f.mu.Unlock()
	switch ptr := out.(type) {
	case *pluginapi.ChatPollOnceResult:
		*ptr = pluginapi.ChatPollOnceResult{NextCursor: "9"}
	case *pluginapi.ChatReplyResult:
		*ptr = pluginapi.ChatReplyResult{MessageID: "88", Delivered: true}
	case *pluginapi.NotifySendResult:
		*ptr = pluginapi.NotifySendResult{Delivered: true, MessageID: "n-1"}
	}
	return nil
}

func TestTelegramBridgeRegistryAdapterAndAppActionsGuards(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	rpc := &fakeDeskChatRPCInvoker{}
	adapter := plugindesk.NewRegistryChatClient(nil, rpc)
	if res, err := adapter.PollOnce(ctx, "vrn-plugin-chat-test", pluginapi.ChatPollOnceParams{}); err != nil || res.NextCursor != "9" {
		t.Fatalf("adapter.PollOnce = (%+v, %v)", res, err)
	}
	if res, err := adapter.Reply(ctx, "vrn-plugin-chat-test", pluginapi.ChatReplyParams{ChannelID: "ch-1", Text: "Готово", Format: pluginapi.ChatFormatPlain}); err != nil || res.MessageID != "88" {
		t.Fatalf("adapter.Reply = (%+v, %v)", res, err)
	}
	secret := "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
	if _, err := adapter.Reply(ctx, "vrn-plugin-chat-test", pluginapi.ChatReplyParams{ChannelID: "ch-1", Text: "leak=" + secret, Format: pluginapi.ChatFormatPlain}); !errors.Is(err, plugins.ErrOutboundSecretBlocked) {
		t.Fatalf("adapter.Reply secret = %v, want ErrOutboundSecretBlocked", err)
	}
	if res, err := adapter.SendNotification(ctx, "vrn-plugin-chat-test", pluginapi.NotifySendParams{
		Event: pluginapi.NotifyEvent{
			SchemaVersion: pluginapi.NotifySchemaVersion,
			Kind:          pluginapi.NotifyEventDecisionBlocked,
			Priority:      pluginapi.NotifyPriorityP0,
			RedactionMode: pluginapi.NotifyRedactionSummary,
			OccurredAt:    time.Now().UTC(),
			Title:         "Решение",
		},
	}); err != nil || !res.Delivered {
		t.Fatalf("adapter.SendNotification = (%+v, %v)", res, err)
	}
	if !slices.Equal(rpc.methods, []string{pluginapi.MethodChatPollOnce, pluginapi.MethodChatReply, pluginapi.MethodNotifySend}) {
		t.Fatalf("rpc methods = %v", rpc.methods)
	}

	// Uninitialized App facade fails closed without panicking.
	facade := newAppChatSurfaceFacade(&App{})
	if _, err := facade.SendCoordinatorPrompt(ctx, "hi"); err == nil {
		t.Fatal("expected error for uninitialized App.SendCoordinatorPrompt")
	}
	if _, err := facade.AnswerQuestion(ctx, "VRN-1", "1", "ok"); err == nil {
		t.Fatal("expected error for uninitialized App.AnswerQuestion")
	}
	if _, err := facade.GetShiftStatus(ctx); err == nil {
		t.Fatal("expected error for uninitialized App.GetShiftStatus")
	}
	if _, err := facade.StopTaskRun(ctx, "VRN-1"); err == nil {
		t.Fatal("expected error for uninitialized App.StopTaskRun")
	}
	if _, err := facade.DecideReview(ctx, 1, 1, "approve", ""); err == nil {
		t.Fatal("expected error for uninitialized App.DecideReview")
	}
}

func TestTelegramDeskListPendingA4MergesAndHonestA1CountAndDismissReply(t *testing.T) {
	requireDeskPostgres(t)
	a := openSharedProjectApp(t, filepath.Join(t.TempDir(), "data"), "", "main")
	ctx := t.Context()

	// Seed a task with 7 open public A1 questions so ListPending must return all 7 (no early truncation to 5).
	taskID := "11111111-1111-4111-8111-111111111317"
	if _, err := a.db.Exec(ctx, `INSERT INTO task (id, kind, title, owner_id) VALUES ($1, 'work', 'Вопросы чата', 'local')`, taskID); err != nil {
		t.Fatalf("insert task: %v", err)
	}
	var taskNum int32
	if err := a.db.QueryRow(ctx, `INSERT INTO item (task_id) VALUES ($1) RETURNING number`, taskID).Scan(&taskNum); err != nil {
		t.Fatalf("insert item: %v", err)
	}
	taskKey := fmt.Sprintf("VRN-%d", taskNum)
	for i := 1; i <= 7; i++ {
		var msgID int64
		if err := a.db.QueryRow(ctx, `INSERT INTO message (account, thread_key, external_id) VALUES ('local', 'thr-chat', $1) RETURNING id`, fmt.Sprintf("chat-q-%d", i)).Scan(&msgID); err != nil {
			t.Fatalf("insert message %d: %v", i, err)
		}
		if _, err := a.db.Exec(ctx, `INSERT INTO letter (id, sender, title, body, private) VALUES ($1, 'agent', $2, 'body', false)`, msgID, fmt.Sprintf("Вопрос %d", i)); err != nil {
			t.Fatalf("insert letter %d: %v", i, err)
		}
		if _, err := a.db.Exec(ctx, `INSERT INTO message_task (message_id, task_id) VALUES ($1, $2)`, msgID, taskID); err != nil {
			t.Fatalf("insert message_task %d: %v", i, err)
		}
		if _, err := a.db.Exec(ctx, `INSERT INTO question (letter_id, plan_rev, options) VALUES ($1, 1, ARRAY['Вариант A', 'Вариант B'])`, msgID); err != nil {
			t.Fatalf("insert question %d: %v", i, err)
		}
	}

	// Verify DayListMergePriorities query executes cleanly and ListPending returns all 7 A1 items.
	q := dbgen.New(a.db)
	if _, err := q.DayListMergePriorities(ctx); err != nil {
		t.Fatalf("DayListMergePriorities: %v", err)
	}
	bridge := runtime.NewChatDeskBridge(runtime.ChatDeskDeps{
		Queries: func() (*dbgen.Queries, error) { return q, nil },
	})
	items, err := bridge.ListPending(ctx)
	if err != nil {
		t.Fatalf("ListPending: %v", err)
	}
	a1Count := 0
	for _, it := range items {
		if it.GateLevel == "A1" && it.TaskKey == taskKey {
			a1Count++
		}
	}
	if a1Count != 7 {
		t.Fatalf("ListPending returned %d A1 questions, want 7 (no early truncation)", a1Count)
	}

	// Verify DecideActionCard dismiss never claims "принята" even if ExecutionNote is non-empty.
	sess, err := q.CoordinatorChiefCreateSession(ctx, dbgen.CoordinatorChiefCreateSessionParams{
		ProjectKey: a.coordination().ChiefEngine().ProjectKey(),
		ProfileID:  "agy",
	})
	if err != nil {
		t.Fatalf("create chief session: %v", err)
	}
	turn, err := q.CoordinatorChiefInsertTurn(ctx, dbgen.CoordinatorChiefInsertTurnParams{
		SessionID:      sess.ID,
		TriggerBatchID: "chat-dismiss-batch",
		TriggerKinds:   []byte(`["operator_message"]`),
		TriggerRev:     1,
		InputDigest:    "digest-1",
	})
	if err != nil {
		t.Fatalf("insert chief turn: %v", err)
	}
	var cardID int64
	if err := a.db.QueryRow(ctx, `
		INSERT INTO coordinator_action_card (turn_id, kind, priority, risk_level, dedupe_key, state_digest, task_key, title, summary, rationale, proposed_action, confidentiality, status)
		VALUES ($1, 'recovery_action', 1, 'low', 'chat-dismiss-test', 'digest-1', $2, 'Тестовая карточка', 'summary', '[]'::jsonb, '{}'::jsonb, 'public', 'pending')
		RETURNING id
	`, turn.ID, taskKey).Scan(&cardID); err != nil {
		t.Fatalf("insert coordinator_action_card: %v", err)
	}
	facade := newAppChatSurfaceFacade(a)
	reply, err := facade.DecideActionCard(ctx, cardID, "dismiss")
	if err != nil {
		t.Fatalf("DecideActionCard(dismiss): %v", err)
	}
	if strings.Contains(reply, "принята") {
		t.Fatalf("dismiss reply erroneously says accepted: %q", reply)
	}
}

type fakeDeskChatWaveClient struct {
	mu      sync.Mutex
	batches []pluginapi.ChatPollOnceResult
	replies []pluginapi.ChatReplyParams
	edits   []pluginapi.ChatEditMessageParams
}

func (c *fakeDeskChatWaveClient) PollOnce(_ context.Context, _ string, _ pluginapi.ChatPollOnceParams) (pluginapi.ChatPollOnceResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.batches) == 0 {
		return pluginapi.ChatPollOnceResult{}, nil
	}
	res := c.batches[0]
	c.batches = c.batches[1:]
	return res, nil
}

func (c *fakeDeskChatWaveClient) Reply(_ context.Context, _ string, params pluginapi.ChatReplyParams) (pluginapi.ChatReplyResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.replies = append(c.replies, params)
	return pluginapi.ChatReplyResult{MessageID: fmt.Sprintf("%d", 100+len(c.replies)), Delivered: true}, nil
}

func (c *fakeDeskChatWaveClient) EditMessage(_ context.Context, _ string, params pluginapi.ChatEditMessageParams) (pluginapi.ChatEditMessageResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.edits = append(c.edits, params)
	return pluginapi.ChatEditMessageResult{MessageID: params.MessageID, Edited: true}, nil
}

func (c *fakeDeskChatWaveClient) Typing(_ context.Context, _ string, _ pluginapi.ChatTypingParams) (pluginapi.ChatTypingResult, error) {
	return pluginapi.ChatTypingResult{OK: true}, nil
}

func (c *fakeDeskChatWaveClient) AckAction(_ context.Context, _ string, _ pluginapi.ChatAckActionParams) (pluginapi.ChatAckActionResult, error) {
	return pluginapi.ChatAckActionResult{OK: true}, nil
}

func (c *fakeDeskChatWaveClient) SendNotification(_ context.Context, _ string, _ pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	return pluginapi.NotifySendResult{Delivered: true}, nil
}

func TestTelegramBridgeAppWaveActionsEndToEnd(t *testing.T) {
	ctx := t.Context()

	// Uninitialized App facade fails closed without panicking.
	uninit := newAppChatSurfaceFacade(&App{})
	if uninit == nil {
		t.Fatal("newAppChatSurfaceFacade(&App{}) returned nil")
	}
	if _, err := uninit.GetWaveState(ctx); err == nil {
		t.Fatal("expected error for uninitialized App.GetWaveState")
	}
	if _, err := uninit.UpdateWaveControl(ctx, "mode", "paused"); err == nil {
		t.Fatal("expected error for uninitialized App.UpdateWaveControl")
	}
	nilFacade := newAppChatSurfaceFacade(nil)
	if _, err := nilFacade.GetWaveState(ctx); err == nil {
		t.Fatal("expected error for nil App.GetWaveState")
	}
	if _, err := nilFacade.UpdateWaveControl(ctx, "mode", "paused"); err == nil {
		t.Fatal("expected error for nil App.UpdateWaveControl")
	}

	requireDeskPostgres(t)
	a := openSharedProjectApp(t, filepath.Join(t.TempDir(), "data"), "", "main")
	facade := newAppChatSurfaceFacade(a)
	if facade == nil {
		t.Fatal("newAppChatSurfaceFacade(app) returned nil")
	}

	client := &fakeDeskChatWaveClient{
		batches: []pluginapi.ChatPollOnceResult{{
			NextCursor: "710",
			Events: []pluginapi.ChatInboundEvent{
				{Kind: pluginapi.ChatEventKindCommand, EventID: "701", MessageID: "11", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, Command: "wave"},
				{Kind: pluginapi.ChatEventKindAction, EventID: "702", MessageID: "55", ActionEventID: "act-1", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "w:mode:paused"},
				{Kind: pluginapi.ChatEventKindAction, EventID: "703", MessageID: "55", ActionEventID: "act-2", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "w:parallel:4"},
				{Kind: pluginapi.ChatEventKindAction, EventID: "704", MessageID: "55", ActionEventID: "act-3", UserID: "86481605", ChannelID: "86481605", ChannelScope: pluginapi.ChatChannelScopePrivate, ActionData: "w:budget:25"},
			},
		}},
	}
	bridge, err := plugindesk.NewChatBridge(client, facade, plugindesk.ChatBridgeConfig{
		PluginID: "vrn-plugin-chat-wave",
		Policy: plugins.IngressPolicy{
			AllowedUsers:         map[string]bool{"86481605": true},
			AllowedChannelID:     "86481605",
			AllowRemoteDecisions: true,
		},
		RedactionMode: pluginapi.NotifyRedactionSummary,
	})
	if err != nil {
		t.Fatalf("NewChatBridge: %v", err)
	}

	n, err := bridge.PollOnce(ctx)
	if err != nil || n != 4 {
		t.Fatalf("PollOnce = (%d, %v), want (4, nil)", n, err)
	}
	if len(client.replies) != 1 {
		t.Fatalf("replies = %d, want 1 (%+v)", len(client.replies), client.replies)
	}
	if strings.Contains(client.replies[0].Text, "управление волной недоступно") {
		t.Fatalf("/wave reply unexpectedly returned unavailable error: %q", client.replies[0].Text)
	}
	if !strings.Contains(client.replies[0].Text, "Управление волной") || len(client.replies[0].Buttons) == 0 {
		t.Fatalf("unexpected /wave reply: %+v", client.replies[0])
	}
	if len(client.edits) != 3 {
		t.Fatalf("edits = %d, want 3 (%+v)", len(client.edits), client.edits)
	}
	for i, ed := range client.edits {
		if strings.Contains(ed.Text, "управление волной недоступно") {
			t.Fatalf("edit[%d] unexpectedly returned unavailable error: %q", i, ed.Text)
		}
	}
	finalEdit := client.edits[2]
	if finalEdit.MessageID != "55" {
		t.Fatalf("unexpected final wave_action edit message_id: %q, want 55", finalEdit.MessageID)
	}
	if len(finalEdit.Buttons) == 0 {
		t.Fatalf("expected buttons in final wave_action edit: %+v", finalEdit)
	}
	if !strings.Contains(finalEdit.Text, "`paused`") ||
		!strings.Contains(finalEdit.Text, "**4**") ||
		!strings.Contains(finalEdit.Text, "**25**") {
		t.Fatalf("unexpected final wave_action edit: %+v", finalEdit)
	}

	st, err := facade.GetWaveState(ctx)
	if err != nil {
		t.Fatalf("GetWaveState after PollOnce: %v", err)
	}
	if st.Mode != "paused" || st.MaxParallel != 4 || st.WaveBudget != 25 {
		t.Fatalf("GetWaveState = %+v, want Mode=paused MaxParallel=4 WaveBudget=25", st)
	}
	updated, err := facade.UpdateWaveControl(ctx, "budget", "unlim")
	if err != nil {
		t.Fatalf("UpdateWaveControl(budget, unlim): %v", err)
	}
	if updated.WaveBudget != 0 {
		t.Fatalf("UpdateWaveControl(budget, unlim) = %+v, want WaveBudget=0", updated)
	}
}

func TestTelegramDeskR3GetQuestionOptionsFreeTextA1AndStreaming(t *testing.T) {
	requireDeskPostgres(t)
	a := openSharedProjectApp(t, filepath.Join(t.TempDir(), "data"), "", "main")
	ctx := t.Context()

	facade := newAppChatSurfaceFacade(a)
	if facade == nil {
		t.Fatal("newAppChatSurfaceFacade(app) returned nil")
	}

	taskID := "22222222-2222-4222-8222-222222221354"
	if _, err := a.db.Exec(ctx, `INSERT INTO task (id, kind, title, owner_id) VALUES ($1, 'work', 'A1 свободный ответ', 'local')`, taskID); err != nil {
		t.Fatalf("insert task: %v", err)
	}
	var taskNum int32
	if err := a.db.QueryRow(ctx, `INSERT INTO item (task_id) VALUES ($1) RETURNING number`, taskID).Scan(&taskNum); err != nil {
		t.Fatalf("insert item: %v", err)
	}
	taskKey := fmt.Sprintf("VRN-%d", taskNum)

	seedQuestion := func(extID string, priv bool) int64 {
		t.Helper()
		var msgID int64
		if err := a.db.QueryRow(ctx, `INSERT INTO message (account, thread_key, external_id) VALUES ('local', 'thr-r3', $1) RETURNING id`, extID).Scan(&msgID); err != nil {
			t.Fatalf("insert message: %v", err)
		}
		if _, err := a.db.Exec(ctx, `INSERT INTO letter (id, sender, title, body, private) VALUES ($1, 'agent', 'Выбор', 'body', $2)`, msgID, priv); err != nil {
			t.Fatalf("insert letter: %v", err)
		}
		if _, err := a.db.Exec(ctx, `INSERT INTO message_task (message_id, task_id) VALUES ($1, $2)`, msgID, taskID); err != nil {
			t.Fatalf("insert message_task: %v", err)
		}
		if _, err := a.db.Exec(ctx, `INSERT INTO question (letter_id, plan_rev, options) VALUES ($1, 0, ARRAY['PostgreSQL', 'SQLite'])`, msgID); err != nil {
			t.Fatalf("insert question: %v", err)
		}
		return msgID
	}

	pubID := seedQuestion("r3-pub-q", false)
	privID := seedQuestion("r3-priv-q", true)

	// 1. GetQuestionOptions returns options for public question and fails closed for private question.
	opts, err := facade.GetQuestionOptions(ctx, fmt.Sprintf("%d", pubID))
	if err != nil {
		t.Fatalf("GetQuestionOptions(public): %v", err)
	}
	if !slices.Equal(opts, []string{"PostgreSQL", "SQLite"}) {
		t.Fatalf("GetQuestionOptions(public) = %v, want [PostgreSQL SQLite]", opts)
	}
	if privOpts, err := facade.GetQuestionOptions(ctx, fmt.Sprintf("%d", privID)); err != nil || len(privOpts) != 0 {
		t.Fatalf("GetQuestionOptions(private) = (%v, %v), want (nil, nil)", privOpts, err)
	}

	// 2. Free-text A1 answer via DeskChatFacade succeeds and persists custom text.
	if _, err := facade.AnswerQuestion(ctx, taskKey, fmt.Sprintf("%d", pubID), "Используем отдельный конфиг-файл"); err != nil {
		t.Fatalf("AnswerQuestion(free text): %v", err)
	}
	var stored string
	if err := a.db.QueryRow(ctx, `SELECT COALESCE(answer, '') FROM question WHERE letter_id = $1`, pubID).Scan(&stored); err != nil {
		t.Fatalf("query stored answer: %v", err)
	}
	if stored != "Используем отдельный конфиг-файл" {
		t.Fatalf("stored answer = %q, want %q", stored, "Используем отдельный конфиг-файл")
	}

	// 3. Re-answering the already answered question still fails closed.
	if _, err := facade.AnswerQuestion(ctx, taskKey, fmt.Sprintf("%d", pubID), "Повторный ответ"); err == nil {
		t.Fatal("expected error when re-answering already answered question")
	}
}
