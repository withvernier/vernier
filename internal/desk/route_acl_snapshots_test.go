package desk

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vernier/internal/desk/auth"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/runtime"
	"vernier/internal/gitcheck"
)

func gitRefExists(t *testing.T, repoDir, ref string) bool {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "rev-parse", "--verify", "--quiet", ref)
	cmd.Dir = repoDir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	return cmd.Run() == nil
}

func startSnapshotWorkRun(t *testing.T, f *projectFixture, label, branch, holder string, paths []string) (taskID string, runID int64, headSHA string) {
	t.Helper()
	root := f.app.repos[f.app.project].Path
	f.git("switch", "-C", branch, "main")
	headSHA = f.git("rev-parse", "HEAD")

	taskID = f.post(t, Command{Action: "create", Title: "Snapshot lifecycle " + label, Repo: f.app.project}, 200)
	f.post(t, Command{
		Action: "plan",
		Task:   taskID,
		Rows:   []Criteria{{Text: "Work part " + label, Paths: paths}},
	}, 200)
	var planReq int64
	for _, card := range f.Tasks {
		if card.ID == taskID {
			planReq = card.Request
			break
		}
	}
	f.post(t, Command{Action: "approve", ID: planReq}, 200)

	startRes := acceptedAction(t, postFeature(f.handler, Command{
		Action: "start", Task: taskID, Part: "R1", Root: root, Branch: branch, SHA: headSHA, Holder: holder, Rev: f.Rev,
	}))
	f.read(t)
	if startRes.Run <= 0 {
		t.Fatalf("expected positive run ID, got %+v", startRes)
	}
	return taskID, startRes.Run, headSHA
}

func setupRemoteSnapshotACLApp(t *testing.T, host string) (*App, int64, map[string]string) {
	t.Helper()
	ctx := t.Context()
	pool, _ := initTempPGPool(t, "ctx-snap-rbac-")
	app := &App{db: pool, project: "proj-snap-remote"}
	t.Cleanup(func() { app.Close() })
	if _, _, err := migrationsFor(app).migrateWithTrace(ctx); err != nil {
		t.Fatalf("migrateWithTrace: %v", err)
	}
	proxies, err := ParseTrustedProxies("10.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	ConfigureServer(app, ServerConfig{
		Mode:           ModeRemote,
		PublicOrigin:   "https://" + host,
		TrustedProxies: proxies,
	})
	store := credentials(app).IdentityStore()
	mintPAT := func(subID, login, role string) string {
		t.Helper()
		actor, _, _, err := store.UpsertActorFromGitIdentity(ctx, auth.GitUserProfile{
			Provider: "github", Host: "github.com", ExternalSubjectID: subID,
			Login: login, DisplayName: login, Email: login + "@example.org", EmailVerified: true,
		}, role)
		if err != nil {
			t.Fatal(err)
		}
		tok, err := store.CreateAPIToken(ctx, auth.CreateAPITokenInput{
			ActorID: actor.ID, Prefix: auth.TokenPrefixPAT, Role: role, Label: role + "-pat",
		})
		if err != nil {
			t.Fatal(err)
		}
		return tok.Token
	}

	taskID := "80808080-8080-8080-8080-808080808080"
	baseSHA := strings.Repeat("a", 40)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.task(id, kind, title, owner_id) VALUES ($1, 'work', 'Remote ACL snapshots', 'local')", taskID)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.item(task_id, repo, branch) VALUES ($1, $2, 'main')", taskID, app.project)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.plan(task_id, rev, body_ref) VALUES ($1, 1, 'p1')", taskID)
	mustExec(t, ctx, pool, "INSERT INTO ctx_next.plan_part(task_id, plan_rev, part, target_branches) VALUES ($1, 1, 'R1', '{}'::jsonb)", taskID)
	var runID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO ctx_next.work_run(task_id, plan_rev, part, root, branch, base_sha, holder)
		VALUES ($1, 1, 'R1', '', 'feat/remote', $2, 'remote-agent') RETURNING id`, taskID, baseSHA).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	tokens := map[string]string{
		"viewer":     mintPAT("7001", "snap-viewer", deskkit.ProjectRoleViewer),
		"member":     mintPAT("7002", "snap-member", deskkit.ProjectRoleMember),
		"maintainer": mintPAT("7003", "snap-maint", deskkit.ProjectRoleMaintainer),
		"agent":      AgentToken(app),
		"connector":  app.ConnectorToken(),
	}
	return app, runID, tokens
}

func TestRunSnapshotsRemoteACLPG(t *testing.T) {
	const host = "desk.example.com"
	app, runID, tokens := setupRemoteSnapshotACLApp(t, host)
	h := app.Handler(host)
	call := func(method, path, body, tok string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://127.0.0.1:8791"+path, strings.NewReader(body))
		req.RemoteAddr = "10.0.0.9:1234"
		req.Header.Set("X-Forwarded-Host", host)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Origin", "https://"+host)
		req.Header.Set("Content-Type", "application/json")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	listPath := fmt.Sprintf("/api/runs/%d/snapshots", runID)
	blobPath := fmt.Sprintf("/api/runs/%d/snapshots/blobs", runID)
	diffPath := fmt.Sprintf("/api/runs/%d/snapshots/diff", runID)
	validBlob := fmt.Sprintf(`{"file_path":"a.go","new_blob_oid":"%s"}`, strings.Repeat("1", 40))
	validLive := fmt.Sprintf(`{"tree_sha":"%s","trigger_kind":"eval_check"}`, strings.Repeat("2", 40))
	opLive := fmt.Sprintf(`{"tree_sha":"%s","trigger_kind":"operator_request"}`, strings.Repeat("3", 40))

	cases := []struct {
		name, method, path, body, role string
		want                           int
	}{
		{"unauth_list", http.MethodGet, listPath, "", "", http.StatusUnauthorized},
		{"conn_list", http.MethodGet, listPath, "", "connector", http.StatusForbidden},
		{"conn_live", http.MethodPost, listPath, validLive, "connector", http.StatusForbidden},
		{"conn_blob", http.MethodPost, blobPath, validBlob, "connector", http.StatusForbidden},
		{"conn_diff", http.MethodGet, diffPath, "", "connector", http.StatusForbidden},
		{"viewer_list", http.MethodGet, listPath, "", "viewer", http.StatusOK},
		{"viewer_live", http.MethodPost, listPath, validLive, "viewer", http.StatusForbidden},
		{"viewer_blob", http.MethodPost, blobPath, validBlob, "viewer", http.StatusForbidden},
		{"agent_blob", http.MethodPost, blobPath, validBlob, "agent", http.StatusOK},
		{"agent_live", http.MethodPost, listPath, validLive, "agent", http.StatusOK},
		{"agent_op_trigger", http.MethodPost, listPath, opLive, "agent", http.StatusForbidden},
		{"member_op_trigger", http.MethodPost, listPath, opLive, "member", http.StatusOK},
		{"maint_list", http.MethodGet, listPath, "", "maintainer", http.StatusOK},
		{"unreg_delete_live", http.MethodDelete, listPath, "", "maintainer", http.StatusForbidden},
		{"unreg_put_live", http.MethodPut, listPath, "", "maintainer", http.StatusForbidden},
		{"unreg_get_blobs", http.MethodGet, blobPath, "", "maintainer", http.StatusForbidden},
		{"unreg_post_diff", http.MethodPost, diffPath, "", "maintainer", http.StatusForbidden},
	}
	for _, tc := range cases {
		rec := call(tc.method, tc.path, tc.body, tokens[tc.role])
		if rec.Code != tc.want {
			t.Fatalf("%s (%s %s role=%s) = %d want %d body=%s", tc.name, tc.method, tc.path, tc.role, rec.Code, tc.want, rec.Body.String())
		}
	}
}

func doDeskSnapshotReq(t *testing.T, f *projectFixture, method, path string, body any, asAgent bool) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, origin+path, &buf)
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	tok := f.app.OperatorToken()
	if asAgent {
		tok = AgentToken(f.app)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func TestRunSnapshotsEndRunAndPruneGCPG(t *testing.T) {
	f := newProjectFixture(t)
	root := f.app.repos[f.app.project].Path
	if err := os.WriteFile(filepath.Join(root, "app.go"), []byte("package main\nfunc x() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.git("add", "app.go")
	f.git("commit", "-m", "add app.go")
	f.git("branch", "-f", "main", "HEAD")

	run1, runsRef1 := verifyStopRunSnapshotGC(t, f, root)
	activeRun, activeLiveRef, orphanLiveRef := verifySubmitRunAndPruneSnapshotGC(t, f, root, run1, runsRef1)
	if gitRefExists(t, root, orphanLiveRef) {
		t.Fatalf("expected orphan %s to be pruned", orphanLiveRef)
	}
	if !gitRefExists(t, root, activeLiveRef) || !gitRefExists(t, root, runsRef1) {
		t.Fatalf("expected active %s and %s to survive PruneLiveSnapshotRefs (activeRun=%d)", activeLiveRef, runsRef1, activeRun)
	}
	if _, err := dbgen.New(f.app.db).RunLiveSnapshotCountByRun(t.Context(), run1); err != nil {
		t.Fatalf("DB query after prune: %v", err)
	}
}

func verifyStopRunSnapshotGC(t *testing.T, f *projectFixture, root string) (int64, string) {
	t.Helper()
	task1, run1, base1 := startSnapshotWorkRun(t, f, "stop-gc", "feat/snap-stop", "worker-stop", []string{"app.go"})
	liveRef1, _ := gitcheck.LiveSnapshotRef(run1)
	runsRef1 := fmt.Sprintf("refs/vernier/runs/%d", run1)
	f.git("update-ref", runsRef1, base1)

	if err := os.WriteFile(filepath.Join(root, "app.go"), []byte("package main\nfunc x() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := doDeskSnapshotReq(t, f, http.MethodPost, fmt.Sprintf("/api/runs/%d/snapshots/blobs", run1), runtime.RecordWriteBlobSnapshotRequest{
		FilePath: "app.go", ToolCallID: "tc-stop-1",
	}, true); rec.Code != http.StatusOK {
		t.Fatalf("record blob run1 = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doDeskSnapshotReq(t, f, http.MethodPost, fmt.Sprintf("/api/runs/%d/snapshots", run1), runtime.CaptureLiveSnapshotRequest{
		TriggerKind: "eval_check",
	}, true); rec.Code != http.StatusOK {
		t.Fatalf("capture cp1 run1 = %d body=%s", rec.Code, rec.Body.String())
	}
	if !gitRefExists(t, root, liveRef1) {
		t.Fatalf("expected %s to exist after checkpoint capture", liveRef1)
	}
	if err := os.WriteFile(filepath.Join(root, "app.go"), []byte("package main\nfunc x() int { return 3 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := doDeskSnapshotReq(t, f, http.MethodPost, fmt.Sprintf("/api/runs/%d/snapshots", run1), runtime.CaptureLiveSnapshotRequest{
		TriggerKind: "pre_submit",
	}, true); rec.Code != http.StatusOK {
		t.Fatalf("capture cp2 run1 = %d body=%s", rec.Code, rec.Body.String())
	}
	diffRec := doDeskSnapshotReq(t, f, http.MethodGet, fmt.Sprintf("/api/runs/%d/snapshots/diff?from_seq=1&to_seq=2", run1), nil, false)
	if diffRec.Code != http.StatusOK || !strings.Contains(diffRec.Body.String(), "return 3") {
		t.Fatalf("GET diff run1 = %d body=%s", diffRec.Code, diffRec.Body.String())
	}

	f.post(t, Command{Action: "stop", Task: task1, Run: run1, Holder: "worker-stop"}, 200)
	if gitRefExists(t, root, liveRef1) {
		t.Fatalf("expected %s to be deleted when run %d stopped", liveRef1, run1)
	}
	if !gitRefExists(t, root, runsRef1) {
		t.Fatalf("expected %s to remain untouched after live ref GC", runsRef1)
	}
	listAfterStop := doDeskSnapshotReq(t, f, http.MethodGet, fmt.Sprintf("/api/runs/%d/snapshots", run1), nil, false)
	var listed runtime.RunSnapshotsResponse
	if listAfterStop.Code != http.StatusOK || json.Unmarshal(listAfterStop.Body.Bytes(), &listed) != nil || listed.Active || listed.LiveCount != 2 || listed.BlobCount != 1 {
		t.Fatalf("unexpected snapshots after stop: code=%d resp=%+v", listAfterStop.Code, listed)
	}
	if rec := doDeskSnapshotReq(t, f, http.MethodPost, fmt.Sprintf("/api/runs/%d/snapshots", run1), runtime.CaptureLiveSnapshotRequest{TriggerKind: "test_run"}, true); rec.Code != http.StatusConflict {
		t.Fatalf("write to stopped run = %d want 409", rec.Code)
	}
	return run1, runsRef1
}

func verifySubmitRunAndPruneSnapshotGC(t *testing.T, f *projectFixture, root string, stoppedRun int64, runsRef1 string) (int64, string, string) {
	t.Helper()
	f.git("checkout", "--", "app.go")
	task2, run2, _ := startSnapshotWorkRun(t, f, "submit-gc", "feat/snap-submit", "worker-submit", []string{"app.go"})
	liveRef2, _ := gitcheck.LiveSnapshotRef(run2)
	if err := os.WriteFile(filepath.Join(root, "app.go"), []byte("package main\nfunc x() int { return 42 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := doDeskSnapshotReq(t, f, http.MethodPost, fmt.Sprintf("/api/runs/%d/snapshots", run2), runtime.CaptureLiveSnapshotRequest{
		TriggerKind: "pre_submit",
	}, true); rec.Code != http.StatusOK {
		t.Fatalf("capture cp run2 = %d body=%s", rec.Code, rec.Body.String())
	}
	if !gitRefExists(t, root, liveRef2) {
		t.Fatalf("expected %s before submit", liveRef2)
	}
	f.git("add", "app.go")
	f.git("commit", "-m", "submit change")
	head2 := f.git("rev-parse", "HEAD")
	acceptedAction(t, postFeature(f.handler, Command{
		Action: "submit", Task: task2, Part: "R1", Run: run2, Root: root, Branch: "feat/snap-submit",
		SHA: head2, Holder: "worker-submit", Body: "Submitted", Rev: f.Rev,
	}))
	f.read(t)
	if gitRefExists(t, root, liveRef2) {
		t.Fatalf("expected %s to be deleted on submit", liveRef2)
	}

	_, activeRun, activeBase := startSnapshotWorkRun(t, f, "prune-gc", "feat/snap-active", "worker-active", []string{"extra.go"})
	activeLiveRef, _ := gitcheck.LiveSnapshotRef(activeRun)
	orphanLiveRef, _ := gitcheck.LiveSnapshotRef(stoppedRun)
	f.git("update-ref", activeLiveRef, activeBase)
	f.git("update-ref", orphanLiveRef, activeBase)

	removed, err := PruneLiveSnapshotRefs(t.Context(), f.app)
	if err != nil {
		t.Fatalf("PruneLiveSnapshotRefs: %v", err)
	}
	if !slices.Contains(removed, stoppedRun) || slices.Contains(removed, activeRun) {
		t.Fatalf("unexpected PruneLiveSnapshotRefs removed=%v (want %d removed, %d kept)", removed, stoppedRun, activeRun)
	}
	return activeRun, activeLiveRef, orphanLiveRef
}
