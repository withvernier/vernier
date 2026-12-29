package desk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"vernier/internal/desk/plugindesk"
	"vernier/internal/desk/transaction"
	"vernier/internal/plugins"
	"vernier/pkg/pluginapi"
)

func TestNotifyEnabledFromEnv(t *testing.T) {
	t.Setenv("VRN_NOTIFY", "")
	if NotifyEnabledFromEnv() {
		t.Fatal("expected disabled by default")
	}
	for _, v := range []string{"1", "true", "TRUE", "yes", "on"} {
		t.Setenv("VRN_NOTIFY", v)
		if !NotifyEnabledFromEnv() {
			t.Fatalf("expected enabled for %q", v)
		}
	}
	for _, v := range []string{"0", "false", "no", "off", "random"} {
		t.Setenv("VRN_NOTIFY", v)
		if NotifyEnabledFromEnv() {
			t.Fatalf("expected disabled for %q", v)
		}
	}
}

func TestBuildNotifyCommandSafety(t *testing.T) {
	payloadTitle := `VRN-136 $(touch /tmp/pwn) "quote"`
	payloadBody := "line1; rm -rf / `whoami` 'single'"

	darwinCmd, err := buildNotifyCommand(context.Background(), "darwin", payloadTitle, payloadBody)
	if err != nil {
		t.Fatalf("darwin buildNotifyCommand: %v", err)
	}
	if !strings.HasSuffix(darwinCmd.Path, "osascript") && darwinCmd.Args[0] != "osascript" {
		t.Fatalf("unexpected darwin binary: %v", darwinCmd.Args)
	}
	for _, arg := range darwinCmd.Args {
		if arg == "sh" || arg == "/bin/sh" || arg == "-c" {
			t.Fatalf("shell invocation forbidden: %v", darwinCmd.Args)
		}
	}
	if len(darwinCmd.Args) < 6 || darwinCmd.Args[3] != "--" || darwinCmd.Args[4] != payloadTitle || darwinCmd.Args[5] != payloadBody {
		t.Fatalf("darwin argv not safely isolated: %#v", darwinCmd.Args)
	}
	// Ensure script body does not interpolate payload
	if strings.Contains(darwinCmd.Args[2], payloadTitle) || strings.Contains(darwinCmd.Args[2], payloadBody) {
		t.Fatalf("payload interpolated into AppleScript: %s", darwinCmd.Args[2])
	}

	linuxCmd, err := buildNotifyCommand(context.Background(), "linux", payloadTitle, payloadBody)
	if err != nil {
		t.Fatalf("linux buildNotifyCommand: %v", err)
	}
	if linuxCmd.Args[0] != "notify-send" || len(linuxCmd.Args) != 4 || linuxCmd.Args[1] != "--" || linuxCmd.Args[2] != payloadTitle || linuxCmd.Args[3] != payloadBody {
		t.Fatalf("linux argv not safely isolated: %#v", linuxCmd.Args)
	}

	if _, err := buildNotifyCommand(context.Background(), "plan9", "t", "b"); err == nil {
		t.Fatal("expected unsupported OS error")
	}
}

func TestOSNotifierDedupAsyncAndWarnOnce(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	var warnings int

	started := make(chan struct{}, 2)
	release := make(chan struct{})

	n := &OSNotifier{
		goos:    "darwin",
		timeout: 15 * time.Second,
		seen:    map[string]struct{}{},
		logf: func(string, ...any) {
			mu.Lock()
			warnings++
			mu.Unlock()
		},
		runner: func(ctx context.Context, goos, title, body string) error {
			started <- struct{}{}
			<-release
			mu.Lock()
			calls = append(calls, title+"|"+body)
			mu.Unlock()
			return errors.New("tool missing")
		},
	}

	ev1 := NotifyEvent{Level: NotifyLevelA1, Key: "msg-10", Title: "VRN-1 · A1\nУточнение", Body: "Выбрать\tвариант", Rev: 5}
	ev2 := NotifyEvent{Level: NotifyLevelA2, Key: "review-20", Title: "VRN-1 · A2 План", Body: "План v1", Rev: 6}

	// Notify must not block while runner is waiting.
	n.Notify(ev1)
	n.Notify(ev1) // duplicate key must be ignored
	n.Notify(ev2)

	select {
	case <-started:
	case <-time.After(15 * time.Second):
		t.Fatal("notifier did not run asynchronously")
	}
	close(release)
	n.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("got %d calls (%v), want 2 after deduplication", len(calls), calls)
	}
	if warnings != 1 {
		t.Fatalf("got %d warnings, want exactly 1", warnings)
	}
	for _, c := range calls {
		if strings.ContainsAny(c, "\r\n\t") {
			t.Fatalf("unsanitized control chars in notification: %q", c)
		}
	}
}

type recordingNotifier struct {
	mu     sync.Mutex
	events []NotifyEvent
}

func (r *recordingNotifier) Notify(ev NotifyEvent) {
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()
}

func (r *recordingNotifier) snapshot() []NotifyEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]NotifyEvent, len(r.events))
	copy(out, r.events)
	return out
}

func TestAppNotifyEventsAndPrivacy(t *testing.T) {
	requireDeskPostgres(t)
	if _, err := exec.LookPath("pg_config"); err != nil {
		t.Skip("pg_config unavailable")
	}
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")

	root, err := os.MkdirTemp("/tmp", "ctx-next-notify-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })

	ctx := context.Background()
	app, err := Open(ctx, root, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)

	// Opt-in disabled by default.
	if app.notifier != nil {
		t.Fatal("notifier must be nil (opt-in disabled) by default")
	}

	rec := &recordingNotifier{}
	app.SetNotifier(rec)

	c := client{handler: app.Handler(testHost)}
	c.read(t)

	// 1. Public pending proposal -> L2 notification.
	c.post(t, Command{Action: "receive", Sender: "Анна", Title: "Новое предложение API", Body: "Добавить уведомления"}, 200)

	// 2. Private proposal -> MUST NOT emit or leak private text.
	c.post(t, Command{Action: "receive", Sender: "Анна", Title: "Секретный заголовок", Body: "Секретный личный текст", Private: true}, 200)

	// 3. Create task (not an L1-L3 pending request -> no notification).
	taskID := c.post(t, Command{Action: "create", Title: "Тестовая задача"}, 200)

	// 4. Present plan -> L2 notification.
	c.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{{Text: "Реализовать R1"}}}, 200)

	// 5. Ask L1 question -> L1 notification.
	c.post(t, Command{Action: "ask", Task: taskID, Title: "Какой формат ответа?", Body: "Выберите вариант", Options: []string{"JSON", "YAML"}}, 200)

	// 6. Private L1 question -> MUST NOT leak private text.
	c.post(t, Command{Action: "ask", Task: taskID, Title: "Секретный вопрос", Body: "Секретное содержимое", Options: []string{"Да", "Нет"}, Private: true}, 200)

	// 7. Approve plan (developer action -> no notification), then raise L3 critical request -> L3 notification.
	var planReqID int64
	for _, tk := range c.Tasks {
		if tk.ID == taskID {
			planReqID = tk.Request
		}
	}
	c.post(t, Command{Action: "approve", ID: planReqID}, 200)
	c.post(t, Command{Action: "critical", Task: taskID, Plan: 1, Part: "R1", Change: "Смена схемы хранения", Body: "Требуется переиндексация"}, 200)

	// 8. Out-of-range standalone receive rev and stale task rev must fail and NOT emit any notification.
	c.post(t, Command{Action: "receive", Rev: c.Rev + 10, Sender: "Анна", Title: "Устаревший", Body: "Не должно отправиться"}, 409)
	c.post(t, Command{Action: "ask", Task: taskID, Rev: 1, Title: "Устаревший вопрос", Body: "Не должно отправиться", Options: []string{"А", "Б"}}, 409)

	events := rec.snapshot()
	if len(events) != 4 {
		t.Fatalf("got %d events (%+v), want 4 (L2 proposal, L2 plan, L1 ask, L3 critical)", len(events), events)
	}
	wantLevels := []string{NotifyLevelA2, NotifyLevelA2, NotifyLevelA1, NotifyLevelA3}
	for i, want := range wantLevels {
		if events[i].Level != want {
			t.Errorf("event[%d] level = %q, want %q (%+v)", i, events[i].Level, want, events[i])
		}
		if strings.Contains(events[i].Title, "Секрет") || strings.Contains(events[i].Body, "Секрет") {
			t.Fatalf("private content leaked into event[%d]: %+v", i, events[i])
		}
		if events[i].Key == "" || events[i].Rev <= 0 {
			t.Errorf("event[%d] missing key or rev: %+v", i, events[i])
		}
	}
}

type fakeDeskChatClient struct {
	mu            sync.Mutex
	notifications []pluginapi.NotifySendParams
	notifyCh      chan pluginapi.NotifySendParams
}

func (f *fakeDeskChatClient) PollOnce(_ context.Context, _ string, _ pluginapi.ChatPollOnceParams) (pluginapi.ChatPollOnceResult, error) {
	return pluginapi.ChatPollOnceResult{}, nil
}

func (f *fakeDeskChatClient) Reply(_ context.Context, _ string, _ pluginapi.ChatReplyParams) (pluginapi.ChatReplyResult, error) {
	return pluginapi.ChatReplyResult{MessageID: "1", Delivered: true}, nil
}

func (f *fakeDeskChatClient) EditMessage(_ context.Context, _ string, p pluginapi.ChatEditMessageParams) (pluginapi.ChatEditMessageResult, error) {
	return pluginapi.ChatEditMessageResult{MessageID: p.MessageID, Edited: true}, nil
}

func (f *fakeDeskChatClient) Typing(_ context.Context, _ string, _ pluginapi.ChatTypingParams) (pluginapi.ChatTypingResult, error) {
	return pluginapi.ChatTypingResult{OK: true}, nil
}

func (f *fakeDeskChatClient) AckAction(_ context.Context, _ string, _ pluginapi.ChatAckActionParams) (pluginapi.ChatAckActionResult, error) {
	return pluginapi.ChatAckActionResult{OK: true}, nil
}

func (f *fakeDeskChatClient) SendNotification(_ context.Context, pluginID string, params pluginapi.NotifySendParams) (pluginapi.NotifySendResult, error) {
	f.mu.Lock()
	f.notifications = append(f.notifications, params)
	idx := len(f.notifications)
	ch := f.notifyCh
	f.mu.Unlock()
	if ch != nil {
		ch <- params
	}
	return pluginapi.NotifySendResult{Delivered: true, MessageID: fmt.Sprintf("chat-%d", idx), Provider: pluginID}, nil
}

func (f *fakeDeskChatClient) snapshot() []pluginapi.NotifySendParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.notifications)
}

func newTestDeskChatRuntime(t *testing.T, client plugindesk.ChatPluginClient) (*plugindesk.Runtime, *plugindesk.ChatBridge) {
	t.Helper()
	const pluginID = "vrn-plugin-chat-test"
	mgr := plugindesk.NewChatBridgeManager(plugindesk.ChatBridgeManagerConfig{
		ProjectID:    "proj-chat-test",
		Source:       stubChatPluginSource{descs: []plugindesk.ChatPluginDescriptor{makeStubChatDesc(pluginID, "86481605")}},
		Facade:       plugindesk.UnimplementedDeskChatFacade{},
		PollInterval: 500 * time.Millisecond,
		ClientFactory: func(_ *plugins.Registry, _ plugindesk.ChatPluginDescriptor, _ plugindesk.ChatBridgeConfig) (plugindesk.ChatPluginClient, func(context.Context) error, error) {
			return client, nil, nil
		},
	})
	mgr.ReconcileAll(context.Background())
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })
	bridge := mgr.Bridge(pluginID)
	if bridge == nil {
		t.Fatalf("ChatBridgeManager failed to start %s", pluginID)
	}
	return plugindesk.NewRuntimeWithChatManager("proj-chat-test", mgr), bridge
}

type fakeDeskTelegramClient = fakeDeskChatClient

func newTestDeskTelegramRuntime(t *testing.T, client plugindesk.ChatPluginClient) (*plugindesk.Runtime, *plugindesk.ChatBridge) {
	return newTestDeskChatRuntime(t, client)
}

func TestNotifyBuildEventMetadata(t *testing.T) {
	ctx := context.Background()

	askEv := buildNotifyEvent(ctx, nil, Command{Action: "ask", Title: "Выбрать формат"}, transaction.Result{Letter: 51}, 12)
	if askEv == nil || askEv.Level != NotifyLevelA1 || askEv.QuestionID != 51 || askEv.ReviewID != 0 || askEv.Action != "ask" || askEv.Private {
		t.Fatalf("unexpected A1 ask event: %+v", askEv)
	}
	if privAsk := buildNotifyEvent(ctx, nil, Command{Action: "ask", Title: "Секрет", Private: true}, transaction.Result{Letter: 52}, 13); privAsk != nil {
		t.Fatalf("private ask (cmd.Private) must return nil, got %+v", privAsk)
	}
	if privResAsk := buildNotifyEvent(ctx, nil, Command{Action: "ask", Title: "Секрет"}, transaction.Result{Letter: 53, Private: true}, 14); privResAsk != nil {
		t.Fatalf("private ask (result.Private) must return nil, got %+v", privResAsk)
	}

	planEv := buildNotifyEvent(ctx, nil, Command{Action: "plan", Rows: []Criteria{{Text: "Шаг 1"}}}, transaction.Result{Request: 301}, 15)
	if planEv == nil || planEv.Level != NotifyLevelA2 || planEv.ReviewID != 301 || planEv.QuestionID != 0 || planEv.Action != "plan" || planEv.Private {
		t.Fatalf("unexpected A2 plan event: %+v", planEv)
	}
	if privPlan := buildNotifyEvent(ctx, nil, Command{Action: "plan", Rows: []Criteria{{Text: "Секрет"}}}, transaction.Result{Request: 302, Private: true}, 16); privPlan != nil {
		t.Fatalf("private plan must return nil, got %+v", privPlan)
	}

	submitEv := buildNotifyEvent(ctx, nil, Command{Action: "submit", Part: "R3", Body: "Готово"}, transaction.Result{Request: 303}, 17)
	if submitEv == nil || submitEv.Level != NotifyLevelA2 || submitEv.ReviewID != 303 || submitEv.Action != "submit" || submitEv.Private {
		t.Fatalf("unexpected A2 submit event: %+v", submitEv)
	}

	critEv := buildNotifyEvent(ctx, nil, Command{Action: "critical", Part: "R1", Change: "Миграция БД"}, transaction.Result{Letter: 88, Request: 304}, 18)
	if critEv == nil || critEv.Level != NotifyLevelA3 || critEv.ReviewID != 304 || critEv.Action != "critical" || critEv.Private {
		t.Fatalf("unexpected A3 critical event: %+v", critEv)
	}
	if privCrit := buildNotifyEvent(ctx, nil, Command{Action: "critical", Part: "R1", Change: "Секрет"}, transaction.Result{Letter: 89, Private: true}, 19); privCrit != nil {
		t.Fatalf("private critical must return nil, got %+v", privCrit)
	}
}

func TestNotifyDeskEventSyncTelegramAndIFC(t *testing.T) {
	ctx := context.Background()
	fakeClient := &fakeDeskChatClient{}
	rt, bridge := newTestDeskChatRuntime(t, fakeClient)

	// Nil runtime and runtime without bridge are clean no-ops.
	var nilRT *plugindesk.Runtime
	if err := nilRT.NotifyDeskEventSync(ctx, plugindesk.DeskNotifyPayload{Level: NotifyLevelA2, ReviewID: 1, Rev: 1}); err != nil {
		t.Fatalf("nil Runtime NotifyDeskEventSync: %v", err)
	}
	emptyRT := plugindesk.NewRuntimeWithChatManager("proj-empty", nil)
	if err := emptyRT.NotifyDeskEventSync(ctx, plugindesk.DeskNotifyPayload{Level: NotifyLevelA2, ReviewID: 1, Rev: 1}); err != nil {
		t.Fatalf("nil manager NotifyDeskEventSync: %v", err)
	}

	// 1. A2 review -> decision.blocked with review_id, rev, gate_level=A2, chat_type=private.
	if err := rt.NotifyDeskEventSync(ctx, plugindesk.DeskNotifyPayload{
		Level:    NotifyLevelA2,
		Action:   "submit",
		TaskKey:  "VRN-1294",
		Title:    "VRN-1294 · A2 Результат R3",
		Body:     "Подключена доставка уведомлений в Telegram",
		ReviewID: 3369,
		Rev:      12700,
	}); err != nil {
		t.Fatalf("NotifyDeskEventSync A2: %v", err)
	}

	// 2. A1 question -> decision.blocked with question_id, gate_level=A1, no review_id.
	if err := rt.NotifyDeskEventSync(ctx, plugindesk.DeskNotifyPayload{
		Level:      NotifyLevelA1,
		Action:     "ask",
		TaskKey:    "VRN-1294",
		Title:      "VRN-1294 · A1 Уточнение",
		Body:       "Выберите стратегию ретраев",
		QuestionID: 777,
		Rev:        12701,
	}); err != nil {
		t.Fatalf("NotifyDeskEventSync A1: %v", err)
	}

	// 3. A3 critical -> P0 priority with gate_level=A3.
	if err := rt.NotifyDeskEventSync(ctx, plugindesk.DeskNotifyPayload{
		Level:    NotifyLevelA3,
		Action:   "critical",
		TaskKey:  "VRN-1294",
		Title:    "VRN-1294 · A3 Критическое изменение",
		Body:     "Требуется ручное подтверждение",
		ReviewID: 4001,
		Rev:      12702,
	}); err != nil {
		t.Fatalf("NotifyDeskEventSync A3: %v", err)
	}

	// 4. Private event -> HARD-DROPPED by 2D IFC (0 outbound calls, 0 stats mutations).
	sentBeforePrivate := bridge.NotifyStats().Sent
	if err := rt.NotifyDeskEventSync(ctx, plugindesk.DeskNotifyPayload{
		Level:    NotifyLevelA2,
		Action:   "plan",
		TaskKey:  "VRN-1294",
		Title:    "Секретный приватный план",
		Body:     "Личные данные не должны попасть в Telegram",
		ReviewID: 9999,
		Rev:      12703,
		Private:  true,
	}); err != nil {
		t.Fatalf("NotifyDeskEventSync private: %v", err)
	}

	notifs := fakeClient.snapshot()
	if len(notifs) != 3 {
		t.Fatalf("got %d outbound Telegram notifications, want 3 (private must be hard-dropped): %+v", len(notifs), notifs)
	}
	if bridge.NotifyStats().Sent != sentBeforePrivate {
		t.Fatalf("private event mutated NotifyStats().Sent: got %d, want %d", bridge.NotifyStats().Sent, sentBeforePrivate)
	}

	// Assert A2 review attributes for inline Approve/Return buttons.
	a2 := notifs[0].Event
	if a2.Kind != pluginapi.NotifyEventDecisionBlocked || a2.TaskKey != "VRN-1294" ||
		a2.Attributes["gate_level"] != NotifyLevelA2 || a2.Attributes["review_id"] != "3369" ||
		a2.Attributes["rev"] != "12700" || a2.Attributes["chat_type"] != "private" {
		t.Fatalf("unexpected A2 plugin event: %+v", a2)
	}

	// Assert A1 question attributes for swipe-reply correlation.
	a1 := notifs[1].Event
	if a1.Kind != pluginapi.NotifyEventDecisionBlocked || a1.Attributes["gate_level"] != NotifyLevelA1 ||
		a1.Attributes["question_id"] != "777" || a1.Attributes["review_id"] != "" || a1.Attributes["rev"] != "12701" {
		t.Fatalf("unexpected A1 plugin event: %+v", a1)
	}

	// Assert A3 critical P0 priority.
	a3 := notifs[2].Event
	if a3.Kind != pluginapi.NotifyEventDecisionBlocked || a3.Priority != pluginapi.NotifyPriorityP0 ||
		a3.Attributes["gate_level"] != NotifyLevelA3 || a3.Attributes["review_id"] != "4001" {
		t.Fatalf("unexpected A3 plugin event: %+v", a3)
	}
}

func TestNotifyTelegramDispatchWhenOSNotifyDisabled(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")

	root, err := os.MkdirTemp("/tmp", "ctx-next-notify-tg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })

	ctx := context.Background()
	app, err := Open(ctx, root, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)

	// Simulate -notify=false: OS desktop notifier stays nil!
	if app.notifier != nil {
		t.Fatal("expected app.notifier == nil when -notify=false")
	}

	fakeClient := &fakeDeskChatClient{notifyCh: make(chan pluginapi.NotifySendParams, 16)}
	rt, _ := newTestDeskChatRuntime(t, fakeClient)
	app.pluginsMu.Lock()
	app.plugins = rt
	app.pluginsMu.Unlock()

	waitNext := func(label string) pluginapi.NotifySendParams {
		t.Helper()
		select {
		case got := <-fakeClient.notifyCh:
			return got
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for Telegram notification (%s)", label)
			return pluginapi.NotifySendParams{}
		}
	}

	c := client{handler: app.Handler(testHost)}
	c.read(t)

	taskID := c.post(t, Command{Action: "create", Title: "Telegram push задача"}, 200)

	// 1. Plan (A2) -> delivered to Telegram even though app.notifier == nil.
	c.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{{Text: "Подключить push"}}}, 200)
	var planReqID int64
	var wantTaskKey string
	for _, tk := range c.Tasks {
		if tk.ID == taskID {
			planReqID = tk.Request
			if tk.Number > 0 {
				wantTaskKey = fmt.Sprintf("VRN-%d", tk.Number)
			}
		}
	}
	if wantTaskKey == "" || planReqID <= 0 {
		t.Fatalf("expected task key and plan request id, got key=%q req=%d", wantTaskKey, planReqID)
	}
	planNotif := waitNext("A2 plan")
	if planNotif.Event.TaskKey != wantTaskKey || planNotif.Event.Attributes["gate_level"] != NotifyLevelA2 ||
		planNotif.Event.Attributes["review_id"] != strconv.FormatInt(planReqID, 10) || planNotif.Event.Attributes["rev"] == "" {
		t.Fatalf("unexpected A2 plan Telegram notification: %+v", planNotif.Event)
	}

	// 2. Public A1 ask -> delivered with question_id.
	c.post(t, Command{Action: "ask", Task: taskID, Title: "Публичный вопрос", Body: "Какой канал?", Options: []string{"A", "B"}}, 200)
	askNotif := waitNext("A1 ask")
	if askNotif.Event.TaskKey != wantTaskKey || askNotif.Event.Attributes["gate_level"] != NotifyLevelA1 ||
		askNotif.Event.Attributes["question_id"] == "" {
		t.Fatalf("unexpected A1 ask Telegram notification: %+v", askNotif.Event)
	}

	// 3. Private A1 ask -> MUST NOT reach Telegram (2D IFC).
	c.post(t, Command{Action: "ask", Task: taskID, Title: "Секретный вопрос", Body: "Личный текст", Options: []string{"Да", "Нет"}, Private: true}, 200)

	// 4. Approve plan & send A3 critical -> proves private ask was skipped and A3 arrives cleanly.
	c.post(t, Command{Action: "approve", ID: planReqID}, 200)
	c.post(t, Command{Action: "critical", Task: taskID, Plan: 1, Part: "R1", Change: "Смена протокола", Body: "Нужен апрув"}, 200)
	critNotif := waitNext("A3 critical")
	if critNotif.Event.TaskKey != wantTaskKey || critNotif.Event.Attributes["gate_level"] != NotifyLevelA3 ||
		critNotif.Event.Priority != pluginapi.NotifyPriorityP0 {
		t.Fatalf("unexpected A3 critical Telegram notification: %+v", critNotif.Event)
	}

	all := fakeClient.snapshot()
	if len(all) != 3 {
		t.Fatalf("got %d Telegram notifications, want exactly 3 (A2 plan, A1 ask, A3 critical): %+v", len(all), all)
	}
	for i, n := range all {
		if strings.Contains(n.Event.Title, "Секрет") || strings.Contains(n.Event.Summary, "Личный") {
			t.Fatalf("private content leaked into Telegram notification[%d]: %+v", i, n.Event)
		}
	}
}

func TestNotifyBuildAskOptionsAndPrivacy(t *testing.T) {
	ctx := context.Background()
	longBody := strings.Repeat("б", maxNotifyAskBodyRunes+40)
	ev := buildNotifyEvent(ctx, nil, Command{
		Action:            "ask",
		Title:             "Какой формат?",
		Body:              longBody,
		Options:           []string{" JSON ", "YAML", "TOML"},
		RecommendedOption: "YAML",
	}, transaction.Result{Letter: 601}, 44)
	if ev == nil || ev.Level != NotifyLevelA1 || ev.QuestionID != 601 {
		t.Fatalf("unexpected ask NotifyEvent: %+v", ev)
	}
	if ev.Title != "Какой формат?" || !strings.HasSuffix(ev.Body, "…") || len([]rune(ev.Body)) != maxNotifyAskBodyRunes {
		t.Fatalf("unexpected title/body: title=%q body_runes=%d", ev.Title, len([]rune(ev.Body)))
	}
	if !slices.Equal(ev.Options, []string{"JSON", "YAML", "TOML"}) || ev.Recommended != 2 {
		t.Fatalf("got options=%v recommended=%d, want [JSON YAML TOML] and 2", ev.Options, ev.Recommended)
	}

	noRec := buildNotifyEvent(ctx, nil, Command{
		Action: "ask", Title: "Без рекомендации", Body: "Тело", Options: []string{"А", "Б"},
	}, transaction.Result{Letter: 602}, 45)
	if noRec == nil || noRec.Recommended != 0 || !slices.Equal(noRec.Options, []string{"А", "Б"}) {
		t.Fatalf("unexpected ask without recommendation: %+v", noRec)
	}

	// 2D IFC fail-closed: Private ask with options must return nil.
	if priv := buildNotifyEvent(ctx, nil, Command{
		Action: "ask", Title: "Секрет", Body: "Личное", Options: []string{"Да", "Нет"}, RecommendedOption: "Да", Private: true,
	}, transaction.Result{Letter: 603}, 46); priv != nil {
		t.Fatalf("private ask (cmd.Private) must be dropped, got %+v", priv)
	}
	if privRes := buildNotifyEvent(ctx, nil, Command{
		Action: "ask", Title: "Секрет", Body: "Личное", Options: []string{"Да", "Нет"}, RecommendedOption: "Да",
	}, transaction.Result{Letter: 604, Private: true}, 47); privRes != nil {
		t.Fatalf("private ask (result.Private) must be dropped, got %+v", privRes)
	}
}
