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

type fakeDeskTelegramRPCInvoker struct {
	mu      sync.Mutex
	methods []string
}

func (f *fakeDeskTelegramRPCInvoker) Call(_ context.Context, method string, _ any, out any) error {
	f.mu.Lock()
	f.methods = append(f.methods, method)
	f.mu.Unlock()
	switch ptr := out.(type) {
	case *plugindesk.TelegramPollOnceResult:
		*ptr = plugindesk.TelegramPollOnceResult{NextOffset: 9}
	case *plugindesk.TelegramReplyResult:
		*ptr = plugindesk.TelegramReplyResult{MessageID: 88, ExternalID: "88"}
	default:
		if p, ok := out.(interface{}); ok {
			_ = p
		}
	}
	return nil
}

func TestTelegramBridgeRegistryAdapterAndAppActionsGuards(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	rpc := &fakeDeskTelegramRPCInvoker{}
	adapter := plugindesk.NewRegistryTelegramClient(nil, rpc)
	if res, err := adapter.PollOnce(ctx, plugindesk.DefaultTelegramPluginID, plugindesk.TelegramPollOnceParams{}); err != nil || res.NextOffset != 9 {
		t.Fatalf("adapter.PollOnce = (%+v, %v)", res, err)
	}
	if res, err := adapter.Reply(ctx, plugindesk.DefaultTelegramPluginID, plugindesk.TelegramReplyParams{Text: "Готово"}); err != nil || res.MessageID != 88 {
		t.Fatalf("adapter.Reply = (%+v, %v)", res, err)
	}
	secret := "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
	if _, err := adapter.Reply(ctx, plugindesk.DefaultTelegramPluginID, plugindesk.TelegramReplyParams{Text: "leak=" + secret}); !errors.Is(err, plugins.ErrOutboundSecretBlocked) {
		t.Fatalf("adapter.Reply secret = %v, want ErrOutboundSecretBlocked", err)
	}
	if res, err := adapter.SendNotification(ctx, plugindesk.DefaultTelegramPluginID, pluginapi.NotifySendParams{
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
	if !slices.Equal(rpc.methods, []string{"telegram/poll_once", "telegram/reply", pluginapi.MethodNotifySend}) {
		t.Fatalf("rpc methods = %v", rpc.methods)
	}

	// Uninitialized App actions fail closed without panicking.
	appActs := newAppTelegramActions(&App{})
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

func TestTelegramDeskListPendingA4MergesAndHonestA1CountAndDismissReply(t *testing.T) {
	requireDeskPostgres(t)
	a := openSharedProjectApp(t, filepath.Join(t.TempDir(), "data"), "", "main")
	ctx := t.Context()

	// Seed a task with 7 open public A1 questions so ListPending must return all 7 (no early truncation to 5).
	taskID := "11111111-1111-4111-8111-111111111317"
	if _, err := a.db.Exec(ctx, `INSERT INTO task (id, kind, title, owner_id) VALUES ($1, 'work', 'Вопросы Telegram', 'local')`, taskID); err != nil {
		t.Fatalf("insert task: %v", err)
	}
	var taskNum int32
	if err := a.db.QueryRow(ctx, `INSERT INTO item (task_id) VALUES ($1) RETURNING number`, taskID).Scan(&taskNum); err != nil {
		t.Fatalf("insert item: %v", err)
	}
	taskKey := fmt.Sprintf("VRN-%d", taskNum)
	for i := 1; i <= 7; i++ {
		var msgID int64
		if err := a.db.QueryRow(ctx, `INSERT INTO message (account, thread_key, external_id) VALUES ('local', 'thr-tg', $1) RETURNING id`, fmt.Sprintf("tg-q-%d", i)).Scan(&msgID); err != nil {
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
	bridge := runtime.NewTelegramDeskBridge(runtime.TelegramDeskDeps{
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
		TriggerBatchID: "tg-dismiss-batch",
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
		VALUES ($1, 'recovery_action', 1, 'low', 'tg-dismiss-test', 'digest-1', $2, 'Тестовая карточка', 'summary', '[]'::jsonb, '{}'::jsonb, 'public', 'pending')
		RETURNING id
	`, turn.ID, taskKey).Scan(&cardID); err != nil {
		t.Fatalf("insert coordinator_action_card: %v", err)
	}
	acts := newAppTelegramActions(a).(plugindesk.TelegramCardDeskActions)
	reply, err := acts.DecideActionCard(ctx, cardID, "dismiss")
	if err != nil {
		t.Fatalf("DecideActionCard(dismiss): %v", err)
	}
	if strings.Contains(reply, "принята") {
		t.Fatalf("dismiss reply erroneously says accepted: %q", reply)
	}
}

type fakeDeskTelegramWaveClient struct {
	mu      sync.Mutex
	batches []plugindesk.TelegramPollOnceResult
	replies []plugindesk.TelegramReplyParams
	edits   []plugindesk.TelegramEditMessageParams
}

func (c *fakeDeskTelegramWaveClient) PollOnce(_ context.Context, _ string, _ plugindesk.TelegramPollOnceParams) (plugindesk.TelegramPollOnceResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.batches) == 0 {
		return plugindesk.TelegramPollOnceResult{}, nil
	}
	res := c.batches[0]
	c.batches = c.batches[1:]
	return res, nil
}

func (c *fakeDeskTelegramWaveClient) Reply(_ context.Context, _ string, params plugindesk.TelegramReplyParams) (plugindesk.TelegramReplyResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.replies = append(c.replies, params)
	return plugindesk.TelegramReplyResult{MessageID: int64(100 + len(c.replies)), ExternalID: fmt.Sprintf("%d", 100+len(c.replies))}, nil
}

func (c *fakeDeskTelegramWaveClient) SendNotification(_ context.Context, _ string, _ pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	return pluginapi.NotifySendResult{Delivered: true}, nil
}

func (c *fakeDeskTelegramWaveClient) EditMessage(_ context.Context, _ string, params plugindesk.TelegramEditMessageParams) (plugindesk.TelegramEditMessageResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.edits = append(c.edits, params)
	return plugindesk.TelegramEditMessageResult{MessageID: params.MessageID}, nil
}

func TestTelegramBridgeAppWaveActionsEndToEnd(t *testing.T) {
	ctx := t.Context()

	// Uninitialized App actions satisfy all required interfaces and fail closed without panicking.
	uninit := newAppTelegramActions(&App{})
	if _, ok := uninit.(plugindesk.TelegramExtendedDeskActions); !ok {
		t.Fatal("newAppTelegramActions does not satisfy plugindesk.TelegramExtendedDeskActions")
	}
	if _, ok := uninit.(plugindesk.TelegramCardDeskActions); !ok {
		t.Fatal("newAppTelegramActions does not satisfy plugindesk.TelegramCardDeskActions")
	}
	uninitWave, ok := uninit.(plugindesk.TelegramWaveDeskActions)
	if !ok {
		t.Fatal("newAppTelegramActions does not satisfy plugindesk.TelegramWaveDeskActions")
	}
	if _, err := uninitWave.GetWaveState(ctx); err == nil {
		t.Fatal("expected error for uninitialized App.GetWaveState")
	}
	if _, err := uninitWave.UpdateWaveControl(ctx, "mode", "paused"); err == nil {
		t.Fatal("expected error for uninitialized App.UpdateWaveControl")
	}
	var zeroActions appTelegramActions
	if _, err := zeroActions.GetWaveState(ctx); err == nil {
		t.Fatal("expected error for zero appTelegramActions.GetWaveState")
	}
	if _, err := zeroActions.UpdateWaveControl(ctx, "mode", "paused"); err == nil {
		t.Fatal("expected error for zero appTelegramActions.UpdateWaveControl")
	}

	requireDeskPostgres(t)
	a := openSharedProjectApp(t, filepath.Join(t.TempDir(), "data"), "", "main")
	actions := newAppTelegramActions(a)
	waveActions, ok := actions.(plugindesk.TelegramWaveDeskActions)
	if !ok {
		t.Fatal("newAppTelegramActions(app) does not satisfy plugindesk.TelegramWaveDeskActions")
	}

	client := &fakeDeskTelegramWaveClient{
		batches: []plugindesk.TelegramPollOnceResult{{
			NextOffset: 710,
			Events: []plugindesk.TelegramInboundEvent{
				{Kind: "command", UpdateID: 701, MessageID: 11, UserID: "86481605", ChatID: "86481605", ChatType: "private", Command: "wave"},
				{Kind: "command", UpdateID: 702, MessageID: 55, UserID: "86481605", ChatID: "86481605", ChatType: "private", Command: "wave_action", Action: "mode", Text: "paused"},
				{Kind: "command", UpdateID: 703, MessageID: 55, UserID: "86481605", ChatID: "86481605", ChatType: "private", Command: "wave_action", Action: "parallel", Text: "4"},
				{Kind: "command", UpdateID: 704, MessageID: 55, UserID: "86481605", ChatID: "86481605", ChatType: "private", Command: "wave_action", Action: "budget", Text: "25"},
			},
		}},
	}
	bridge, err := plugindesk.NewTelegramBridge(client, actions, plugindesk.TelegramBridgeConfig{
		Policy: plugins.IngressPolicy{
			AllowedUsers:         map[string]bool{"86481605": true},
			AllowedChannelID:     "86481605",
			AllowRemoteDecisions: true,
		},
		RedactionMode: pluginapi.NotifyRedactionSummary,
	})
	if err != nil {
		t.Fatalf("NewTelegramBridge: %v", err)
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
	if !strings.Contains(client.replies[0].Text, "Управление волной") || client.replies[0].ReplyMarkup == nil {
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
	if finalEdit.MessageID != 55 || finalEdit.ReplyMarkup == nil ||
		!strings.Contains(finalEdit.Text, "<code>paused</code>") ||
		!strings.Contains(finalEdit.Text, "<b>4</b>") ||
		!strings.Contains(finalEdit.Text, "<b>25</b>") {
		t.Fatalf("unexpected final wave_action edit: %+v", finalEdit)
	}

	st, err := waveActions.GetWaveState(ctx)
	if err != nil {
		t.Fatalf("GetWaveState after PollOnce: %v", err)
	}
	if st.Mode != "paused" || st.MaxParallel != 4 || st.WaveBudget != 25 {
		t.Fatalf("GetWaveState = %+v, want Mode=paused MaxParallel=4 WaveBudget=25", st)
	}
	updated, err := waveActions.UpdateWaveControl(ctx, "budget", "unlim")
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

	rawActs := newAppTelegramActions(a)
	qActs, ok := rawActs.(plugindesk.TelegramQuestionDeskActions)
	if !ok {
		t.Fatal("newAppTelegramActions does not implement plugindesk.TelegramQuestionDeskActions")
	}
	if _, ok := rawActs.(plugindesk.TelegramStreamingDeskActions); !ok {
		t.Fatal("newAppTelegramActions does not implement plugindesk.TelegramStreamingDeskActions")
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
	opts, err := qActs.GetQuestionOptions(ctx, fmt.Sprintf("%d", pubID))
	if err != nil || !slices.Equal(opts, []string{"PostgreSQL", "SQLite"}) {
		t.Fatalf("GetQuestionOptions(public) = (%v, %v), want [PostgreSQL SQLite]", opts, err)
	}
	if privOpts, err := qActs.GetQuestionOptions(ctx, fmt.Sprintf("%d", privID)); err != nil || len(privOpts) != 0 {
		t.Fatalf("GetQuestionOptions(private) = (%v, %v), want (nil, nil)", privOpts, err)
	}

	// 2. Free-text A1 answer via Telegram succeeds and persists custom text.
	if _, err := rawActs.AnswerQuestion(ctx, taskKey, fmt.Sprintf("%d", pubID), "Используем отдельный конфиг-файл"); err != nil {
		t.Fatalf("AnswerQuestion(free text via Telegram): %v", err)
	}
	var stored string
	if err := a.db.QueryRow(ctx, `SELECT COALESCE(answer, '') FROM question WHERE letter_id = $1`, pubID).Scan(&stored); err != nil {
		t.Fatalf("query stored answer: %v", err)
	}
	if stored != "Используем отдельный конфиг-файл" {
		t.Fatalf("stored answer = %q, want %q", stored, "Используем отдельный конфиг-файл")
	}

	// 3. Re-answering the already answered question still fails closed.
	if _, err := rawActs.AnswerQuestion(ctx, taskKey, fmt.Sprintf("%d", pubID), "Повторный ответ"); err == nil {
		t.Fatal("expected error when re-answering already answered question")
	}
}
