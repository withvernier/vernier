package coordination_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/transaction"
	"vernier/internal/schedule"
)

type stubCoordinatorSupervisor struct {
	mu      sync.Mutex
	started []coordination.CoordinatorDispatch
	stopped []int64
	logs    map[int64]string
}

func (s *stubCoordinatorSupervisor) StartDispatch(_ context.Context, d coordination.CoordinatorDispatch, _ coordinator.RunnerProfile) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.started = append(s.started, d)
	return nil
}

func (s *stubCoordinatorSupervisor) StopDispatch(_ context.Context, dispatchID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = append(s.stopped, dispatchID)
	return nil
}

func (s *stubCoordinatorSupervisor) ReadLogTail(dispatchID int64, _ int) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logs[dispatchID], nil
}

func (s *stubCoordinatorSupervisor) startedCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.started)
}

func (s *stubCoordinatorSupervisor) stoppedIDs() []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int64(nil), s.stopped...)
}

type coordTestFixture struct {
	app     *App
	handler http.Handler
	host    string
	cfgDir  string
	sup     *stubCoordinatorSupervisor
}

func newCoordinatorFixture(t *testing.T) *coordTestFixture {
	t.Helper()
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_HUB_REPO", "")
	dataDir := newTempDeskDir(t, "ctx-coord-test-")
	repoDir := initTestGitRepo(t)
	if err := os.MkdirAll(filepath.Join(repoDir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"pkg/a.go", "pkg/b.go", "pkg/c.go"} {
		if err := os.WriteFile(filepath.Join(repoDir, rel), []byte("package pkg\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfgDir := newTempDeskDir(t, "ctx-coord-cfg-")
	app, err := OpenProject(t.Context(), dataDir, repoDir, "main")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	t.Cleanup(app.Close)
	app.coordination().SetCoordinatorConfigDir(cfgDir)
	app.coordination().SetCoordinatorLookPath(func(bin string) (string, error) {
		if bin == "codex" || bin == "claude" || bin == "agy" {
			return "/usr/local/bin/" + bin, nil
		}
		return "", errors.New("not found")
	})
	sup := &stubCoordinatorSupervisor{logs: map[int64]string{}}
	app.coordination().SetCoordinatorSupervisor(sup)
	const host = "127.0.0.1:8791"
	return &coordTestFixture{app: app, handler: app.Handler(host), host: host, cfgDir: cfgDir, sup: sup}
}

func (f *coordTestFixture) doOperator(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, "http://"+f.host+path, bytes.NewReader(raw))
	req.Host = f.host
	req.Header.Set("Authorization", "Bearer "+f.app.OperatorToken())
	req.Header.Set("X-VRN-Desk", "1")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func (f *coordTestFixture) mustOperatorJSON(t *testing.T, method, path string, body, dst any) {
	t.Helper()
	rec := f.doOperator(t, method, path, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s %s = %d %s", method, path, rec.Code, rec.Body.String())
	}
	if dst != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *coordTestFixture) currentRev(t *testing.T) int64 {
	t.Helper()
	var rev int64
	f.mustOperatorJSON(t, http.MethodGet, "/api/revision", nil, &rev)
	return rev
}

func (f *coordTestFixture) createApprovedTask(t *testing.T, title string, paths []string) string {
	t.Helper()
	var created, planned transaction.Result
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{Action: "create", Title: title, Body: "task body", Repo: f.app.project, Rev: f.currentRev(t)}, &created)
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{Action: "plan", Task: created.Task, Rows: []Criteria{{Text: "part R1", Paths: paths}}, Rev: f.currentRev(t)}, &planned)
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{Action: "approve", ID: planned.Request, Rev: f.currentRev(t)}, nil)
	return created.Task
}

func (f *coordTestFixture) getStatus(t *testing.T) coordination.CoordinatorStatusResponse {
	t.Helper()
	var status coordination.CoordinatorStatusResponse
	f.mustOperatorJSON(t, http.MethodGet, "/api/coordinator/status", nil, &status)
	return status
}

func TestCoordinatorL2DecisionSSEPopulatesMWISQueueAndConfirmFlow(t *testing.T) {
	f := newCoordinatorFixture(t)

	// Two non-overlapping leaves beat one wide directory task via shared MWIS scheduler.
	f.createApprovedTask(t, "P1 · wide task", []string{"pkg/"})
	f.createApprovedTask(t, "P1 · leaf A", []string{"pkg/a.go"})
	f.createApprovedTask(t, "P1 · leaf B", []string{"pkg/b.go"})

	// Wait for the SSE-driven coordinator subscriber to react to operator L2 decisions automatically.
	var status coordination.CoordinatorStatusResponse
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		status = f.getStatus(t)
		if status.ReadyCount == 2 && len(status.Waiting) == 1 {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if status.Mode != coordinator.ModeSuggest {
		t.Fatalf("expected default mode=suggest, got %q", status.Mode)
	}
	if status.ReadyCount != 2 || len(status.Waiting) != 1 {
		t.Fatalf("expected SSE to populate 2 MWIS pending_confirm + 1 waiting, got ready=%d waiting=%d dispatches=%+v", status.ReadyCount, len(status.Waiting), status.Dispatches)
	}
	if f.sup.startedCount() != 0 {
		t.Fatalf("suggest mode must not auto-start supervisor, started=%d", f.sup.startedCount())
	}
	// Confirm the first pending dispatch with explicit claude profile, skip the second.
	firstID, secondID := status.Dispatches[0].ID, status.Dispatches[1].ID
	appRec := f.doOperator(t, http.MethodPost, "/api/coordinator/dispatches/approve", coordination.CoordinatorApproveRequest{IDs: []int64{firstID}, ProfileID: "claude"})
	if appRec.Code != http.StatusOK {
		t.Fatalf("approve dispatch = %d %s", appRec.Code, appRec.Body.String())
	}
	if f.sup.startedCount() != 1 {
		t.Fatalf("expected supervisor StartDispatch called once, got %d", f.sup.startedCount())
	}
	skipRec := f.doOperator(t, http.MethodPost, "/api/coordinator/dispatches/skip", coordination.CoordinatorSkipRequest{IDs: []int64{secondID}})
	if skipRec.Code != http.StatusOK {
		t.Fatalf("skip dispatch = %d %s", skipRec.Code, skipRec.Body.String())
	}
	// Refresh must NOT re-queue the skipped dispatch for the same plan version.
	refRec := f.doOperator(t, http.MethodPost, "/api/coordinator/refresh", nil)
	if refRec.Code != http.StatusOK {
		t.Fatalf("refresh = %d %s", refRec.Code, refRec.Body.String())
	}
	after := f.getStatus(t)
	if after.ReadyCount != 0 || after.ActiveCount != 1 {
		t.Fatalf("expected 0 ready and 1 active after approve+skip, got ready=%d active=%d", after.ReadyCount, after.ActiveCount)
	}
}

func TestCoordinatorArmedModeLimitsAndEmergencyStop(t *testing.T) {
	f := newCoordinatorFixture(t)
	f.createApprovedTask(t, "P0 · urgent A", []string{"pkg/a.go"})
	f.createApprovedTask(t, "P1 · normal B", []string{"pkg/b.go"})
	maxP, budget := 1, 1
	modeRec := f.doOperator(t, http.MethodPost, "/api/coordinator/mode", coordination.CoordinatorModeRequest{Mode: coordinator.ModeArmed, MaxParallel: &maxP, WaveBudget: &budget})
	if modeRec.Code != http.StatusOK {
		t.Fatalf("POST /api/coordinator/mode armed = %d %s", modeRec.Code, modeRec.Body.String())
	}
	var armed coordination.CoordinatorStatusResponse
	if err := json.Unmarshal(modeRec.Body.Bytes(), &armed); err != nil {
		t.Fatal(err)
	}
	if armed.Mode != coordinator.ModeArmed || armed.ActiveCount != 1 || armed.WaveUsed != 1 || armed.ReadyCount != 1 {
		t.Fatalf("expected armed mode to respect max_parallel=1/wave_budget=1, got %+v", armed)
	}
	if f.sup.startedCount() != 1 {
		t.Fatalf("expected exactly 1 auto-started dispatch, got %d", f.sup.startedCount())
	}
	// Emergency stop pauses coordinator and stops active dispatches.
	stopRec := f.doOperator(t, http.MethodPost, "/api/coordinator/stop-all", nil)
	if stopRec.Code != http.StatusOK {
		t.Fatalf("POST /api/coordinator/stop-all = %d %s", stopRec.Code, stopRec.Body.String())
	}
	var stopped coordination.CoordinatorStatusResponse
	if err := json.Unmarshal(stopRec.Body.Bytes(), &stopped); err != nil {
		t.Fatal(err)
	}
	if stopped.Mode != coordinator.ModePaused || stopped.ActiveCount != 0 {
		t.Fatalf("expected paused with 0 active after stop-all, got mode=%q active=%d", stopped.Mode, stopped.ActiveCount)
	}
	if len(f.sup.stoppedIDs()) != 1 {
		t.Fatalf("expected supervisor StopDispatch called once, got %v", f.sup.stoppedIDs())
	}
}

func TestCoordinatorUnlimitedWaveBudgetAndBounds(t *testing.T) {
	f := newCoordinatorFixture(t)
	f.createApprovedTask(t, "P0 · task A", []string{"pkg/a.go"})
	f.createApprovedTask(t, "P1 · task B", []string{"pkg/b.go"})
	f.createApprovedTask(t, "P2 · task C", []string{"pkg/c.go"})
	for _, bad := range []int{-1, 501} {
		v := bad
		if rec := f.doOperator(t, http.MethodPost, "/api/coordinator/mode", coordination.CoordinatorModeRequest{WaveBudget: &v}); rec.Code != http.StatusBadRequest {
			t.Fatalf("wave_budget=%d: want 400, got %d %s", bad, rec.Code, rec.Body.String())
		}
	}
	maxB := 500
	if rec := f.doOperator(t, http.MethodPost, "/api/coordinator/mode", coordination.CoordinatorModeRequest{WaveBudget: &maxB}); rec.Code != http.StatusOK {
		t.Fatalf("wave_budget=500: want 200, got %d %s", rec.Code, rec.Body.String())
	}
	maxP, unlimited := 2, 0
	rec := f.doOperator(t, http.MethodPost, "/api/coordinator/mode", coordination.CoordinatorModeRequest{Mode: coordinator.ModeArmed, MaxParallel: &maxP, WaveBudget: &unlimited})
	if rec.Code != http.StatusOK {
		t.Fatalf("mode armed wave_budget=0 = %d %s", rec.Code, rec.Body.String())
	}
	var st coordination.CoordinatorStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.WaveBudget != 0 || st.ActiveCount != 2 || st.WaveUsed != 2 || st.ReadyCount != 1 {
		t.Fatalf("expected wave_budget=0 to auto-start up to max_parallel=2, got %+v", st)
	}
	var runningID int64
	for _, d := range st.Dispatches {
		if d.Status == coordinator.DispatchQueued || d.Status == coordinator.DispatchRunning {
			runningID = d.ID
			break
		}
	}
	if stopRec := f.doOperator(t, http.MethodPost, fmt.Sprintf("/api/coordinator/dispatches/%d/stop", runningID), nil); stopRec.Code != http.StatusOK {
		t.Fatalf("stop dispatch %d = %d %s", runningID, stopRec.Code, stopRec.Body.String())
	}
	refRec := f.doOperator(t, http.MethodPost, "/api/coordinator/refresh", nil)
	if refRec.Code != http.StatusOK {
		t.Fatalf("refresh = %d %s", refRec.Code, refRec.Body.String())
	}
	var after coordination.CoordinatorStatusResponse
	if err := json.Unmarshal(refRec.Body.Bytes(), &after); err != nil {
		t.Fatal(err)
	}
	if after.ActiveCount != 2 || after.WaveUsed != 3 || f.sup.startedCount() != 3 {
		t.Fatalf("expected continuous auto-start with wave_budget=0, got active=%d waveUsed=%d started=%d", after.ActiveCount, after.WaveUsed, f.sup.startedCount())
	}
}

func TestCoordinatorRunnersSaveAndDryRunAPI(t *testing.T) {
	f := newCoordinatorFixture(t)
	// Reject forbidden operator token in env_allow.
	badRec := f.doOperator(t, http.MethodPut, "/api/coordinator/runners", coordinator.RunnersConfig{Profiles: map[string]coordinator.RunnerProfile{"bad": {Binary: "codex", EnvAllow: []string{"VRN_OPERATOR_TOKEN"}}}})
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for forbidden env_allow token, got %d body=%s", badRec.Code, badRec.Body.String())
	}
	// Save valid case-preserved custom profile atomically with 0600 permissions.
	putRec := f.doOperator(t, http.MethodPut, "/api/coordinator/runners", coordinator.RunnersConfig{
		DefaultProfile: "CustomClaude",
		Profiles: map[string]coordinator.RunnerProfile{
			"CustomClaude":     {Label: "Custom Claude", Binary: "claude", Parser: coordinator.ParserClaudeJSONL, Env: map[string]string{"ANTHROPIC_MODEL": "claude-sonnet-4"}},
			"synthetic-runner": {Binary: filepath.Join(t.TempDir(), "synthetic-binary")},
		},
	})
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/coordinator/runners = %d %s", putRec.Code, putRec.Body.String())
	}
	info, err := os.Stat(filepath.Join(f.cfgDir, coordinator.RunnersConfigFilename))
	if err != nil {
		t.Fatalf("expected runners.yaml created: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected runners.yaml mode 0600, got %04o", info.Mode().Perm())
	}
	// Dry-run for a configured profile with a missing binary returns available=false with error message.
	dryRec := f.doOperator(t, http.MethodPost, "/api/coordinator/runners/synthetic-runner/dry-run", nil)
	if dryRec.Code != http.StatusOK {
		t.Fatalf("POST /api/coordinator/runners/synthetic-runner/dry-run = %d %s", dryRec.Code, dryRec.Body.String())
	}
	var dry coordinator.DryRunResult
	if err := json.Unmarshal(dryRec.Body.Bytes(), &dry); err != nil {
		t.Fatal(err)
	}
	if dry.ProfileID != "synthetic-runner" || filepath.Base(dry.Binary) != "synthetic-binary" || dry.Available || dry.Error == "" {
		t.Fatalf("expected unavailable dry-run for synthetic-runner, got %+v", dry)
	}
}

func openBareCoordinatorApp(t *testing.T) (*App, string) {
	t.Helper()
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_HUB_REPO", "")
	dataDir, repoDir, cfgDir := newTempDeskDir(t, "ctx-coord-bare-"), initTestGitRepo(t), newTempDeskDir(t, "ctx-coord-bare-cfg-")
	app, err := OpenProject(t.Context(), dataDir, repoDir, "main")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	t.Cleanup(app.Close)
	app.coordination().SetCoordinatorConfigDir(cfgDir)
	return app, repoDir
}

func TestCoordinatorStartWiresDefaultSupervisorAndRespectsOverride(t *testing.T) {
	app, _ := openBareCoordinatorApp(t)
	_ = app.Handler("127.0.0.1:8791")
	if sup := app.coordination().CoordinatorEngine().ResolveSupervisor(); !isDefaultSupervisor(sup) {
		t.Fatalf("expected default *DeskCoordinatorSupervisor after start, got %T (%v)", sup, sup)
	}
	// Overriding after start replaces the default supervisor.
	afterStub := &stubCoordinatorSupervisor{logs: map[int64]string{}}
	app.coordination().SetCoordinatorSupervisor(afterStub)
	if got := app.coordination().CoordinatorEngine().ResolveSupervisor(); got != afterStub {
		t.Fatalf("expected post-start SetCoordinatorSupervisor override to take effect, got %T", got)
	}
	// Overriding before start is preserved by start().
	app2, _ := openBareCoordinatorApp(t)
	preStub := &stubCoordinatorSupervisor{logs: map[int64]string{}}
	app2.coordination().SetCoordinatorSupervisor(preStub)
	_ = app2.Handler("127.0.0.1:8791")
	if got := app2.coordination().CoordinatorEngine().ResolveSupervisor(); got != preStub {
		t.Fatalf("expected pre-start SetCoordinatorSupervisor override preserved, got %T", got)
	}
}

func isDefaultSupervisor(s coordination.CoordinatorSupervisor) bool {
	_, ok := s.(*DeskCoordinatorSupervisor)
	return ok
}

func TestCoordinatorStartViaSupervisorFailsClosedWithoutSupervisorOrProfile(t *testing.T) {
	f := newCoordinatorFixture(t)
	f.createApprovedTask(t, "P1 · nil supervisor", []string{"pkg/a.go"})
	if rec := f.doOperator(t, http.MethodPost, "/api/coordinator/refresh", nil); rec.Code != http.StatusOK {
		t.Fatalf("refresh = %d %s", rec.Code, rec.Body.String())
	}
	st := f.getStatus(t)
	if len(st.Dispatches) != 1 {
		t.Fatalf("expected 1 pending dispatch, got %+v", st.Dispatches)
	}
	dispatchID := st.Dispatches[0].ID

	// Case 1: sup == nil must mark dispatch failed instead of leaving it queued.
	f.app.coordination().SetCoordinatorSupervisor(nil)
	appRec := f.doOperator(t, http.MethodPost, "/api/coordinator/dispatches/approve", coordination.CoordinatorApproveRequest{IDs: []int64{dispatchID}, ProfileID: "codex"})
	if appRec.Code != http.StatusOK {
		t.Fatalf("approve with nil supervisor = %d %s", appRec.Code, appRec.Body.String())
	}
	var approvedResp coordination.CoordinatorDispatchesResponse
	if err := json.Unmarshal(appRec.Body.Bytes(), &approvedResp); err != nil {
		t.Fatal(err)
	}
	if len(approvedResp.Dispatches) != 1 || approvedResp.Dispatches[0].Status != coordinator.DispatchFailed || approvedResp.Dispatches[0].ErrorMessage == "" {
		t.Fatalf("expected dispatch failed with error_message when sup==nil, got %+v", approvedResp.Dispatches)
	}
	if afterNil := f.getStatus(t); afterNil.ActiveCount != 0 {
		t.Fatalf("expected 0 active dispatches after nil-supervisor fail-closed, got %d", afterNil.ActiveCount)
	}

	// Case 2: armed mode with unavailable profile (!hasProfile) must mark dispatch failed.
	f.app.coordination().SetCoordinatorSupervisor(f.sup)
	f.createApprovedTask(t, "P1 · no profile", []string{"pkg/b.go"})

	missingProfile := "missing-profile"
	modeRec := f.doOperator(t, http.MethodPost, "/api/coordinator/mode", coordination.CoordinatorModeRequest{Mode: coordinator.ModeArmed, DefaultProfile: &missingProfile})
	if modeRec.Code != http.StatusOK {
		t.Fatalf("POST /api/coordinator/mode armed = %d %s", modeRec.Code, modeRec.Body.String())
	}
	var armed coordination.CoordinatorStatusResponse
	if err := json.Unmarshal(modeRec.Body.Bytes(), &armed); err != nil {
		t.Fatal(err)
	}
	if armed.ActiveCount != 0 || f.sup.startedCount() != 0 {
		t.Fatalf("expected 0 active and 0 supervisor starts when no profile available, got active=%d started=%d", armed.ActiveCount, f.sup.startedCount())
	}
	var foundNoProfile bool
	for _, d := range armed.Dispatches {
		if d.TaskTitle == "P1 · no profile" {
			foundNoProfile = true
			if d.Status != coordinator.DispatchFailed || !strings.Contains(d.ErrorMessage, "профиль") {
				t.Fatalf("expected no-profile dispatch failed with profile error, got %+v", d)
			}
		}
	}
	if !foundNoProfile {
		t.Fatalf("expected no-profile dispatch in status list, got %+v", armed.Dispatches)
	}
}

func TestCoordinatorStartReconcilesOrphanedDispatchesAndReleasesWorkRun(t *testing.T) {
	app, repoDir := openBareCoordinatorApp(t)
	ctx, q := t.Context(), dbgen.New(app.db)
	// Create an approved task and an active work_run to verify stale work_run release.
	rev, err := q.GetDeskRev(ctx)
	if err != nil {
		t.Fatal(err)
	}
	created, err := app.change(ctx, Command{Action: "create", Title: "P1 · orphan running", Body: "body", Repo: app.project, Rev: rev})
	if err != nil {
		t.Fatal(err)
	}
	rev, _ = q.GetDeskRev(ctx)
	planned, err := app.change(ctx, Command{Action: "plan", Task: created.Task, Rows: []Criteria{{Text: "R1", Paths: []string{"pkg/a.go"}}}, Rev: rev})
	if err != nil {
		t.Fatal(err)
	}
	rev, _ = q.GetDeskRev(ctx)
	if _, err := app.change(ctx, Command{Action: "approve", ID: planned.Request, Rev: rev}); err != nil {
		t.Fatal(err)
	}
	rev, _ = q.GetDeskRev(ctx)
	wtPath, branch, baseSHA, err := coordination.CoordinatorWorktrees().Create(ctx, app.repos[app.project], "VRN-902", "R1", "codex", "main")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupRunnerWorktree(repoDir, wtPath, branch) })
	runRes, err := app.change(ctx, Command{Action: "start", Rev: rev, Task: created.Task, Part: "R1", Holder: "codex-orphan-r1", Root: wtPath, Branch: branch, SHA: baseSHA})
	if err != nil {
		t.Fatal(err)
	}
	taskID := created.Task
	insertPending := func(taskKey string, tid *string) dbgen.CoordinatorDispatch {
		t.Helper()
		row, err := q.CoordinatorUpsertPendingDispatch(ctx, dbgen.CoordinatorUpsertPendingDispatchParams{TaskID: tid, TaskKey: taskKey, TaskTitle: taskKey, PartKey: "R1", PlanVersion: 1, Repo: app.project, Priority: 1, ProfileID: "codex", BaseRef: "main", Paths: []byte(`["pkg/a.go"]`)})
		if err != nil {
			t.Fatalf("upsert %s: %v", taskKey, err)
		}
		return row
	}
	queuedRow := insertPending("VRN-901", nil)
	if queuedRow, err = q.CoordinatorApproveDispatch(ctx, dbgen.CoordinatorApproveDispatchParams{ID: queuedRow.ID, ProfileID: "codex", Holder: "h-queued"}); err != nil {
		t.Fatal(err)
	}
	runningRow := insertPending("VRN-902", &taskID)
	if runningRow, err = q.CoordinatorApproveDispatch(ctx, dbgen.CoordinatorApproveDispatchParams{ID: runningRow.ID, ProfileID: "codex", Holder: "codex-orphan-r1"}); err != nil {
		t.Fatal(err)
	}
	if runningRow, err = q.CoordinatorMarkDispatchRunning(ctx, dbgen.CoordinatorMarkDispatchRunningParams{ID: runningRow.ID, WorkRunID: runRes.Run, Branch: "coord/orphan", WorktreePath: repoDir, Pid: 999999, Pgid: 999999}); err != nil {
		t.Fatal(err)
	}
	stalledRow := insertPending("VRN-903", nil)
	if stalledRow, err = q.CoordinatorApproveDispatch(ctx, dbgen.CoordinatorApproveDispatchParams{ID: stalledRow.ID, ProfileID: "codex", Holder: "h-stalled"}); err != nil {
		t.Fatal(err)
	}
	if stalledRow, err = q.CoordinatorMarkDispatchRunning(ctx, dbgen.CoordinatorMarkDispatchRunningParams{ID: stalledRow.ID, WorkRunID: 0, Branch: "coord/stalled", WorktreePath: repoDir, Pid: 999998, Pgid: 999998}); err != nil {
		t.Fatal(err)
	}
	if stalledRow, err = q.CoordinatorMarkDispatchStalled(ctx, stalledRow.ID); err != nil {
		t.Fatal(err)
	}
	pendingRow := insertPending("VRN-904", nil)
	// Starting the coordinator via Handler() must reconcile queued/running/stalled orphans, leave pending_confirm intact, and release work_run.
	_ = app.Handler("127.0.0.1:8791")
	for _, id := range []int64{queuedRow.ID, runningRow.ID, stalledRow.ID} {
		got, err := q.CoordinatorGetDispatchByID(ctx, id)
		if err != nil {
			t.Fatalf("get dispatch %d: %v", id, err)
		}
		if got.Status != coordinator.DispatchStopped || got.ErrorMessage == "" {
			t.Fatalf("expected orphan dispatch %d marked stopped with message, got status=%q err=%q", id, got.Status, got.ErrorMessage)
		}
	}
	gotPending, err := q.CoordinatorGetDispatchByID(ctx, pendingRow.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotPending.Status != coordinator.DispatchPendingConfirm {
		t.Fatalf("expected pending_confirm dispatch preserved, got %q", gotPending.Status)
	}
	activeRuns, err := q.WorkCountActiveRunsForTask(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if activeRuns != 0 {
		t.Fatalf("expected stale work_run released on orphan reconciliation, active runs=%d", activeRuns)
	}
}

func TestCoordinatorStatusManualRuns(t *testing.T) {
	f := newCoordinatorFixture(t)
	rec := f.doOperator(t, http.MethodGet, "/api/coordinator/status", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("initial status = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"manual_runs":[]`) {
		t.Fatalf("expected non-nil empty manual_runs JSON array, got %s", rec.Body.String())
	}
	taskCoordID := f.createApprovedTask(t, "P1 · coord task", []string{"pkg/a.go"})
	taskManualID := f.createApprovedTask(t, "P1 · manual task", []string{"pkg/b.go"})
	f.mustOperatorJSON(t, http.MethodPost, "/api/coordinator/refresh", nil, nil)
	st := f.getStatus(t)
	var coordDispatch coordination.CoordinatorDispatch
	for _, d := range st.Dispatches {
		if d.TaskID == taskCoordID {
			coordDispatch = d
			break
		}
	}
	if coordDispatch.ID == 0 {
		t.Fatalf("expected pending dispatch for %s, got %+v", taskCoordID, st.Dispatches)
	}
	f.mustOperatorJSON(t, http.MethodPost, "/api/coordinator/dispatches/approve", coordination.CoordinatorApproveRequest{IDs: []int64{coordDispatch.ID}, ProfileID: "claude"}, nil)
	repo := f.app.repos[f.app.project]
	headSHA := runExecGit(t, repo.Path, "rev-parse", "HEAD")
	wtCoord := filepath.Join(repo.Path, ".worktrees", "coord-active")
	runExecGit(t, repo.Path, "worktree", "add", "-b", "feat/coord-active", wtCoord)
	var coordRun transaction.Result
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{Action: "start", Task: taskCoordID, Part: "R1", Repo: repo.Key, Root: wtCoord, Branch: "feat/coord-active", SHA: headSHA, Holder: coordDispatch.Holder, Rev: f.currentRev(t)}, &coordRun)
	if _, err := dbgen.New(f.app.db).CoordinatorMarkDispatchRunning(t.Context(), dbgen.CoordinatorMarkDispatchRunningParams{ID: coordDispatch.ID, WorkRunID: coordRun.Run, Branch: "feat/coord-active", WorktreePath: wtCoord, Pid: 1234, Pgid: 1234}); err != nil {
		t.Fatalf("mark dispatch running: %v", err)
	}
	wtManual := filepath.Join(repo.Path, ".worktrees", "manual-active")
	runExecGit(t, repo.Path, "worktree", "add", "-b", "feat/manual-active", wtManual)
	var manualRun transaction.Result
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{Action: "start", Task: taskManualID, Part: "R1", Repo: repo.Key, Root: wtManual, Branch: "feat/manual-active", SHA: headSHA, Holder: "manual-holder", Rev: f.currentRev(t)}, &manualRun)
	// GET /api/coordinator/status reflects live manual active runs without an explicit /refresh.
	live := f.getStatus(t)
	if live.ActiveCount != 1 || len(live.ManualRuns) != 1 || live.TotalActiveRuns != 2 {
		t.Fatalf("expected active=1 manual=1 total=2, got active=%d manual=%+v total=%d", live.ActiveCount, live.ManualRuns, live.TotalActiveRuns)
	}
	got := live.ManualRuns[0]
	if got.RunID != manualRun.Run || got.PartKey != "R1" || got.Title != "P1 · manual task" || got.Holder != "manual-holder" || got.Branch != "feat/manual-active" || got.TaskKey == coordDispatch.TaskKey {
		t.Fatalf("unexpected manual_runs[0]: %+v (coord=%s)", got, coordDispatch.TaskKey)
	}
	// Deduplication checks: active dispatches exclude by WorkRunID and TaskKey:PartKey; pending/stopped do not.
	deduped := coordination.BuildCoordinatorManualRuns(
		[]coordination.CoordinatorDispatch{
			{ID: 1, WorkRunID: 101, TaskKey: "VRN-10", PartKey: "R1", Status: coordinator.DispatchRunning},
			{ID: 2, WorkRunID: 0, TaskKey: "VRN-11", PartKey: "R1", Status: coordinator.DispatchQueued},
			{ID: 3, WorkRunID: 0, TaskKey: "VRN-12", PartKey: "R1", Status: coordinator.DispatchPendingConfirm},
			{ID: 4, WorkRunID: 104, TaskKey: "VRN-13", PartKey: "R1", Status: coordinator.DispatchStopped},
		},
		[]schedule.Active{
			{Task: "VRN-10", Part: "R1", Run: 101, Holder: "c1"},
			{Task: "VRN-99", Part: "R2", Run: 101, Holder: "c1-dup-run"},
			{Task: "VRN-11", Part: "R1", Run: 102, Holder: "c2-queued"},
			{Task: "VRN-12", Part: "R1", Run: 103, Holder: "m-pending", Title: "manual 12", Branch: "feat/12"},
			{Task: "VRN-13", Part: "R1", Run: 105, Holder: "m-after-stop", Title: "manual 13", Branch: "feat/13"},
		},
	)
	if len(deduped) != 2 || deduped[0].RunID != 103 || deduped[1].RunID != 105 {
		t.Fatalf("unexpected deduped manual runs: %+v", deduped)
	}
	// Stopping the manual run removes it from live status immediately.
	f.mustOperatorJSON(t, http.MethodPost, "/api/action", Command{Action: "stop", Task: taskManualID, Run: manualRun.Run, Rev: f.currentRev(t)}, nil)
	afterStop := f.getStatus(t)
	if afterStop.ActiveCount != 1 || len(afterStop.ManualRuns) != 0 || afterStop.TotalActiveRuns != 1 {
		t.Fatalf("expected active=1 manual=0 total=1 after stop, got active=%d manual=%+v total=%d", afterStop.ActiveCount, afterStop.ManualRuns, afterStop.TotalActiveRuns)
	}
}
