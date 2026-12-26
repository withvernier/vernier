package desk

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
)

func TestLiveStreamHTTPAndSSEEndpointsPG(t *testing.T) {
	f := newProjectFixture(t)
	ctx := t.Context()
	root := f.app.repos[f.app.project].Path
	if err := os.WriteFile(filepath.Join(root, "stream.go"), []byte("package main\nfunc s() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.git("add", "stream.go")
	f.git("commit", "-m", "add stream.go")
	f.git("branch", "-f", "main", "HEAD")

	taskID, runID, headSHA := startSnapshotWorkRun(t, f, "live-stream", "feat/live-stream", "worker-live", []string{"stream.go"})

	if err := os.WriteFile(filepath.Join(root, "stream.go"), []byte("package main\nfunc s() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := doDeskSnapshotReq(t, f, http.MethodPost, fmt.Sprintf("/api/runs/%d/snapshots/blobs", runID), runtime.RecordWriteBlobSnapshotRequest{
		FilePath: "stream.go", ToolCallID: "tc-live-1",
	}, true); rec.Code != http.StatusOK {
		t.Fatalf("record blob = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doDeskSnapshotReq(t, f, http.MethodPost, fmt.Sprintf("/api/runs/%d/snapshots", runID), runtime.CaptureLiveSnapshotRequest{
		TriggerKind: "eval_check",
	}, true); rec.Code != http.StatusOK {
		t.Fatalf("capture cp1 = %d body=%s", rec.Code, rec.Body.String())
	}

	// Append a second snapshot row containing a secret in reason to verify fail-closed sanitization (run_live_snapshot is append-only).
	secret := "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
	mustExec(t, ctx, f.app.db, `
		INSERT INTO ctx_next.run_live_snapshot(run_id, task_id, part, repo, seq, base_sha, parent_tree_sha, tree_sha, file_blobs, changed_files, trigger_kind, origin_kind, actor_kind, reason)
		VALUES ($1, $2, 'R1', $3, 2, $4, $4, $5, '{"stream.go":"cccccccccccccccccccccccccccccccccccccccc"}'::jsonb, '["stream.go"]'::jsonb, 'eval_check', 'agent_observed', 'worker', $6)`,
		runID, taskID, f.app.project, headSHA, strings.Repeat("c", 40), "leak "+secret)
	mustExec(t, ctx, f.app.db, `UPDATE ctx_next.work_run SET session_mode = 'pair', hold_active = true WHERE id = $1`, runID)

	rec := doDeskSnapshotReq(t, f, http.MethodGet, fmt.Sprintf("/api/runs/%d/live-stream", runID), nil, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET live-stream = %d body=%s", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("response body leaked secret: %s", rec.Body.String())
	}
	var snap coordination.WorkerLiveStreamSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	wantRef, _ := gitcheck.LiveSnapshotRef(runID)
	if snap.RunID != runID || snap.Mode != coordination.WorkspaceModePairLiveThread || snap.Topology != coordination.LiveStreamTopologyLocal || snap.LiveRef != wantRef {
		t.Fatalf("unexpected snapshot header: %+v", snap)
	}
	if !snap.Lease.HoldActive || snap.Status != "hold" || snap.RedactedCount == 0 {
		t.Fatalf("expected hold lease and redaction: status=%q lease=%+v redacted=%d", snap.Status, snap.Lease, snap.RedactedCount)
	}
	if len(snap.Checkpoints) != 2 || !strings.Contains(snap.Checkpoints[0].DiffURL, fmt.Sprintf("/api/runs/%d/snapshots/diff?", runID)) {
		t.Fatalf("unexpected checkpoints: %+v", snap.Checkpoints)
	}

	// Verify include_blobs=false and pagination (limit + after_seq).
	noBlobsRec := doDeskSnapshotReq(t, f, http.MethodGet, fmt.Sprintf("/api/runs/%d/live-stream?include_blobs=false", runID), nil, false)
	var noBlobs coordination.WorkerLiveStreamSnapshot
	if noBlobsRec.Code != http.StatusOK || json.Unmarshal(noBlobsRec.Body.Bytes(), &noBlobs) != nil {
		t.Fatalf("GET include_blobs=false = %d", noBlobsRec.Code)
	}
	for _, ev := range noBlobs.Events {
		if ev.Kind == coordination.LiveEventKindWriteBlob {
			t.Fatalf("unexpected write_blob when include_blobs=false: %+v", ev)
		}
	}
	pageRec := doDeskSnapshotReq(t, f, http.MethodGet, fmt.Sprintf("/api/runs/%d/live-stream?limit=2", runID), nil, false)
	var page coordination.WorkerLiveStreamSnapshot
	if pageRec.Code != http.StatusOK || json.Unmarshal(pageRec.Body.Bytes(), &page) != nil || len(page.Events) != 2 || !page.Truncated {
		t.Fatalf("expected truncated page of 2 events: code=%d len=%d trunc=%v", pageRec.Code, len(page.Events), page.Truncated)
	}

	// Insert coordinator_dispatch row for dispatch-based live-stream lookup.
	var dispatchID int64
	if err := f.app.db.QueryRow(ctx, `
		INSERT INTO ctx_next.coordinator_dispatch(task_id, task_key, task_title, part_key, plan_version, repo, profile_id, holder, status, base_ref, work_run_id, branch, worktree_path)
		VALUES ($1, 'VRN-1', 'Live stream dispatch', 'R1', 1, $2, 'agy-high', 'worker-live', 'running', $3, $4, 'feat/live-stream', $5)
		RETURNING id`, taskID, f.app.project, headSHA, runID, root).Scan(&dispatchID); err != nil {
		t.Fatalf("insert dispatch: %v", err)
	}
	dispRec := doDeskSnapshotReq(t, f, http.MethodGet, fmt.Sprintf("/api/coordinator/dispatches/%d/live-stream", dispatchID), nil, false)
	var dispSnap coordination.WorkerLiveStreamSnapshot
	if dispRec.Code != http.StatusOK || json.Unmarshal(dispRec.Body.Bytes(), &dispSnap) != nil || dispSnap.DispatchID != dispatchID || dispSnap.RunID != runID {
		t.Fatalf("GET dispatch live-stream = %d snap=%+v", dispRec.Code, dispSnap)
	}

	// Stop run so SSE emits connected -> live_event -> complete deterministically.
	f.post(t, Command{Action: "stop", Task: taskID, Run: runID, Holder: "worker-live"}, 200)
	assertLiveStreamSSEAndErrors(t, f, runID, secret)
}

func assertLiveStreamSSEAndErrors(t *testing.T, f *projectFixture, runID int64, secret string) {
	t.Helper()
	sseReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("%s/api/runs/%d/live-stream/events?after_seq=1", origin, runID), nil)
	sseReq.Header.Set("Authorization", "Bearer "+f.app.OperatorToken())
	sseRec := httptest.NewRecorder()
	f.handler.ServeHTTP(sseRec, sseReq)
	if sseRec.Code != http.StatusOK {
		t.Fatalf("SSE status = %d body=%s", sseRec.Code, sseRec.Body.String())
	}
	sseBody := sseRec.Body.String()
	for _, want := range []string{"event: connected", "event: live_event", "event: complete"} {
		if !strings.Contains(sseBody, want) {
			t.Fatalf("SSE stream missing %q:\n%s", want, sseBody)
		}
	}
	if strings.Contains(sseBody, secret) {
		t.Fatalf("SSE stream leaked secret:\n%s", sseBody)
	}
	if bad := doDeskSnapshotReq(t, f, http.MethodGet, fmt.Sprintf("/api/runs/%d/live-stream?include_blobs=maybe", runID), nil, false); bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid include_blobs = %d want 400", bad.Code)
	}
	if nf := doDeskSnapshotReq(t, f, http.MethodGet, "/api/runs/999999/live-stream", nil, false); nf.Code != http.StatusNotFound {
		t.Fatalf("missing run = %d want 404", nf.Code)
	}
	if nf := doDeskSnapshotReq(t, f, http.MethodGet, "/api/coordinator/dispatches/999999/live-stream", nil, false); nf.Code != http.StatusNotFound {
		t.Fatalf("missing dispatch = %d want 404", nf.Code)
	}
}
