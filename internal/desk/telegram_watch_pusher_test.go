package desk

import (
	"context"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/plugindesk"
)

func waitForDeskTelegramNotifies(t *testing.T, client *fakeDeskTelegramClient, want int) []struct {
	eventType, taskKey, title, summary string
} {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(client.snapshot()) >= want {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	notifies := client.snapshot()
	out := make([]struct {
		eventType, taskKey, title, summary string
	}, len(notifies))
	for i, p := range notifies {
		out[i] = struct {
			eventType, taskKey, title, summary string
		}{
			eventType: p.Event.Attributes["event_type"],
			taskKey:   p.Event.TaskKey,
			title:     p.Event.Title,
			summary:   p.Event.Summary,
		}
	}
	return out
}

func TestTelegramWatchPusher(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	fakeClient := &fakeDeskTelegramClient{}
	rt, bridge := newTestDeskTelegramRuntime(t, fakeClient)
	if added, err := bridge.WatchTask("VRN-1360"); err != nil || !added {
		t.Fatalf("WatchTask(VRN-1360) = (%v, %v), want (true, nil)", added, err)
	}
	if added, err := bridge.WatchTask("PROJ-77"); err != nil || !added {
		t.Fatalf("WatchTask(PROJ-77) = (%v, %v), want (true, nil)", added, err)
	}

	app := &App{
		plugins:   rt,
		warmupCtx: ctx,
	}
	startTelegramWatchPusher(app)
	t.Cleanup(func() {
		cancel()
		_ = app.stream.Shutdown(context.Background())
		app.warmupWG.Wait()
	})

	// Allow subscriber goroutine to attach before publishing.
	time.Sleep(30 * time.Millisecond)

	// 1. Watched task submit -> delivered immediately.
	app.stream.Publish(StreamEvent{Rev: 10, Kind: "submit", Task: "vrn-1360", Part: "R1", Request: 501})
	first := waitForDeskTelegramNotifies(t, fakeClient, 1)
	if len(first) != 1 || first[0].taskKey != "VRN-1360" || !strings.Contains(first[0].title, "Сдана на ревью") {
		t.Fatalf("first notify = %+v, want single VRN-1360 submit", first)
	}
	// 2. Unwatched task submit -> skipped.
	app.stream.Publish(StreamEvent{Rev: 11, Kind: "submit", Task: "VRN-9999", Part: "R1", Request: 502})
	// 3. Private event on watched task -> dropped fail-closed (no notify, no auto-unwatch).
	app.stream.Publish(StreamEvent{Rev: 12, Kind: "close", Task: "PROJ-77", Private: true})
	// 4. Non-significant noise event on watched task -> skipped.
	app.stream.Publish(StreamEvent{Rev: 13, Kind: "coordinator_turn", Task: "VRN-1360"})
	// 5. Public close on watched task -> delivered and automatically unwatched.
	app.stream.Publish(StreamEvent{Rev: 14, Kind: "close", Task: "VRN-1360"})
	got := waitForDeskTelegramNotifies(t, fakeClient, 2)
	// 6. Subsequent submit on auto-unwatched VRN-1360 -> skipped.
	app.stream.Publish(StreamEvent{Rev: 15, Kind: "submit", Task: "VRN-1360", Request: 503})
	// Give any unintended extra notifications time to arrive.
	time.Sleep(80 * time.Millisecond)
	got = waitForDeskTelegramNotifies(t, fakeClient, 2)

	if len(got) != 2 {
		t.Fatalf("notifies = %d (%+v), want exactly 2", len(got), got)
	}
	if got[1].taskKey != "VRN-1360" || !strings.Contains(got[1].title, "Задача закрыта") || !strings.Contains(got[1].summary, "Подписка снята автоматически") {
		t.Fatalf("second notify = %+v, want VRN-1360 close + auto-unwatch", got[1])
	}
	if bridge.IsTaskWatched("VRN-1360") {
		t.Fatal("VRN-1360 should be auto-unwatched after public close event")
	}
	if !bridge.IsTaskWatched("PROJ-77") {
		t.Fatal("PROJ-77 must remain watched because its close event was Private=true")
	}

	// Verify direct fail-closed Private=true guard and nil runtime / missing bridge no-ops.
	handleWatchedTaskStreamEvent(app, StreamEvent{Rev: 19, Kind: "close", Task: "PROJ-77", Private: true})
	if !bridge.IsTaskWatched("PROJ-77") {
		t.Fatal("PROJ-77 must remain watched after direct Private=true event")
	}
	handleWatchedTaskStreamEvent(&App{}, StreamEvent{Rev: 20, Kind: "submit", Task: "PROJ-77"})
	handleWatchedTaskStreamEvent(&App{plugins: plugindesk.NewRuntimeWithTelegramBridge("p", nil)}, StreamEvent{Rev: 21, Kind: "submit", Task: "PROJ-77"})
}
