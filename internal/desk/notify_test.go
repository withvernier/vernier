package desk

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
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
		timeout: 2 * time.Second,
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

	ev1 := NotifyEvent{Level: NotifyLevelL1, Key: "msg-10", Title: "VRN-1 · L1\nУточнение", Body: "Выбрать\tвариант", Rev: 5}
	ev2 := NotifyEvent{Level: NotifyLevelL2, Key: "review-20", Title: "VRN-1 · L2 План", Body: "План v1", Rev: 6}

	// Notify must not block while runner is waiting.
	n.Notify(ev1)
	n.Notify(ev1) // duplicate key must be ignored
	n.Notify(ev2)

	select {
	case <-started:
	case <-time.After(time.Second):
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
	if testing.Short() {
		t.Skip("requires local PostgreSQL")
	}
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
	wantLevels := []string{NotifyLevelL2, NotifyLevelL2, NotifyLevelL1, NotifyLevelL3}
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
