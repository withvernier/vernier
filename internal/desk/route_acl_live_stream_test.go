package desk

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vernier/internal/desk/orchestration/coordination"
)

func TestLiveStreamRemoteC1AndOperatorOnlyACLPG(t *testing.T) {
	const host = "desk.example.com"
	app, runID, tokens := setupRemoteSnapshotACLApp(t, host)
	ctx := t.Context()

	// Seed a Tier-2 live snapshot, a Tier-1 blob snapshot, and a coordinator_dispatch in remote PG (no local worktree).
	mustExec(t, ctx, app.db, `
		INSERT INTO ctx_next.run_live_snapshot(run_id, task_id, part, repo, seq, base_sha, parent_tree_sha, tree_sha, file_blobs, changed_files, trigger_kind, origin_kind, actor_kind, reason)
		VALUES ($1, '80808080-8080-8080-8080-808080808080', 'R1', $2, 1, $3, $3, $4, '{"remote.go":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}'::jsonb, '["remote.go"]'::jsonb, 'eval_check', 'agent_observed', 'worker', 'remote c1 check')`,
		runID, app.project, strings.Repeat("a", 40), strings.Repeat("b", 40))
	mustExec(t, ctx, app.db, `
		INSERT INTO ctx_next.run_write_blob_snapshot(run_id, task_id, part, repo, seq, tool_call_id, file_path, prev_blob_oid, new_blob_oid, origin_kind)
		VALUES ($1, '80808080-8080-8080-8080-808080808080', 'R1', $2, 1, 'tc-c1', 'remote.go', $3, $4, 'agent_observed')`,
		runID, app.project, strings.Repeat("a", 40), strings.Repeat("b", 40))
	var dispatchID int64
	if err := app.db.QueryRow(ctx, `
		INSERT INTO ctx_next.coordinator_dispatch(task_id, task_key, task_title, part_key, plan_version, repo, profile_id, holder, status, base_ref, work_run_id, branch, worktree_path, ended_at)
		VALUES ('80808080-8080-8080-8080-808080808080', 'VRN-9', 'Remote C1 dispatch', 'R1', 1, $1, 'agy-high', 'remote-agent', 'completed', $2, $3, 'feat/remote', '', now())
		RETURNING id`, app.project, strings.Repeat("a", 40), runID).Scan(&dispatchID); err != nil {
		t.Fatalf("insert remote dispatch: %v", err)
	}
	mustExec(t, ctx, app.db, `UPDATE ctx_next.work_run SET ended_at = now(), outcome = 'stopped' WHERE id = $1`, runID)

	h := app.Handler(host)
	call := func(method, path, tok string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://127.0.0.1:8791"+path, nil)
		req.RemoteAddr = "10.0.0.9:1234"
		req.Header.Set("X-Forwarded-Host", host)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Origin", "https://"+host)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	runJSON := fmt.Sprintf("/api/runs/%d/live-stream", runID)
	runSSE := fmt.Sprintf("/api/runs/%d/live-stream/events", runID)
	dispJSON := fmt.Sprintf("/api/coordinator/dispatches/%d/live-stream", dispatchID)
	dispSSE := fmt.Sprintf("/api/coordinator/dispatches/%d/live-stream/events", dispatchID)

	cases := []struct {
		name, method, path, role string
		want                     int
	}{
		{"unauth_run_json", http.MethodGet, runJSON, "", http.StatusUnauthorized},
		{"unauth_run_sse", http.MethodGet, runSSE, "", http.StatusUnauthorized},
		{"unauth_disp_json", http.MethodGet, dispJSON, "", http.StatusUnauthorized},
		{"unauth_disp_sse", http.MethodGet, dispSSE, "", http.StatusUnauthorized},
		{"agent_run_json", http.MethodGet, runJSON, "agent", http.StatusForbidden},
		{"agent_run_sse", http.MethodGet, runSSE, "agent", http.StatusForbidden},
		{"agent_disp_json", http.MethodGet, dispJSON, "agent", http.StatusForbidden},
		{"agent_disp_sse", http.MethodGet, dispSSE, "agent", http.StatusForbidden},
		{"conn_run_json", http.MethodGet, runJSON, "connector", http.StatusForbidden},
		{"conn_run_sse", http.MethodGet, runSSE, "connector", http.StatusForbidden},
		{"conn_disp_json", http.MethodGet, dispJSON, "connector", http.StatusForbidden},
		{"conn_disp_sse", http.MethodGet, dispSSE, "connector", http.StatusForbidden},
		{"viewer_run_json", http.MethodGet, runJSON, "viewer", http.StatusOK},
		{"viewer_run_sse", http.MethodGet, runSSE, "viewer", http.StatusOK},
		{"member_disp_json", http.MethodGet, dispJSON, "member", http.StatusOK},
		{"maint_disp_sse", http.MethodGet, dispSSE, "maintainer", http.StatusOK},
		{"deny_post_run_json", http.MethodPost, runJSON, "maintainer", http.StatusForbidden},
		{"deny_delete_disp_sse", http.MethodDelete, dispSSE, "maintainer", http.StatusForbidden},
	}
	for _, tc := range cases {
		rec := call(tc.method, tc.path, tokens[tc.role])
		if rec.Code != tc.want {
			t.Fatalf("%s (%s %s role=%s) = %d want %d body=%s", tc.name, tc.method, tc.path, tc.role, rec.Code, tc.want, rec.Body.String())
		}
	}

	// Verify C1 remote topology projection works purely from PG17 without local disk access.
	rec := call(http.MethodGet, runJSON, tokens["viewer"])
	var snap coordination.WorkerLiveStreamSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("unmarshal C1 snapshot: %v", err)
	}
	if snap.Topology != coordination.LiveStreamTopologyRemote || len(snap.Checkpoints) != 1 || snap.Checkpoints[0].ChangedFiles[0] != "remote.go" {
		t.Fatalf("unexpected C1 remote snapshot: %+v", snap)
	}
}
