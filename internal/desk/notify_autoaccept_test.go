package desk

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/plugindesk"
	"vernier/internal/desk/transaction"
	"vernier/pkg/pluginapi"
)

func TestNotifyDeskEventProposalLetterIDAndWire(t *testing.T) {
	ctx := context.Background()

	// Pending proposal emits A2 NotifyEvent with LetterID populated.
	ev := buildNotifyEvent(ctx, nil, Command{
		Action: "receive",
		Sender: "Анна",
		Title:  "Новое предложение",
		Body:   "Добавить кнопки в Telegram",
	}, transaction.Result{Letter: 412}, 12800)
	if ev == nil || ev.Level != NotifyLevelA2 || ev.Action != "receive" ||
		ev.LetterID != 412 || ev.ReviewID != 0 || ev.QuestionID != 0 || ev.Key != "msg-412" {
		t.Fatalf("unexpected pending proposal NotifyEvent: %+v", ev)
	}

	// Already linked / auto-accepted proposal (res.Task != ""), explicit c.Task, reply, or private must be suppressed.
	suppressed := []struct {
		name string
		cmd  Command
		res  transaction.Result
	}{
		{"auto_accepted_task", Command{Action: "receive", Title: "Авто"}, transaction.Result{Letter: 413, Task: "task-1"}},
		{"explicit_task", Command{Action: "receive", Task: "task-1", Title: "К задаче"}, transaction.Result{Letter: 414}},
		{"reply_letter", Command{Action: "receive", ID: 10, Title: "Ответ"}, transaction.Result{Letter: 415}},
		{"private_cmd", Command{Action: "receive", Title: "Секрет", Private: true}, transaction.Result{Letter: 416}},
		{"private_res", Command{Action: "receive", Title: "Секрет"}, transaction.Result{Letter: 417, Private: true}},
	}
	for _, tc := range suppressed {
		if got := buildNotifyEvent(ctx, nil, tc.cmd, tc.res, 12801); got != nil {
			t.Fatalf("%s: expected nil NotifyEvent, got %+v", tc.name, got)
		}
	}

	// Wire check: DeskNotifyPayload.LetterID maps to attributes["letter_id"] and dedupeKey "A2:letter:<id>".
	fakeClient := &fakeDeskTelegramClient{}
	rt, bridge := newTestDeskTelegramRuntime(t, fakeClient)
	if err := rt.NotifyDeskEventSync(ctx, plugindesk.DeskNotifyPayload{
		Level:    NotifyLevelA2,
		Action:   "receive",
		Title:    ev.Title,
		Body:     ev.Body,
		LetterID: 412,
		Rev:      12800,
	}); err != nil {
		t.Fatalf("NotifyDeskEventSync(pending proposal): %v", err)
	}

	// Private proposal must be hard-dropped fail-closed by 2D IFC.
	sentBeforePrivate := bridge.NotifyStats().Sent
	if err := rt.NotifyDeskEventSync(ctx, plugindesk.DeskNotifyPayload{
		Level:    NotifyLevelA2,
		Action:   "receive",
		Title:    "Секретное предложение",
		Body:     "Личный текст",
		LetterID: 413,
		Rev:      12801,
		Private:  true,
	}); err != nil {
		t.Fatalf("NotifyDeskEventSync(private proposal): %v", err)
	}
	if bridge.NotifyStats().Sent != sentBeforePrivate {
		t.Fatalf("private proposal mutated NotifyStats().Sent: got %d, want %d", bridge.NotifyStats().Sent, sentBeforePrivate)
	}

	// Merge notification with accidental LetterID must not emit letter_id attribute.
	if err := rt.NotifyDeskEventSync(ctx, plugindesk.DeskNotifyPayload{
		Kind:      pluginapi.NotifyEventShiftSummary,
		EventType: "merge_completed",
		TaskKey:   "VRN-1329",
		Title:     "VRN-1329 влита в main",
		LetterID:  414,
		Rev:       12802,
	}); err != nil {
		t.Fatalf("NotifyDeskEventSync(merge): %v", err)
	}

	notifs := fakeClient.snapshot()
	if len(notifs) != 2 {
		t.Fatalf("got %d notifications, want 2 (pending proposal + merge): %+v", len(notifs), notifs)
	}
	propEv := notifs[0].Event
	if propEv.Kind != pluginapi.NotifyEventDecisionBlocked ||
		propEv.Attributes["gate_level"] != NotifyLevelA2 ||
		propEv.Attributes["action"] != "receive" ||
		propEv.Attributes["letter_id"] != "412" ||
		propEv.Attributes["rev"] != "12800" ||
		propEv.Attributes["review_id"] != "" ||
		propEv.Attributes["question_id"] != "" ||
		propEv.DedupeKey != "A2:letter:412" {
		t.Fatalf("unexpected proposal plugin NotifyEvent: %+v", propEv)
	}
	if got := notifs[1].Event.Attributes["letter_id"]; got != "" {
		t.Fatalf("merge event must not include letter_id, got %q", got)
	}
}

func openAutoAcceptNotifyApp(t *testing.T) (*App, *recordingNotifier, *fakeDeskTelegramClient) {
	t.Helper()
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")

	root, err := os.MkdirTemp("/tmp", "ctx-next-notify-auto-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })

	app, err := Open(context.Background(), root, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)

	rec := &recordingNotifier{}
	app.SetNotifier(rec)

	fakeClient := &fakeDeskTelegramClient{notifyCh: make(chan pluginapi.NotifySendParams, 16)}
	rt, _ := newTestDeskTelegramRuntime(t, fakeClient)
	app.pluginsMu.Lock()
	app.plugins = rt
	app.pluginsMu.Unlock()
	return app, rec, fakeClient
}

func setDeskAutonomyMode(t *testing.T, app *App, level, mode, stage string) {
	t.Helper()
	_, err := app.db.Exec(context.Background(), `
		UPDATE coordinator_settings
		SET control_level = $1,
		    autonomy_mode = $2,
		    auto_stage = $3,
		    max_auto_risk = 'standard',
		    audit_sample_pct = 0,
		    chief_enabled = false,
		    hedwig_policy = 'warn'
		WHERE id = 1
	`, level, mode, stage)
	if err != nil {
		t.Fatalf("update coordinator_settings: %v", err)
	}
}

func TestNotifyDeskEventAutoAcceptSuppressesReceiveAndPlan(t *testing.T) {
	app, rec, fakeClient := openAutoAcceptNotifyApp(t)
	ctx := context.Background()
	c := client{handler: app.Handler(testHost)}
	c.read(t)

	// Enable A2 autopilot so low-risk proposal and plan are auto-accepted in the same transaction.
	setDeskAutonomyMode(t, app, "a2", "semi_auto", "review")

	// 1. Auto-accepted proposal (receive) must NOT emit any A2 push.
	autoTaskID := c.post(t, Command{
		Action: "receive",
		Sender: "Анна",
		Title:  "Авто-предложение низкого риска",
		Body:   "Обновить документацию",
	}, 200)
	if autoTaskID == "" {
		t.Fatal("expected proposal to be auto-accepted into a task")
	}

	// 2. Auto-accepted plan must NOT emit any A2 push.
	c.post(t, Command{
		Action: "plan",
		Task:   autoTaskID,
		Rows:   []Criteria{{Text: "Обновить документацию"}},
	}, 200)

	var decided bool
	if err := app.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM review_request r
			JOIN decision d ON d.request_id = r.id AND d.verdict = 'approve'
			WHERE r.task_id = $1::uuid AND r.part IS NULL
		)
	`, autoTaskID).Scan(&decided); err != nil {
		t.Fatalf("check auto-accepted plan decision: %v", err)
	}
	if !decided {
		t.Fatal("expected plan to be auto-accepted in transaction")
	}

	// Disable autopilot so the next proposal remains genuinely pending.
	setDeskAutonomyMode(t, app, "a0", "strict", "manual")

	// 3. Pending proposal (receive) MUST emit A2 push with letter_id to both OS notifier and Telegram.
	c.post(t, Command{
		Action: "receive",
		Sender: "Анна",
		Title:  "Ручное предложение",
		Body:   "Ожидает решения оператора",
	}, 200)

	var pendingLetterID int64
	if err := app.db.QueryRow(ctx, `
		SELECT id FROM letter WHERE title = 'Ручное предложение' ORDER BY id DESC LIMIT 1
	`).Scan(&pendingLetterID); err != nil || pendingLetterID <= 0 {
		t.Fatalf("lookup pending proposal letter_id: id=%d err=%v", pendingLetterID, err)
	}

	var tgNotif pluginapi.NotifySendParams
	select {
	case tgNotif = <-fakeClient.notifyCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for pending proposal Telegram notification")
	}

	wantLetterID := strconv.FormatInt(pendingLetterID, 10)
	if tgNotif.Event.Kind != pluginapi.NotifyEventDecisionBlocked ||
		tgNotif.Event.Attributes["gate_level"] != NotifyLevelA2 ||
		tgNotif.Event.Attributes["action"] != "receive" ||
		tgNotif.Event.Attributes["letter_id"] != wantLetterID ||
		tgNotif.Event.Attributes["rev"] == "" ||
		tgNotif.Event.DedupeKey != fmt.Sprintf("A2:letter:%d", pendingLetterID) {
		t.Fatalf("unexpected Telegram notification for pending proposal: %+v", tgNotif.Event)
	}

	// Exactly 1 notification total: auto-accepted receive and plan produced zero phantom pushes.
	if got := fakeClient.snapshot(); len(got) != 1 {
		t.Fatalf("got %d Telegram notifications, want 1 (auto-accepted receive/plan must be suppressed): %+v", len(got), got)
	}
	events := rec.snapshot()
	if len(events) != 1 || events[0].LetterID != pendingLetterID || events[0].Action != "receive" {
		t.Fatalf("got %d OS notifier events (%+v), want 1 pending proposal event with LetterID=%d", len(events), events, pendingLetterID)
	}
}

func TestNotifyDeskEventAutoAcceptSuppressesDecidedSubmitAndPlanTx(t *testing.T) {
	app, _, _ := openAutoAcceptNotifyApp(t)
	ctx := context.Background()
	c := client{handler: app.Handler(testHost)}
	c.read(t)

	taskID := c.post(t, Command{Action: "create", Title: "Проверка submit/plan в tx"}, 200)
	c.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{{Text: "Реализовать R1"}}}, 200)

	var reqID int64
	for _, tk := range c.Tasks {
		if tk.ID == taskID {
			reqID = tk.Request
		}
	}
	if reqID <= 0 {
		t.Fatalf("expected pending review_request for task %s", taskID)
	}

	err := pgx.BeginFunc(ctx, app.db, func(tx pgx.Tx) error {
		// Before decision exists, both plan and submit emit A2 notifications.
		if ev := buildNotifyEvent(ctx, tx, Command{Action: "plan", Task: taskID}, transaction.Result{Task: taskID, Request: reqID}, 100); ev == nil || ev.ReviewID != reqID {
			t.Fatalf("expected pending plan NotifyEvent, got %+v", ev)
		}
		if ev := buildNotifyEvent(ctx, tx, Command{Action: "submit", Task: taskID, Part: "R1"}, transaction.Result{Task: taskID, Request: reqID}, 101); ev == nil || ev.ReviewID != reqID {
			t.Fatalf("expected pending submit NotifyEvent, got %+v", ev)
		}

		// Record an auto-accept decision in the same transaction.
		reason := "Принято автоматически"
		if err := dbgen.New(tx).AutonomyInsertDecision(ctx, dbgen.AutonomyInsertDecisionParams{
			RequestID: reqID,
			ActorID:   transaction.AutonomyActorSystem,
			Verdict:   "approve",
			Reason:    &reason,
		}); err != nil {
			return err
		}

		// Once decided in the same transaction, both plan and submit A2 pushes must be suppressed.
		if ev := buildNotifyEvent(ctx, tx, Command{Action: "plan", Task: taskID}, transaction.Result{Task: taskID, Request: reqID}, 102); ev != nil {
			t.Fatalf("auto-accepted plan must suppress NotifyEvent, got %+v", ev)
		}
		if ev := buildNotifyEvent(ctx, tx, Command{Action: "submit", Task: taskID, Part: "R1"}, transaction.Result{Task: taskID, Request: reqID}, 103); ev != nil {
			t.Fatalf("auto-accepted submit must suppress NotifyEvent, got %+v", ev)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("tx check failed: %v", err)
	}
}
