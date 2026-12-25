package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"vernier/internal/desk/events"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/desk/transaction"

	"github.com/tmaxmax/go-sse"
)

func openSSEStreamWithAuth(t *testing.T, ctx context.Context, rawURL, lastEventID, bearer, actor string) (*http.Response, <-chan sse.Event, <-chan error) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Accept", "text/event-stream")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	} else if actor != "" {
		req.Header.Set("X-VRN-Actor", actor)
	}
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	hc := &http.Client{Timeout: 0, Transport: &http.Transport{Proxy: nil}}
	res, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		t.Fatalf("GET %s: HTTP %d", rawURL, res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		res.Body.Close()
		t.Fatalf("GET %s: Content-Type=%q, want text/event-stream", rawURL, ct)
	}
	events := make(chan sse.Event, 32)
	done := make(chan error, 1)
	go func() {
		defer close(events)
		defer close(done)
		for ev, err := range sse.Read(res.Body, nil) {
			if err != nil {
				done <- err
				return
			}
			select {
			case events <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()
	return res, events, done
}

func openSSEStream(t *testing.T, ctx context.Context, rawURL, lastEventID string) (*http.Response, <-chan sse.Event, <-chan error) {
	return openSSEStreamWithAuth(t, ctx, rawURL, lastEventID, "", "")
}

func nextEventOfType(t *testing.T, ch <-chan sse.Event, wantType string, timeout time.Duration) sse.Event {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("SSE stream closed before receiving %q event", wantType)
			}
			if wantType == "" || ev.Type == wantType {
				return ev
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for SSE event %q", wantType)
		}
	}
}

func decodeStreamEvent(t *testing.T, raw string) StreamEvent {
	t.Helper()
	var ev StreamEvent
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatalf("invalid StreamEvent JSON %q: %v", raw, err)
	}
	return ev
}

func TestEventBrokerPublishReplayHeartbeatShutdown(t *testing.T) {
	broker := events.NewEventBroker(30 * time.Millisecond)
	broker.ObserveRev(5)

	srv := httptest.NewServer(broker)
	defer srv.Close()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = broker.Shutdown(ctx)
	}()

	ctx, cancel := context.WithCancel(context.Background())
	res, events, _ := openSSEStream(t, ctx, srv.URL, "")
	defer res.Body.Close()

	// Initial connected event carries current rev.
	first := nextEventOfType(t, events, "update", 15*time.Second)
	if first.LastEventID != "5" {
		t.Fatalf("initial event id=%q, want 5", first.LastEventID)
	}
	initEv := decodeStreamEvent(t, first.Data)
	if initEv.Rev != 5 || initEv.Kind != "connected" || initEv.TS == "" {
		t.Fatalf("unexpected initial event: %+v", initEv)
	}

	// Heartbeat ping arrives automatically.
	ping := nextEventOfType(t, events, "ping", 15*time.Second)
	if !strings.Contains(ping.Data, `"ts"`) {
		t.Fatalf("unexpected ping payload: %q", ping.Data)
	}

	// Publish two events live.
	broker.Publish(StreamEvent{Rev: 6, Kind: "mail", Letter: 41})
	broker.Publish(StreamEvent{Rev: 7, Kind: "decision", Task: "task-1", Request: 9})

	ev6 := decodeStreamEvent(t, nextEventOfType(t, events, "update", 15*time.Second).Data)
	ev7 := decodeStreamEvent(t, nextEventOfType(t, events, "update", 15*time.Second).Data)
	if ev6.Rev != 6 || ev6.Kind != "mail" || ev6.Letter != 41 {
		t.Fatalf("unexpected ev6: %+v", ev6)
	}
	if ev7.Rev != 7 || ev7.Kind != "decision" || ev7.Task != "task-1" || ev7.Request != 9 {
		t.Fatalf("unexpected ev7: %+v", ev7)
	}

	// Cancel first client cleanly.
	cancel()
	res.Body.Close()

	// Reconnect with Last-Event-ID: 6 replays event 7 immediately.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	res2, events2, _ := openSSEStream(t, ctx2, srv.URL, "6")
	defer res2.Body.Close()
	replayed := nextEventOfType(t, events2, "update", 15*time.Second)
	repEv := decodeStreamEvent(t, replayed.Data)
	if replayed.LastEventID != "7" || repEv.Rev != 7 || repEv.Kind != "decision" {
		t.Fatalf("unexpected replayed event: id=%q %+v", replayed.LastEventID, repEv)
	}

	// Reconnect with Last-Event-ID equal to latest rev gets connected event immediately (no hang).
	ctx3, cancel3 := context.WithCancel(context.Background())
	defer cancel3()
	res3, events3, _ := openSSEStream(t, ctx3, srv.URL, "7")
	defer res3.Body.Close()
	latest := decodeStreamEvent(t, nextEventOfType(t, events3, "update", 15*time.Second).Data)
	if latest.Rev != 7 || latest.Kind != "connected" {
		t.Fatalf("unexpected latest connected event: %+v", latest)
	}

	// Shutdown terminates all active streams promptly.
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutCancel()
	if err := broker.Shutdown(shutCtx); err != nil {
		t.Fatalf("broker.Shutdown: %v", err)
	}
	select {
	case _, ok := <-events2:
		if ok {
			// Drain remaining buffered event then expect close.
			for range events2 {
			}
		}
	case <-time.After(15 * time.Second):
		t.Fatal("active SSE stream did not close after Shutdown")
	}

	// New request after Shutdown gets 503.
	reqAfter, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	resAfter, err := http.DefaultClient.Do(reqAfter)
	if err != nil {
		t.Fatal(err)
	}
	resAfter.Body.Close()
	if resAfter.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("post-shutdown status=%d, want 503", resAfter.StatusCode)
	}
}

func TestEventsEndpointClearsWriteTimeout(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := l.Addr().String()
	app := &App{stream: events.WithBroker(events.NewEventBroker(35 * time.Millisecond))}
	srv := &http.Server{
		Handler:      app.Handler(host),
		WriteTimeout: 120 * time.Millisecond,
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve(l) }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res, events, _ := openSSEStreamWithAuth(t, ctx, "http://"+host+"/api/events", "", app.OperatorToken(), "")
	defer res.Body.Close()

	// Consume initial connected event.
	_ = nextEventOfType(t, events, "update", 15*time.Second)

	// Wait longer than WriteTimeout (120ms) and publish a live event.
	time.Sleep(180 * time.Millisecond)
	app.stream.Publish(StreamEvent{Rev: 2, Kind: "revision"})

	got := decodeStreamEvent(t, nextEventOfType(t, events, "update", 15*time.Second).Data)
	if got.Rev != 2 {
		t.Fatalf("got rev=%d after WriteTimeout window, want 2", got.Rev)
	}

	// ShutdownEvents before srv.Shutdown finishes promptly even with active SSE client.
	start := time.Now()
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutCancel()
	if err := app.ShutdownEvents(shutCtx); err != nil {
		t.Fatalf("ShutdownEvents: %v", err)
	}
	if err := srv.Shutdown(shutCtx); err != nil {
		t.Fatalf("srv.Shutdown: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("shutdown took %v, expected prompt termination", elapsed)
	}
	<-serveDone
}

func TestEventsPostgresPostCommitAndGitWatch(t *testing.T) {
	requireDeskPostgres(t)
	if _, err := exec.LookPath("pg_config"); err != nil {
		t.Skip("pg_config unavailable")
	}
	t.Setenv("VRN_OV_URL", "")
	t.Setenv("VRN_OV_HUB_REPO", "")

	root, err := os.MkdirTemp("/tmp", "ctx-next-sse-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	t.Setenv("HOME", root)

	repoDir := t.TempDir()
	gitRun := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Tester",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	gitRun("init", "-b", "main", "--template=")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("init\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitRun("add", "README.md")
	gitRun("commit", "-m", "initial")

	app, err := OpenProject(t.Context(), root, repoDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := l.Addr().String()
	baseURL := "http://" + host
	handler := app.Handler(host)
	// Only action commits and the explicit Git observations drive this stream.
	app.coordination().StopCoordinatorChief()
	app.coordination().StopCoordinatorIntake()
	app.coordination().StopCoordinator()
	srv := &http.Server{Handler: handler, WriteTimeout: 25 * time.Second}
	go func() { _ = srv.Serve(l) }()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = app.ShutdownEvents(shutCtx)
		_ = srv.Shutdown(shutCtx)
	}()

	postAction := func(cmd Command, wantStatus int) transaction.Result {
		t.Helper()
		body, _ := json.Marshal(cmd)
		req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/action", bytes.NewReader(body))
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
		req.Header.Set("Origin", baseURL)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != wantStatus {
			t.Fatalf("%s: got HTTP %d, want %d", cmd.Action, res.StatusCode, wantStatus)
		}
		var out transaction.Result
		if wantStatus == http.StatusOK {
			if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res, events, _ := openSSEStreamWithAuth(t, ctx, baseURL+"/api/events", "", app.OperatorToken(), "")
	defer res.Body.Close()

	initEv := decodeStreamEvent(t, nextEventOfType(t, events, "update", 15*time.Second).Data)
	if initEv.Rev != 1 || initEv.Kind != "connected" {
		t.Fatalf("unexpected initial event: %+v", initEv)
	}

	// 1. Committed action publishes immediately.
	created := assertSSEOmitsPrivateTextAndRolledBackEvents(t, postAction, app, events)

	// 4. observeGit publishes kind="git" strictly after committing git_proof.
	assertGitProofPublishesOnlyAfterMerge(t, postAction, created, events, gitRun, app, repoDir)
}

func assertSSEOmitsPrivateTextAndRolledBackEvents(t *testing.T, postAction func(cmd Command, wantStatus int) transaction.Result, app *App, events <-chan sse.Event) transaction.Result {
	t.Helper()
	created := postAction(Command{Action: "create", Rev: 1, Repo: app.project, Title: "SSE Task"}, http.StatusOK)
	ev2 := decodeStreamEvent(t, nextEventOfType(t, events, "update", 15*time.Second).Data)
	if ev2.Rev != 2 || ev2.Task != created.Task {
		t.Fatalf("unexpected create event: %+v", ev2)
	}

	// 2. Private letter publishes only metadata (never leaks private title/body).
	secretTitle := "CONFIDENTIAL_TITLE_XYZ"
	secretBody := "CONFIDENTIAL_BODY_SECRET_123"
	recRes := postAction(Command{Action: "receive", Rev: 2, Title: secretTitle, Body: secretBody, Private: true}, http.StatusOK)
	rawEv3 := nextEventOfType(t, events, "update", 15*time.Second)
	if strings.Contains(rawEv3.Data, secretTitle) || strings.Contains(rawEv3.Data, secretBody) {
		t.Fatalf("private letter content leaked in SSE event: %s", rawEv3.Data)
	}
	ev3 := decodeStreamEvent(t, rawEv3.Data)
	if ev3.Rev != 3 || ev3.Kind != "mail" || ev3.Letter != recRes.Letter {
		t.Fatalf("unexpected mail event: %+v", ev3)
	}

	// 3. Rolled-back transactions (409 stale and 400 validation error) must NOT emit any SSE event.
	postAction(Command{Action: "create", Rev: 1, Repo: app.project, Title: "Stale"}, http.StatusConflict)
	postAction(Command{Action: "create", Rev: 3, Repo: app.project, Title: ""}, http.StatusBadRequest)
	select {
	case ev := <-events:
		if ev.Type == "update" {
			t.Fatalf("rolled-back transaction emitted spurious SSE event: %+v", ev)
		}
	case <-time.After(120 * time.Millisecond):
	}
	return created
}

func assertGitProofPublishesOnlyAfterMerge(t *testing.T, postAction func(cmd Command, wantStatus int) transaction.Result, created transaction.Result, events <-chan sse.Event, gitRun func(args ...string) string, app *App, repoDir string) {
	t.Helper()
	planRes := postAction(Command{
		Action: "plan",
		Rev:    3,
		Task:   created.Task,
		Rows:   []Criteria{{Text: "Deliver commit", Paths: []string{"feature.txt"}}},
	}, http.StatusOK)
	ev4 := decodeStreamEvent(t, nextEventOfType(t, events, "update", 15*time.Second).Data)
	if ev4.Rev != 4 || ev4.Kind != "decision" {
		t.Fatalf("unexpected plan event: %+v", ev4)
	}

	postAction(Command{Action: "approve", Rev: 4, ID: planRes.Request}, http.StatusOK)
	ev5 := decodeStreamEvent(t, nextEventOfType(t, events, "update", 15*time.Second).Data)
	if ev5.Rev != 5 || ev5.Kind != "decision" {
		t.Fatalf("unexpected plan approval event: %+v", ev5)
	}

	// Create a feature branch from main, register run, then commit and submit it.
	gitRun("checkout", "-b", "feat/sse-test")
	baseSHA := gitRun("rev-parse", "HEAD")

	repoPath := app.repos[app.project].Path
	startRes := postAction(Command{
		Action: "start",
		Rev:    5,
		Task:   created.Task,
		Part:   "R1",
		SHA:    baseSHA,
		Branch: "feat/sse-test",
		Root:   repoPath,
	}, http.StatusOK)
	ev6 := decodeStreamEvent(t, nextEventOfType(t, events, "update", 15*time.Second).Data)
	if ev6.Rev != 6 || ev6.Kind != "revision" {
		t.Fatalf("unexpected run start event: %+v", ev6)
	}

	if err := os.WriteFile(filepath.Join(repoDir, "feature.txt"), []byte("ok\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitRun("add", "feature.txt")
	gitRun("commit", "-m", "add feature")
	featSHA := gitRun("rev-parse", "HEAD")

	subRes := postAction(Command{
		Action: "submit",
		Rev:    6,
		Run:    startRes.Run,
		Task:   created.Task,
		Part:   "R1",
		SHA:    featSHA,
		Branch: "feat/sse-test",
		Root:   repoPath,
		Body:   "feature ready",
	}, http.StatusOK)
	ev7 := decodeStreamEvent(t, nextEventOfType(t, events, "update", 15*time.Second).Data)
	if ev7.Rev != 7 || ev7.Kind != "decision" {
		t.Fatalf("unexpected submit event: %+v", ev7)
	}

	postAction(Command{Action: "approve", Rev: 7, ID: subRes.Request}, http.StatusOK)
	ev8 := decodeStreamEvent(t, nextEventOfType(t, events, "update", 15*time.Second).Data)
	if ev8.Rev != 8 || ev8.Kind != "decision" {
		t.Fatalf("unexpected result approval event: %+v", ev8)
	}

	// Before merge into main, observeGit does nothing and emits no event.
	if err := app.mergeService().ObserveGit(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-events:
		if ev.Type == "update" {
			t.Fatalf("observeGit before merge emitted unexpected event: %+v", ev)
		}
	case <-time.After(100 * time.Millisecond):
	}

	// Merge into main, then observeGit commits git_proof and publishes kind="git".
	gitRun("checkout", "main")
	gitRun("merge", "--ff-only", "feat/sse-test")
	if err := app.mergeService().ObserveGit(t.Context()); err != nil {
		t.Fatal(err)
	}
	gitEv := decodeStreamEvent(t, nextEventOfType(t, events, "update", 15*time.Second).Data)
	if gitEv.Rev != 9 || gitEv.Kind != "git" {
		t.Fatalf("unexpected gitwatch SSE event: %+v", gitEv)
	}
	_ = fmt.Sprintf("verified rev %d", gitEv.Rev)
}

func TestMergePrewarmSSETriggerFiltering(t *testing.T) {
	cases := []struct {
		name string
		ev   StreamEvent
		want bool
	}{
		{"approve_or_decide_task", StreamEvent{Kind: "decision", Task: "task-1"}, true},
		{"decide_batch", StreamEvent{Kind: "decision"}, true},
		{"git_event", StreamEvent{Kind: "git"}, true},
		{"verify_git_task", StreamEvent{Kind: "git", Task: "task-1"}, true},
		{"decision_letter_reply", StreamEvent{Kind: "decision", Letter: 7}, false},
		{"decision_publication_only", StreamEvent{Kind: "decision", Request: 9}, false},
		{"revision_non_merge", StreamEvent{Kind: "revision", Task: "task-1"}, false},
		{"mail_event", StreamEvent{Kind: "mail", Letter: 3}, false},
		{"coordinator_event", StreamEvent{Kind: "coordinator"}, false},
		{"connected_event", StreamEvent{Kind: "connected"}, false},
	}
	for _, tc := range cases {
		if got := integration.ShouldTriggerMergePrewarmEvent(tc.ev); got != tc.want {
			t.Fatalf("%s: ShouldTriggerMergePrewarmEvent(%+v)=%v, want %v", tc.name, tc.ev, got, tc.want)
		}
	}

	f := newMergeFixture(t)
	waitIdle := func() {
		t.Helper()
		wCtx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		if err := f.app.mergeService().WaitMergePrewarmIdle(wCtx); err != nil {
			t.Fatalf("WaitMergePrewarmIdle: %v", err)
		}
	}
	waitIdle()
	before := f.app.mergeService().MergePrewarmCompletedCount()
	for _, ev := range []StreamEvent{
		{Rev: 901, Kind: "revision", Task: "t-plan"},
		{Rev: 902, Kind: "mail", Letter: 11},
		{Rev: 903, Kind: "coordinator"},
		{Rev: 904, Kind: "decision", Letter: 12},
		{Rev: 905, Kind: "decision", Request: 13},
	} {
		f.app.stream.Publish(ev)
	}
	time.Sleep(80 * time.Millisecond)
	waitIdle()
	if got := f.app.mergeService().MergePrewarmCompletedCount(); got != before {
		t.Fatalf("non-merge_due SSE events triggered prewarm: before=%d after=%d", before, got)
	}

	// Non-merge_due task skips state.sql completely inside RunMergePrewarmPass.
	repo := f.app.repos[f.app.project]
	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "prewarm gate"}, 200)
	f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{{Text: "gate", Paths: []string{"g.go"}}}}, 200)
	waitIdle()

	const seq = "ctx_next.test_prewarm_state_probe_seq"
	mustExec(t, t.Context(), f.app.db, `DROP SEQUENCE IF EXISTS `+seq+`; CREATE SEQUENCE `+seq)
	svc := f.app.mergeService()
	svc.StateQuery = `SELECT json_build_object('tasks', '[]'::json)::jsonb FROM (SELECT nextval('` + seq + `')) s`
	svc.RunMergePrewarmPass(t.Context(), integration.Trigger{Reason: "decision", TaskID: taskID})

	var called bool
	if err := f.app.db.QueryRow(t.Context(), `SELECT is_called FROM `+seq).Scan(&called); err != nil {
		t.Fatalf("probe seq: %v", err)
	}
	if called {
		t.Fatalf("RunMergePrewarmPass executed state.sql for non-merge_due task %s", taskID)
	}

	// Publishing kind="git" wakes the SSE prewarm listener.
	beforeGit := f.app.mergeService().MergePrewarmCompletedCount()
	f.app.stream.Publish(StreamEvent{Rev: 910, Kind: "git"})
	deadline := time.Now().Add(5 * time.Second)
	for f.app.mergeService().MergePrewarmCompletedCount() <= beforeGit {
		if time.Now().After(deadline) {
			t.Fatalf("kind=git SSE event did not trigger merge prewarm")
		}
		time.Sleep(15 * time.Millisecond)
	}
	waitIdle()
}
