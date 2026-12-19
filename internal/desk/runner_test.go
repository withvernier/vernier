package desk

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/events"
	runner "vernier/internal/desk/orchestration/runners"
	deskruntime "vernier/internal/desk/runtime"
)

func TestRunnerLogBufferBounded(t *testing.T) {
	t.Parallel()
	buf := deskruntime.NewLogBuffer(64)
	for i := range 20 {
		_, _ = buf.Write([]byte("line-" + string(rune('a'+i)) + "-0123456789\n"))
	}
	if raw := buf.Tail(20); len(raw) > 64 {
		t.Fatalf("buffer exceeded maxBytes: %d > 64", len(raw))
	}
	tail := buf.Tail(2)
	if want := "line-s-0123456789\nline-t-0123456789"; tail != want {
		t.Fatalf("tail = %q, want %q", tail, want)
	}
}

func TestRunnerPresetHeadlessArgs(t *testing.T) {
	t.Parallel()
	mgr := &runner.Manager{}
	mgr.Configure(func(opts *runner.Options) {
		opts.LookPath = func(bin string) (string, error) { return "/usr/local/bin/" + bin, nil }
	})

	prompt := "--model=evil -rf / Implement VRN-353 part R1"
	cases := []struct {
		preset   string
		wantBin  string
		wantArgs []string
	}{
		{
			preset:   "agy",
			wantBin:  "/usr/local/bin/agy",
			wantArgs: []string{"--dangerously-skip-permissions", "-p", "--", prompt},
		},
		{
			preset:   "codex",
			wantBin:  "/usr/local/bin/codex",
			wantArgs: []string{"exec", "--full-auto", "--", prompt},
		},
		{
			preset:   "claude",
			wantBin:  "/usr/local/bin/claude",
			wantArgs: []string{"--dangerously-skip-permissions", "-p", "--", prompt},
		},
		{
			preset:   " AGY ",
			wantBin:  "/usr/local/bin/agy",
			wantArgs: []string{"--dangerously-skip-permissions", "-p", "--", prompt},
		},
	}

	for _, tc := range cases {
		bin, args, err := mgr.ResolveCommand(tc.preset, prompt)
		if err != nil {
			t.Fatalf("resolveCommand(%q) unexpected error: %v", tc.preset, err)
		}
		if bin != tc.wantBin {
			t.Fatalf("resolveCommand(%q) bin = %q, want %q", tc.preset, bin, tc.wantBin)
		}
		if diff := cmp.Diff(tc.wantArgs, args); diff != "" {
			t.Fatalf("resolveCommand(%q) args (-want +got):\n%s", tc.preset, diff)
		}
	}
}

func TestRunnerPresetAllowlistAndEnvSanitization(t *testing.T) {
	t.Setenv("USER", "runner-user")
	t.Setenv("TMPDIR", "/tmp/runner-tmp")
	t.Setenv("VRN_OPERATOR_TOKEN", "op-secret-value")
	t.Setenv("VRN_CONNECTOR_TOKEN", "conn-secret-value")
	t.Setenv("VRN_ALLOW_DIRECT_MAIN", "1")
	t.Setenv("VRN_HOOK_UNBOUND_MAIN", "1")
	t.Setenv("CUSTOM_SECRET_KEY", "top-secret")

	env := deskruntime.RunnerEnv("VRN-42", "R2", 99, "desk-agy-r2", "", defaultListenPort)
	joined := "\n" + strings.Join(env, "\n") + "\n"
	for _, forbidden := range []string{
		"VRN_OPERATOR_TOKEN",
		"VRN_CONNECTOR_TOKEN",
		"VRN_ALLOW_DIRECT_MAIN",
		"VRN_HOOK_UNBOUND_MAIN",
		"CUSTOM_SECRET_KEY",
		"op-secret-value",
		"conn-secret-value",
	} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("runner env leaked forbidden token/var %q: %v", forbidden, env)
		}
	}
	for _, want := range []string{
		"\nUSER=runner-user\n",
		"\nTMPDIR=/tmp/runner-tmp\n",
		"\nVRN_AGENT_MODE=1\n",
		"\nVRN_TASK=VRN-42\n",
		"\nVRN_PART=R2\n",
		"\nVRN_RUN=99\n",
		"\nVRN_HOLDER=desk-agy-r2\n",
		"\nVRN_PORT=8791\n",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("runner env missing %q: %v", strings.TrimSpace(want), env)
		}
	}

	mgr := &runner.Manager{}
	for _, bad := range []string{"", "sh", "bash", "agy;rm -rf /", "python"} {
		if _, _, err := mgr.ResolveCommand(bad, "hello"); err == nil {
			t.Fatalf("preset %q must be rejected by allowlist", bad)
		}
	}
}

func writeTestRunnerScript(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func waitRunnerStatus(t *testing.T, f *projectFixture, opAuth func(*http.Request), id string, want string) RunnerSession {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rec := doDeskJSON(t, f.handler, http.MethodGet, "/api/runners", nil, opAuth)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/runners: %d %s", rec.Code, rec.Body.String())
		}
		var list RunnersListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		for _, r := range list.Runners {
			if r.ID == id && r.Status == want {
				return r
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("runner %s did not reach status %q within timeout", id, want)
	return RunnerSession{}
}

func waitWorkRunStopped(t *testing.T, f *projectFixture, runID int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var outcome string
	var err error
	for time.Now().Before(deadline) {
		err = f.app.db.QueryRow(t.Context(), `select outcome from work_run where id=$1`, runID).Scan(&outcome)
		if err == nil && outcome == "stopped" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected DB work_run outcome=stopped for run %d, got %q err=%v", runID, outcome, err)
}

func TestRunnerLaunchWorktreeEnvStopAndAppClose(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	opAuth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.app.OperatorToken()) }

	t.Setenv("VRN_OPERATOR_TOKEN", "must-not-leak-op")
	t.Setenv("VRN_CONNECTOR_TOKEN", "must-not-leak-conn")
	t.Setenv("VRN_ALLOW_DIRECT_MAIN", "1")

	// Create task with two approved parts R1 and R2.
	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Runner task"}, http.StatusOK)
	f.post(t, Command{
		Action: "plan",
		Task:   taskID,
		Rows: []Criteria{
			{Text: "Part one", Paths: []string{"part1/"}},
			{Text: "Part two", Paths: []string{"part2/"}},
		},
	}, http.StatusOK)
	planReq := f.Tasks[0].Request
	f.post(t, Command{Action: "approve", ID: planReq}, http.StatusOK)

	// 1. Launch R1 with script that dumps env & pwd and exits 0.
	envScript := writeTestRunnerScript(t, "fake-agy.sh", "pwd\nenv\necho \"PROMPT=$1\"\n")
	mgr := runners(f.app).Manager
	mgr.Configure(func(opts *runner.Options) { opts.Grace = 150 * time.Millisecond })
	mgr.Configure(func(opts *runner.Options) {
		opts.ResolvePreset = func(preset, prompt string) (string, []string, error) {
			return envScript, []string{prompt}, nil
		}
	})

	launchRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/runners/launch", RunnerLaunchRequest{
		Task:   taskID,
		Part:   "R1",
		Preset: "agy",
	}, opAuth)
	if launchRec.Code != http.StatusOK {
		t.Fatalf("POST /api/runners/launch R1 = %d: %s", launchRec.Code, launchRec.Body.String())
	}
	var sess1 RunnerSession
	if err := json.Unmarshal(launchRec.Body.Bytes(), &sess1); err != nil {
		t.Fatal(err)
	}
	if sess1.RunID <= 0 || sess1.Part != "R1" || sess1.Preset != "agy" || !strings.Contains(sess1.Worktree, ".worktrees") {
		t.Fatalf("unexpected launch session: %+v", sess1)
	}

	done1 := waitRunnerStatus(t, f, opAuth, sess1.ID, deskruntime.StatusExited)
	if done1.ExitCode == nil || *done1.ExitCode != 0 {
		t.Fatalf("expected exit_code=0, got %+v", done1)
	}
	if !strings.Contains(done1.LogTail, "VRN_AGENT_MODE=1") || !strings.Contains(done1.LogTail, "VRN_PART=R1") {
		t.Fatalf("expected agent env markers in log tail, got:\n%s", done1.LogTail)
	}
	for _, secret := range []string{"must-not-leak-op", "must-not-leak-conn", "VRN_ALLOW_DIRECT_MAIN"} {
		if strings.Contains(done1.LogTail, secret) {
			t.Fatalf("child process env leaked %q:\n%s", secret, done1.LogTail)
		}
	}

	// Exiting without submit MUST release the work_run lock automatically.
	waitWorkRunStopped(t, f, sess1.RunID)

	// 2. Launch R2 with a process that ignores SIGTERM to test occupancy check + SIGTERM -> grace -> SIGKILL stop.
	sleepScript := writeTestRunnerScript(t, "fake-codex.sh", "trap '' TERM\necho READY\nsleep 30\n")
	mgr.Configure(func(opts *runner.Options) {
		opts.ResolvePreset = func(preset, prompt string) (string, []string, error) {
			return sleepScript, []string{prompt}, nil
		}
	})
	launch2Rec := doDeskJSON(t, f.handler, http.MethodPost, "/api/runners/launch", RunnerLaunchRequest{
		Task:   sess1.TaskKey,
		Part:   "R2",
		Preset: "codex",
	}, opAuth)
	if launch2Rec.Code != http.StatusOK {
		t.Fatalf("POST /api/runners/launch R2 = %d: %s", launch2Rec.Code, launch2Rec.Body.String())
	}
	var sess2 RunnerSession
	_ = json.Unmarshal(launch2Rec.Body.Bytes(), &sess2)
	if sess2.Status != deskruntime.StatusRunning || sess2.PID <= 0 {
		t.Fatalf("expected running R2 session, got %+v", sess2)
	}

	// Launching R2 again while its work_run is still active MUST be rejected (no bypassing work_run occupancy!).
	dupRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/runners/launch", RunnerLaunchRequest{
		Task:   taskID,
		Part:   "R2",
		Preset: "agy",
	}, opAuth)
	if dupRec.Code != http.StatusBadRequest {
		t.Fatalf("duplicate part launch = %d, want 400 (%s)", dupRec.Code, dupRec.Body.String())
	}

	stopRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/runners/"+sess2.ID+"/stop", nil, opAuth)
	if stopRec.Code != http.StatusOK {
		t.Fatalf("POST /api/runners/{id}/stop = %d: %s", stopRec.Code, stopRec.Body.String())
	}
	var stopped RunnerSession
	_ = json.Unmarshal(stopRec.Body.Bytes(), &stopped)
	if stopped.Status != deskruntime.StatusStopped {
		t.Fatalf("expected stopped status, got %+v", stopped)
	}
	if err := syscall.Kill(sess2.PID, 0); err == nil {
		t.Fatalf("expected PID %d to be terminated after stop", sess2.PID)
	}
	var outcome string
	if err := f.app.db.QueryRow(t.Context(), `select outcome from work_run where id=$1`, sess2.RunID).Scan(&outcome); err != nil || outcome != "stopped" {
		t.Fatalf("expected DB work_run outcome=stopped after runner stop, got %q err=%v", outcome, err)
	}
}

func TestRunnerStoppedOnAppClose(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	opAuth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.app.OperatorToken()) }

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Close cleanup"}, http.StatusOK)
	f.post(t, Command{
		Action: "plan",
		Task:   taskID,
		Rows:   []Criteria{{Text: "Cleanup", Paths: []string{"clean/"}}},
	}, http.StatusOK)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, http.StatusOK)

	sleepScript := writeTestRunnerScript(t, "fake-claude.sh", "echo ALIVE\nsleep 30\n")
	mgr := runners(f.app).Manager
	mgr.Configure(func(opts *runner.Options) { opts.Grace = 150 * time.Millisecond })
	mgr.Configure(func(opts *runner.Options) {
		opts.ResolvePreset = func(preset, prompt string) (string, []string, error) {
			return sleepScript, []string{prompt}, nil
		}
	})

	rec := doDeskJSON(t, f.handler, http.MethodPost, "/api/runners/launch", RunnerLaunchRequest{
		Task:   taskID,
		Part:   "R1",
		Preset: "claude",
	}, opAuth)
	if rec.Code != http.StatusOK {
		t.Fatalf("launch failed: %d %s", rec.Code, rec.Body.String())
	}
	var sess RunnerSession
	_ = json.Unmarshal(rec.Body.Bytes(), &sess)
	if sess.PID <= 0 {
		t.Fatalf("expected positive PID, got %+v", sess)
	}

	// App.Close() invokes ShutdownEvents which MUST terminate all active runner process groups.
	f.app.Close()
	f.app.started = false
	f.app.db = nil
	f.app.lock = nil
	if err := syscall.Kill(sess.PID, 0); err == nil {
		t.Fatalf("expected runner PID %d to be stopped by App.Close()", sess.PID)
	}
}

func TestRunnerAutoReleasesWorkRunOnEarlyExit(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	opAuth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.app.OperatorToken()) }

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Early exit release"}, http.StatusOK)
	f.post(t, Command{
		Action: "plan",
		Task:   taskID,
		Rows:   []Criteria{{Text: "Release on exit", Paths: []string{"release/"}}},
	}, http.StatusOK)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, http.StatusOK)

	mgr := runners(f.app).Manager
	mgr.Configure(func(opts *runner.Options) { opts.Grace = 150 * time.Millisecond })

	// If exec fails after registration, release the work run and leave no session.
	missing := filepath.Join(t.TempDir(), "missing")
	mgr.Configure(func(opts *runner.Options) {
		opts.ResolvePreset = func(preset, prompt string) (string, []string, error) {
			return missing, nil, nil
		}
	})
	if _, err := runners(f.app).Launch(t.Context(), "", RunnerLaunchRequest{Task: taskID, Part: "R1", Preset: "agy"}); err == nil || !strings.Contains(err.Error(), missing) {
		t.Fatalf("expected launch to fail at exec, got %v", err)
	}
	if got := mgr.List("", "").Runners; len(got) != 0 {
		t.Fatalf("failed launch left sessions: %+v", got)
	}
	var runID int64
	if err := f.app.db.QueryRow(t.Context(), `select id from work_run where task_id=$1`, taskID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	waitWorkRunStopped(t, f, runID)

	// 1. Non-zero exit must mark session failed and release work_run in DB.
	failScript := writeTestRunnerScript(t, "fail-runner.sh", "echo \"boom\" >&2\nexit 1\n")
	mgr.Configure(func(opts *runner.Options) {
		opts.ResolvePreset = func(preset, prompt string) (string, []string, error) {
			return failScript, []string{prompt}, nil
		}
	})
	failRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/runners/launch", RunnerLaunchRequest{
		Task:   taskID,
		Part:   "R1",
		Preset: "agy",
	}, opAuth)
	if failRec.Code != http.StatusOK {
		t.Fatalf("launch failing runner = %d: %s", failRec.Code, failRec.Body.String())
	}
	var failSess RunnerSession
	if err := json.Unmarshal(failRec.Body.Bytes(), &failSess); err != nil {
		t.Fatal(err)
	}
	failed := waitRunnerStatus(t, f, opAuth, failSess.ID, deskruntime.StatusFailed)
	if failed.ExitCode == nil || *failed.ExitCode != 1 {
		t.Fatalf("expected exit_code=1 on failed runner, got %+v", failed)
	}
	waitWorkRunStopped(t, f, failSess.RunID)

	// 2. Zero exit without submit must mark session exited and release work_run so the part can be re-launched.
	zeroScript := writeTestRunnerScript(t, "zero-runner.sh", "echo \"done without submit\"\nexit 0\n")
	mgr.Configure(func(opts *runner.Options) {
		opts.ResolvePreset = func(preset, prompt string) (string, []string, error) {
			return zeroScript, []string{prompt}, nil
		}
	})
	zeroRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/runners/launch", RunnerLaunchRequest{
		Task:   taskID,
		Part:   "R1",
		Preset: "codex",
	}, opAuth)
	if zeroRec.Code != http.StatusOK {
		t.Fatalf("re-launch after failed runner = %d: %s", zeroRec.Code, zeroRec.Body.String())
	}
	var zeroSess RunnerSession
	if err := json.Unmarshal(zeroRec.Body.Bytes(), &zeroSess); err != nil {
		t.Fatal(err)
	}
	exited := waitRunnerStatus(t, f, opAuth, zeroSess.ID, deskruntime.StatusExited)
	if exited.ExitCode == nil || *exited.ExitCode != 0 {
		t.Fatalf("expected exit_code=0 on exited runner, got %+v", exited)
	}
	waitWorkRunStopped(t, f, zeroSess.RunID)
}

func TestRunnerStaleRetryCapAndClosedRejection(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]
	opAuth := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.app.OperatorToken()) }

	taskID := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Stale retry"}, http.StatusOK)
	f.post(t, Command{Action: "plan", Task: taskID, Rows: []Criteria{{Text: "R1", Paths: []string{"s/"}}}}, http.StatusOK)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, http.StatusOK)

	// Inject a stale revision bump on attempt 0 of stopRunnerWorkRunBestEffort.
	mgr := runners(f.app).Manager
	var attempts atomic.Int32
	mgr.Configure(func(opts *runner.Options) { opts.Grace = 150 * time.Millisecond })
	mgr.Configure(func(opts *runner.Options) {
		opts.BeforeStopRun = func(attempt int) {
			attempts.Add(1)
			if attempt == 0 {
				if curRev, err := dbgen.New(f.app.db).GetDeskRev(context.Background()); err == nil {
					if _, bumpErr := f.app.change(context.Background(), Command{Action: "receive", Rev: curRev, Task: taskID, Title: "bump", Body: "bump item rev"}); bumpErr != nil {
						t.Errorf("bump item rev failed: %v", bumpErr)
					}
				}
			}
		}
	})
	script := writeTestRunnerScript(t, "stale-retry.sh", "exit 0\n")
	mgr.Configure(func(opts *runner.Options) {
		opts.ResolvePreset = func(preset, prompt string) (string, []string, error) { return script, []string{prompt}, nil }
	})

	rec := doDeskJSON(t, f.handler, http.MethodPost, "/api/runners/launch", RunnerLaunchRequest{Task: taskID, Part: "R1", Preset: "agy"}, opAuth)
	if rec.Code != http.StatusOK {
		t.Fatalf("launch = %d: %s", rec.Code, rec.Body.String())
	}
	var sess RunnerSession
	_ = json.Unmarshal(rec.Body.Bytes(), &sess)
	_ = waitRunnerStatus(t, f, opAuth, sess.ID, deskruntime.StatusExited)
	waitWorkRunStopped(t, f, sess.RunID)
	if attempts.Load() < 2 {
		t.Fatalf("expected stale retry (>=2 attempts), got %d", attempts.Load())
	}

	// The finished session remains queryable after its work_run is released.
	sessions := mgr.List(taskID, "r1").Runners
	if len(sessions) != 1 || sessions[0].ID != sess.ID || sessions[0].Status != deskruntime.StatusExited {
		t.Fatalf("unexpected retained sessions: %+v", sessions)
	}

	// After ShutdownEvents, manager is closed and rejects new launches; SSE shutdown still succeeds cleanly.
	shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := f.app.ShutdownEvents(shutCtx); err != nil {
		t.Fatalf("ShutdownEvents failed: %v", err)
	}
	afterRec := doDeskJSON(t, f.handler, http.MethodPost, "/api/runners/launch", RunnerLaunchRequest{Task: taskID, Part: "R1", Preset: "agy"}, opAuth)
	if afterRec.Code == http.StatusOK {
		t.Fatalf("expected launch after ShutdownEvents to be rejected, got 200: %s", afterRec.Body.String())
	}
}

func TestRunnerSSEPrivateAndPreservesLastEventID(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := l.Addr().String()
	app := &App{stream: events.WithBroker(events.NewEventBroker(5 * time.Second))}
	app.stream.Ensure().ObserveRev(42)
	srv := &http.Server{Handler: app.Handler(host)}
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve(l) }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = app.ShutdownEvents(ctx)
		_ = srv.Shutdown(ctx)
		<-serveDone
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	eventsURL := "http://" + host + "/api/events"
	opRes, opEvents, _ := openSSEStreamWithAuth(t, ctx, eventsURL, "", app.OperatorToken(), "")
	defer opRes.Body.Close()
	agRes, agEvents, _ := openSSEStreamWithAuth(t, ctx, eventsURL, "", "", "agent")
	defer agRes.Body.Close()

	// Drain initial connected events (rev=42).
	if ev := nextEventOfType(t, opEvents, "update", time.Second); ev.LastEventID != "42" {
		t.Fatalf("op connected LastEventID=%q, want 42", ev.LastEventID)
	}
	if ev := nextEventOfType(t, agEvents, "update", time.Second); ev.LastEventID != "42" {
		t.Fatalf("agent connected LastEventID=%q, want 42", ev.LastEventID)
	}

	// Publish runner event (Private: true, Rev: 0): operator gets it with LastEventID still "42" (no id:0 reset!).
	app.stream.Publish(StreamEvent{Kind: "runner", Task: "task-secret", Private: true})
	rawOp := nextEventOfType(t, opEvents, "update", time.Second)
	gotOp := decodeStreamEvent(t, rawOp.Data)
	if gotOp.Kind != "runner" || gotOp.Task != "task-secret" {
		t.Fatalf("unexpected operator runner event: %+v", gotOp)
	}
	if rawOp.LastEventID != "42" {
		t.Fatalf("runner event reset Last-Event-ID to %q, want preserved 42", rawOp.LastEventID)
	}

	// Agent stream MUST NOT receive private runner events!
	select {
	case ev := <-agEvents:
		if ev.Type == "update" {
			t.Fatalf("agent SSE stream leaked private runner event: %+v", ev)
		}
	case <-time.After(150 * time.Millisecond):
	}
}

func runnerGitEnv() []string { return deskruntime.RunnerGitEnv() }
func cleanupRunnerWorktree(repoPath, wtPath, branch string) {
	deskruntime.CleanupRunnerWorktree(repoPath, wtPath, branch)
}
