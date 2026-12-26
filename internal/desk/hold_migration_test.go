package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/events"
	"vernier/internal/desk/runtime"
	"vernier/internal/desk/transaction"
)

func TestRunHoldMigrationSchemaAndImmutableSnapshot(t *testing.T) {
	f := newProjectFixture(t)
	ctx := t.Context()
	repo := f.app.repos[f.app.project]

	// Verify 062_run_hold.sql columns on work_run and run_live_snapshot table exist.
	var colCount int
	if err := f.app.db.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.columns
		WHERE table_schema = current_schema()
		  AND table_name = 'work_run'
		  AND column_name IN (
			'hold_active','hold_actor_id','hold_reason','hold_entered_at',
			'hold_checkpoint_tree_sha','hold_last_released_at','hold_last_released_by',
			'hold_last_released_tree_sha','hold_last_changed_files','hold_last_origin',
			'hold_last_actor_kind','hold_last_a0_invalidated','hold_a0_watermark_id'
		  )`).Scan(&colCount); err != nil {
		t.Fatalf("query work_run hold columns: %v", err)
	}
	if colCount != 13 {
		t.Fatalf("work_run hold columns = %d, want 13", colCount)
	}

	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Hold migration check"}, http.StatusOK)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Hold part", Paths: []string{"reports/"}}}}, http.StatusOK)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, http.StatusOK)
	head := f.git("rev-parse", "HEAD")

	startRes := postJSONAction(t, f, Command{
		Action: "start", Rev: f.Rev, Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head,
	}, http.StatusOK)
	f.read(t)

	// Enter hold using VRN-<num> task reference (same payload shape as Desk UI / R3).
	taskKey := fmt.Sprintf("VRN-%d", f.Tasks[0].Number)
	enterRes := postJSONAction(t, f, Command{
		Action: "hold_enter", Rev: f.Rev, Task: taskKey, Part: "R1", Run: startRes.Run, Reason: "open_in_editor:reports/a.txt:1",
	}, http.StatusOK)
	if enterRes.LiveSnapshot <= 0 {
		t.Fatalf("expected live_snapshot id, got %+v", enterRes)
	}

	// run_live_snapshot MUST reject UPDATE and DELETE via immutable trigger.
	if _, err := f.app.db.Exec(ctx, `UPDATE run_live_snapshot SET reason = 'tampered' WHERE id = $1`, enterRes.LiveSnapshot); err == nil {
		t.Fatal("expected UPDATE on run_live_snapshot to be rejected by immutable trigger")
	}
	if _, err := f.app.db.Exec(ctx, `DELETE FROM run_live_snapshot WHERE id = $1`, enterRes.LiveSnapshot); err == nil {
		t.Fatal("expected DELETE on run_live_snapshot to be rejected by immutable trigger")
	}
}

func TestRunHoldEmitsAddressedSSELeaseInvalidation(t *testing.T) {
	f := newProjectFixture(t)
	repo := f.app.repos[f.app.project]

	broker := events.NewEventBroker(time.Hour)
	f.app.stream = events.WithBroker(broker)
	t.Cleanup(func() { _ = broker.Shutdown(t.Context()) })

	task := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Hold SSE"}, http.StatusOK)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Hold SSE part", Paths: []string{"reports/"}}}}, http.StatusOK)
	f.post(t, Command{Action: "approve", ID: f.Tasks[0].Request}, http.StatusOK)
	head := f.git("rev-parse", "HEAD")

	startRes := postJSONAction(t, f, Command{
		Action: "start", Rev: f.Rev, Task: task, Part: "R1", Root: repo.Path, Branch: "feat/one", SHA: head,
	}, http.StatusOK)
	f.read(t)
	taskKey := fmt.Sprintf("VRN-%d", f.Tasks[0].Number)

	// Record SSE events published on the agent topic by inspecting broker history replay.
	startRev := f.Rev
	enterRes := postJSONAction(t, f, Command{
		Action: "hold_enter", Rev: f.Rev, Task: taskKey, Part: "R1", Run: startRes.Run, Reason: "open_in_editor",
	}, http.StatusOK)
	f.read(t)

	// Edit an allowed file before release.
	target := filepath.Join(repo.Path, "reports", "sse.txt")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("human edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	releaseRes := postJSONAction(t, f, Command{
		Action: "hold_release", Rev: f.Rev, Task: taskKey, Part: "R1", Run: startRes.Run, Reason: "done editing",
	}, http.StatusOK)
	if releaseRes.LeaseFingerprint == "" || releaseRes.LeaseFingerprint == enterRes.LeaseFingerprint {
		t.Fatalf("expected flipped lease_fingerprint on release: enter=%q release=%q", enterRes.LeaseFingerprint, releaseRes.LeaseFingerprint)
	}

	// Open a short-lived SSE replay request from startRev and confirm policy_lease_invalidated events exist.
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, origin+"/api/events", nil).WithContext(ctx)
	req.Header.Set("Last-Event-ID", fmt.Sprint(startRev))
	attachOperatorSession(req, f.handler, testHost)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	body := rec.Body.String()
	for _, want := range []string{
		`"kind":"` + runtime.EventKindPolicyLeaseInvalidated + `"`,
		`"reason":"` + runtime.LeaseInvalidationReasonHoldActive + `"`,
		`"reason":"` + runtime.LeaseInvalidationReasonHoldReleased + `"`,
		`"lease_fingerprint":"` + enterRes.LeaseFingerprint + `"`,
		`"lease_fingerprint":"` + releaseRes.LeaseFingerprint + `"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("SSE stream missing %s; body:\n%s", want, body)
		}
	}
}

func postJSONAction(t *testing.T, f *projectFixture, cmd Command, want int) transaction.Result {
	t.Helper()
	raw, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, origin+"/api/action", bytes.NewReader(raw))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	attachOperatorSession(req, f.handler, testHost)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("%s HTTP %d want %d: %s", cmd.Action, rec.Code, want, rec.Body.String())
	}
	var out transaction.Result
	if want == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s result: %v (%s)", cmd.Action, err, rec.Body.String())
		}
	}
	return out
}
