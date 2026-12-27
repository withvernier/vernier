package integration_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/commands"
	"vernier/internal/desk/merge"
	"vernier/internal/desk/orchestration/integration"
	"vernier/internal/gitcheck"
)

func waitForMerge(t *testing.T, a *App, id string) commands.CommandRecord {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	for {
		rec, err := commandsFor(a).GetCommandRecord(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if rec.Status != commandStatusReserved {
			return rec
		}
		select {
		case <-ctx.Done():
			t.Fatal("merge command did not finish")
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func TestBackgroundMergeDisconnect(t *testing.T) {
	f := newMergeFixture(t)
	sha := f.accept(t, "background")
	f.git("switch", "main")
	f.git("commit", "--allow-empty", "-m", "advance target")
	f.git("switch", "feat/one")
	f.read(t)
	t.Setenv("VRN_MERGE_CHECKS", `{"*":"git rev-parse HEAD"}`)
	input := f.confirmation(sha)
	input["background"] = true
	input["command_id"] = "merge-1"
	input["confirm_l4"] = false
	f.reject(t, input)
	input["confirm_l4"] = true
	req := mergeMailRequest(t, input)
	req.Header.Set("X-VRN-Actor", "agent")
	denied := httptest.NewRecorder()
	f.handler.ServeHTTP(denied, req)
	if denied.Code != 403 {
		t.Fatal(denied.Code, denied.Body)
	}
	// Hold publication until both HTTP requests have returned.
	lock, err := f.app.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(t.Context())
	if _, err = lock.Exec(t.Context(), "select rev from desk_meta for update"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithCancel(t.Context())
		rec := httptest.NewRecorder()
		req := mergeMailRequest(t, input).WithContext(ctx)
		attachOperatorSession(req, f.handler, testHost)
		f.handler.ServeHTTP(rec, req)
		cancel()
		var body integration.MergeResponse
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &body) != nil || !body.Pending || body.Merged {
			t.Fatal(rec.Code, rec.Body)
		}
		saved, err := commandsFor(f.app).GetCommandRecord(t.Context(), "merge-1")
		if err != nil || saved.Status != commandStatusReserved {
			t.Fatal(saved, err)
		}
	}
	input["source"] = "changed"
	rec := httptest.NewRecorder()
	req2 := mergeMailRequest(t, input)
	attachOperatorSession(req2, f.handler, testHost)
	f.handler.ServeHTTP(rec, req2)
	if rec.Code != 409 {
		t.Fatal(rec.Code, rec.Body)
	}
	input["source"] = "feat/one"
	if err = lock.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	saved := waitForMerge(t, f.app, "merge-1")
	var result integration.MergeResponse
	if saved.Status != commandStatusSucceeded || json.Unmarshal(saved.Result, &result) != nil || !result.Merged || !result.Verified || result.Mode != "three_way" {
		t.Fatal(saved, string(saved.Result))
	}
	head := f.git("rev-parse", "main")
	if f.git("rev-parse", "main^2") != sha {
		t.Fatal("wrong commit")
	}
	replay := f.merge(t, input)
	if replay.Code != 200 || !strings.Contains(replay.Body.String(), `"verified":true`) || f.git("rev-parse", "main") != head {
		t.Fatal(replay.Code, replay.Body)
	}
}

func TestBackgroundMergeStale(t *testing.T) {
	f := newMergeFixture(t)
	input := f.confirmation(f.accept(t, "stale"))
	input["background"] = true
	input["command_id"] = "stale"
	input["rev"] = f.Rev - 1
	if rec := f.merge(t, input); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	saved := waitForMerge(t, f.app, "stale")
	if saved.Status != commandStatusFailed || saved.Error == "" || f.git("rev-parse", "main") != input["targetHead"] {
		t.Fatal(saved)
	}
}

func TestBackgroundMergeRestart(t *testing.T) {
	requireDeskPostgres(t)
	root, err := os.MkdirTemp("/tmp", "ctx-restart-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	app, err := Open(t.Context(), root, "", "main")
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"action", "git_merge"} {
		_, err = commandsFor(app).ReserveCommand(t.Context(), "developer", op, op, integration.MergeRequest{})
		if err != nil {
			app.Close()
			t.Fatal(err)
		}
	}
	app.Close()
	app, err = Open(t.Context(), root, "", "main")
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	for op, want := range map[string]string{"action": commandStatusUncertain, "git_merge": commandStatusUncertain} {
		saved, err := commandsFor(app).GetCommandRecord(t.Context(), op)
		if err != nil || saved.Status != want || saved.Error == "" {
			t.Fatal(saved, err)
		}
	}
}

func TestBackgroundMergeDrainsBeforeClose(t *testing.T) {
	f := newMergeFixture(t)
	sha := f.accept(t, "drain")
	input := f.confirmation(sha)
	input["background"] = true
	input["command_id"] = "drain"
	lock, err := f.app.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(t.Context())
	if _, err = lock.Exec(t.Context(), "select rev from desk_meta for update"); err != nil {
		t.Fatal(err)
	}
	if rec := f.merge(t, input); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	w := &f.app.merges
	closed := make(chan struct{})
	go func() { w.close(); close(closed) }()
	timeout := time.After(5 * time.Second)
	for {
		stopping := w.Closed()
		if stopping {
			break
		}
		select {
		case <-timeout:
			t.Fatal("shutdown never started")
		case <-time.After(time.Millisecond):
		}
	}
	input["command_id"] = "late"
	if rec := f.merge(t, input); rec.Code != 409 {
		t.Fatal(rec.Code, rec.Body)
	}
	if err = lock.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-time.After(15 * time.Second):
		t.Fatal("worker did not drain")
	}
	rec, err := commandsFor(f.app).GetCommandRecord(t.Context(), "drain")
	if err != nil || rec.Status != commandStatusSucceeded || f.git("rev-parse", "main") != sha {
		t.Fatal(rec, err)
	}
}

func TestMergeOperationBudget(t *testing.T) {
	a := &App{project: "test", repos: map[string]gitcheck.Repository{"test": {Key: "test"}}}
	for _, tc := range []struct {
		name, raw string
		want      time.Duration
	}{
		{"old", `{"*":"true"}`, merge.DefaultMergeBudget},
		{"old generation", `{"*":"true","derived_artifacts":[{"triggers":["a"],"outputs":["b"],"command":"run"}]}`, merge.DefaultMergeBudget},
		{"long check", `{"*":"true","$limits":{"checks_sec":480}}`, 510 * time.Second},
		{"sequential", `{"*":"true","$limits":{"checks_sec":480},"derived_artifacts":[{"triggers":["a"],"outputs":["b"],"command":"build","timeout_sec":60},{"triggers":["b"],"outputs":["c"],"command":"gen"}]}`, 690 * time.Second},
		{"generation only", `{"*":"true","derived_artifacts":[{"triggers":["a"],"outputs":["b"],"command":"run","timeout_sec":600}]}`, 930 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VRN_MERGE_CHECKS", tc.raw)
			if got := a.mergeService().MergeOperationBudget(); got != tc.want {
				t.Fatal(got, tc.want)
			}
			for _, route := range []string{"/api/git/merge", "/p/test/api/git/merge-batch"} {
				if got := operationResponseTimeout(a, route); got != max(6*time.Minute, tc.want+15*time.Second) {
					t.Fatal(route, got)
				}
			}
			parent, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			ctx, stop := a.mergeService().MergeContext(parent)
			defer stop()
			want, _ := parent.Deadline()
			if got, _ := ctx.Deadline(); !got.Equal(want) {
				t.Fatal(got, want)
			}
			cancel()
			if ctx.Err() != context.Canceled {
				t.Fatal(ctx.Err())
			}
		})
	}
}
