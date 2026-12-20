package coordination_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/crashdb"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/schedule"
)

type recordingResumeSupervisor struct {
	mu      sync.Mutex
	started []coordination.CoordinatorDispatch
	resumed []coordination.CoordinatorDispatch
}

func (s *recordingResumeSupervisor) StartDispatch(_ context.Context, d coordination.CoordinatorDispatch, _ coordinator.RunnerProfile) error {
	s.mu.Lock()
	s.started = append(s.started, d)
	s.mu.Unlock()
	return nil
}
func (s *recordingResumeSupervisor) ResumeDispatch(_ context.Context, d, _ coordination.CoordinatorDispatch, _ coordinator.RunnerProfile, _ string) error {
	s.mu.Lock()
	s.resumed = append(s.resumed, d)
	s.mu.Unlock()
	return nil
}
func (s *recordingResumeSupervisor) StopDispatch(context.Context, int64) error { return nil }
func (s *recordingResumeSupervisor) ReadLogTail(int64, int) (string, error)    { return "", nil }
func (s *recordingResumeSupervisor) counts() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.started), len(s.resumed)
}
func (s *recordingResumeSupervisor) resumedList() []coordination.CoordinatorDispatch {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]coordination.CoordinatorDispatch, len(s.resumed))
	copy(out, s.resumed)
	return out
}

func initRecoveryTestEnv(t *testing.T) (dataDir, repoDir, cfgDir, logDir string) {
	t.Helper()
	requireDeskPostgres(t)
	t.Setenv("VRN_OV_HUB_REPO", "")
	dataDir, repoDir = newTempDeskDir(t, "ctx-rec-data-"), initTestGitRepo(t)
	for _, rel := range []string{"pkg/a.go", "pkg/b.go", "pkg/c.go", "pkg/d.go"} {
		full := filepath.Join(repoDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("package pkg\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dataDir, repoDir, newTempDeskDir(t, "ctx-rec-cfg-"), newTempDeskDir(t, "ctx-rec-logs-")
}

func reopenRecoveryApp(t *testing.T, dataDir, repoDir, cfgDir string) *App {
	t.Helper()
	app, err := OpenProject(t.Context(), dataDir, repoDir, "main")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	app.coordination().SetCoordinatorConfigDir(cfgDir)
	return app
}

func allowRecoveryProfiles(app *App, bins ...string) {
	app.coordination().SetCoordinatorLookPath(func(bin string) (string, error) {
		for _, want := range bins {
			if bin == want {
				return "/usr/local/bin/" + bin, nil
			}
		}
		return "", errors.New("not found")
	})
}

func writeFakeAutoResumeAgy(t *testing.T, sessionID string) string {
	t.Helper()
	fakeAgy := filepath.Join(t.TempDir(), "agy")
	script := `#!/bin/sh
case "$*" in
  *"--conversation ` + sessionID + `"*)
    printf 'AUTO_RESUMED_OK cwd=%s wip=%s args=%s\n' "$(pwd)" "$(cat pkg/a.go)" "$*"
    exit 0 ;;
esac
mkdir -p pkg
printf '// wip-before-restart' > pkg/a.go
printf '{"type":"step_update","conversation_id":"` + sessionID + `","status":"editing"}\n'
sleep 30
`
	if err := os.WriteFile(fakeAgy, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake agy: %v", err)
	}
	return fakeAgy
}

func TestCoordinatorRestartAutoResumesWorkerWithRealSupervisor(t *testing.T) {
	dataDir, repoDir, cfgDir, logDir := initRecoveryTestEnv(t)
	const host = "127.0.0.1:8791"
	fakeAgy := writeFakeAutoResumeAgy(t, "conv-auto-resume-e2e")

	app1 := reopenRecoveryApp(t, dataDir, repoDir, cfgDir)
	sup1 := app1.coordination().AttachCoordinatorSupervisor(coordination.WithSupervisorLogDir(logDir), coordination.WithSupervisorStopGrace(150*time.Millisecond))
	f1 := &coordTestFixture{app: app1, handler: app1.Handler(host), host: host, cfgDir: cfgDir}
	allowTestBinaries(f1, fakeAgy)
	saveTestRunnerProfile(t, f1, "agy", coordinator.RunnerProfile{
		Label: "Fake Agy", Binary: fakeAgy,
		Args:       []string{"--dangerously-skip-permissions", "--output-format", "stream-json", "-p={{prompt}}"},
		Parser:     coordinator.ParserClaudeJSONL,
		PromptMode: coordinator.PromptModeArg,
	})
	_ = f1.createApprovedTask(t, "P1 · auto resume e2e", []string{"pkg/a.go"})
	// The fake worker exits without submitting. Allow one fresh launch plus its resume.
	agyProf, budget := "agy", 1
	if rec := f1.doOperator(t, http.MethodPost, "/api/coordinator/mode", coordination.CoordinatorModeRequest{
		Mode: coordinator.ModeArmed, DefaultProfile: &agyProf, WaveBudget: &budget,
	}); rec.Code != http.StatusOK {
		app1.Close()
		t.Fatalf("POST armed mode = %d %s", rec.Code, rec.Body.String())
	}

	var first coordination.CoordinatorDispatch
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline) && first.ID == 0; time.Sleep(30 * time.Millisecond) {
		for _, d := range f1.getStatus(t).Dispatches {
			if d.ProviderSessionID == "conv-auto-resume-e2e" && d.WorktreePath != "" {
				first = d
				break
			}
		}
	}
	if first.ID == 0 {
		app1.Close()
		t.Fatalf("expected provider_session_id captured, got %+v", f1.getStatus(t).Dispatches)
	}
	sup1.Shutdown(context.Background())
	stopped, ok := findDispatchByID(f1.getStatus(t), first.ID)
	app1.Close()
	if !ok || stopped.Status != coordinator.DispatchStopped || !stopped.InterruptedByRestart {
		t.Fatalf("expected stopped + interrupted_by_restart=true, got %+v", stopped)
	}

	// Simulate vrn-desk restart in armed mode: interrupted worker auto-resumes via ResumeDispatch in preserved worktree.
	app2 := reopenRecoveryApp(t, dataDir, repoDir, cfgDir)
	defer app2.Close()
	app2.coordination().AttachCoordinatorSupervisor(coordination.WithSupervisorLogDir(logDir), coordination.WithSupervisorStopGrace(150*time.Millisecond))
	allowTestBinaries(&coordTestFixture{app: app2}, fakeAgy)
	f2 := &coordTestFixture{app: app2, handler: app2.Handler(host), host: host, cfgDir: cfgDir}

	var resumed coordination.CoordinatorDispatch
	for _, d := range f2.getStatus(t).Dispatches {
		if d.ID != first.ID && d.TriggerEvent == "auto_resume" {
			resumed = d
			break
		}
	}
	if resumed.ID == 0 || resumed.WorktreePath != stopped.WorktreePath || resumed.Branch != stopped.Branch || resumed.ProviderSessionID != "conv-auto-resume-e2e" {
		t.Fatalf("expected auto_resume preserving worktree/branch/session, resumed=%+v stopped=%+v", resumed, stopped)
	}
	if done := waitForDispatchTerminal(t, f2, resumed.ID, 15*time.Second); done.Status != coordinator.DispatchCompleted {
		t.Fatalf("expected auto-resumed dispatch completed, got %+v", done)
	}
	logs := fetchDispatchLogs(t, f2, resumed.ID, 80)
	for _, want := range []string{"AUTO_RESUMED_OK", "wip=// wip-before-restart", "--conversation conv-auto-resume-e2e", stopped.WorktreePath} {
		if !strings.Contains(logs.Lines, want) {
			t.Fatalf("auto-resumed logs missing %q:\n%s", want, logs.Lines)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(repoDir, ".worktrees")); err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 preserved worktree (no fresh empty worktree), got %d err=%v", len(entries), err)
	}
}

func seedInterruptedDispatch(
	t *testing.T, ctx context.Context, q *dbgen.Queries,
	taskID, taskKey, title string, prio int32, worktreePath, branch, sessionID string,
	asOrphanRunning bool, workRunID int64,
) dbgen.CoordinatorDispatch {
	t.Helper()
	row, err := q.CoordinatorUpsertPendingDispatch(ctx, dbgen.CoordinatorUpsertPendingDispatchParams{
		TaskID: &taskID, TaskKey: taskKey, TaskTitle: title, PartKey: "R1", PlanVersion: 1,
		Priority: prio, ProfileID: "agy", BaseRef: "main", Paths: []byte(`["pkg/a.go"]`),
	})
	if err != nil {
		t.Fatalf("upsert %s: %v", taskKey, err)
	}
	row, err = q.CoordinatorApproveDispatch(ctx, dbgen.CoordinatorApproveDispatchParams{
		ID: row.ID, ProfileID: "agy", Holder: "agy-" + strings.ToLower(taskKey) + "-r1",
	})
	if err != nil {
		t.Fatalf("approve %s: %v", taskKey, err)
	}
	row, err = q.CoordinatorMarkDispatchRunning(ctx, dbgen.CoordinatorMarkDispatchRunningParams{
		ID: row.ID, WorkRunID: workRunID, Branch: branch, WorktreePath: worktreePath, Pid: 99991, Pgid: 99991,
	})
	if err != nil {
		t.Fatalf("mark running %s: %v", taskKey, err)
	}
	if sessionID != "" {
		if err := q.CoordinatorSetDispatchSessionID(ctx, dbgen.CoordinatorSetDispatchSessionIDParams{
			ID: row.ID, ProviderSessionID: sessionID,
		}); err != nil {
			t.Fatalf("set session %s: %v", taskKey, err)
		}
	}
	if !asOrphanRunning {
		if _, err := q.CoordinatorMarkDispatchInterruptedByRestart(ctx, dbgen.CoordinatorMarkDispatchInterruptedByRestartParams{
			ID: row.ID, ErrorMessage: "остановлен при перезапуске vrn-desk",
		}); err != nil {
			t.Fatalf("mark interrupted %s: %v", taskKey, err)
		}
	}
	got, err := q.CoordinatorGetDispatchByID(ctx, row.ID)
	if err != nil {
		t.Fatalf("get dispatch %s: %v", taskKey, err)
	}
	return got
}

func lookupRecoveryTaskKey(t *testing.T, ctx context.Context, app *App, taskID string) string {
	t.Helper()
	var raw json.RawMessage
	if err := app.db.QueryRow(ctx, stateQuery).Scan(&raw); err != nil {
		t.Fatalf("read state: %v", err)
	}
	snap, err := schedule.DecodeSnapshot(raw, nil)
	if err != nil {
		t.Fatalf("decode state: %v", err)
	}
	for _, tk := range snap.Tasks {
		if tk.ID == taskID {
			return tk.Key()
		}
	}
	t.Fatalf("task %s not found", taskID)
	return ""
}

func mustCreateTestWorktree(t *testing.T, app *App, taskKey string) (wt, branch, head string) {
	t.Helper()
	var err error
	if wt, branch, head, err = coordination.CoordinatorWorktrees().Create(t.Context(), app.repos[app.project], taskKey, "R1", "agy", "main"); err != nil {
		t.Fatalf("create worktree %s: %v", taskKey, err)
	}
	return wt, branch, head
}

func stubRecoveryIntakeExecutor() coordinator.IntakeExecutor {
	return stubDeskIntakeExec{fn: func(_ context.Context, prof coordinator.RunnerProfile, prompt string) (string, error) {
		if err := coordinator.ValidateZeroToolProfile(prof); err != nil {
			return "", err
		}
		if strings.Contains(prompt, "Reduce phase") {
			raw, _ := json.Marshal(coordinator.ReducePayload{
				SuggestedTaskKey: "VRN-390", Intent: "status_update", Summary: "Сводка восстановленного intake.",
				Claims: []coordinator.IntakeClaim{{Statement: "Восстановлено после рестарта", QuoteSpan: coordinator.QuoteSpan{Start: 0, End: 10}, Polarity: "asserts"}},
			})
			return string(raw), nil
		}
		raw, _ := json.Marshal(coordinator.ChunkExtract{
			ChunkIndex: 0, SuggestedTaskKey: "VRN-390", Intent: "status_update",
			Claims: []coordinator.IntakeClaim{{Statement: "Факт из чанка 0", QuoteSpan: coordinator.QuoteSpan{Start: 0, End: 10}, Polarity: "asserts"}},
		})
		return string(raw), nil
	}}
}

func TestCoordinatorRestartAutoResumeOrphanLimitsAndRefresh(t *testing.T) {
	dataDir, repoDir, cfgDir, _ := initRecoveryTestEnv(t)
	ctx := t.Context()
	const host = "127.0.0.1:8791"

	app1 := reopenRecoveryApp(t, dataDir, repoDir, cfgDir)
	f1 := &coordTestFixture{app: app1, handler: app1.Handler(host), host: host, cfgDir: cfgDir}
	app1.coordination().StopCoordinator()
	idA := f1.createApprovedTask(t, "P0 · orphan running task", []string{"pkg/a.go"})
	idB := f1.createApprovedTask(t, "P1 · queued second resume", []string{"pkg/b.go"})
	idC := f1.createApprovedTask(t, "P2 · deleted worktree task", []string{"pkg/c.go"})
	idD := f1.createApprovedTask(t, "P3 · missing session task", []string{"pkg/d.go"})
	keyA, keyB := lookupRecoveryTaskKey(t, ctx, app1, idA), lookupRecoveryTaskKey(t, ctx, app1, idB)
	keyC, keyD := lookupRecoveryTaskKey(t, ctx, app1, idC), lookupRecoveryTaskKey(t, ctx, app1, idD)

	wtA, branchA, headA := mustCreateTestWorktree(t, app1, keyA)
	wtB, wtD, missingWT := newTempDeskDir(t, "wt-b-"), newTempDeskDir(t, "wt-d-"), filepath.Join(t.TempDir(), "does-not-exist")
	runRes, err := app1.change(ctx, Command{
		Action: "start", Rev: f1.currentRev(t), Task: idA, Part: "R1",
		Holder: "agy-" + strings.ToLower(keyA) + "-r1", Root: wtA, Branch: branchA, SHA: headA,
	})
	if err != nil {
		t.Fatalf("start work_run A: %v", err)
	}

	q1 := dbgen.New(app1.db)
	_ = q1.CoordinatorEnsureSettings(ctx)
	if _, err := q1.CoordinatorUpdateSettings(ctx, dbgen.CoordinatorUpdateSettingsParams{
		Mode: coordinator.ModeArmed, MaxParallel: 1, WaveBudget: 4, DefaultProfile: "agy",
	}); err != nil {
		t.Fatalf("update settings: %v", err)
	}
	origA := seedInterruptedDispatch(t, ctx, q1, idA, keyA, "P0 · orphan running task", 0, wtA, branchA, "sess-a", true, runRes.Run)
	_ = seedInterruptedDispatch(t, ctx, q1, idB, keyB, "P1 · queued second resume", 1, wtB, "coord/b", "sess-b", false, 0)
	_ = seedInterruptedDispatch(t, ctx, q1, idC, keyC, "P2 · deleted worktree task", 2, missingWT, "coord/c", "sess-c", false, 0)
	_ = seedInterruptedDispatch(t, ctx, q1, idD, keyD, "P3 · missing session task", 3, wtD, "coord/d", "", false, 0)
	app1.Close()

	app2 := reopenRecoveryApp(t, dataDir, repoDir, cfgDir)
	defer app2.Close()
	recSup := &recordingResumeSupervisor{}
	app2.coordination().SetCoordinatorSupervisor(recSup)
	allowRecoveryProfiles(app2, "agy")
	_ = app2.Handler(host)

	q2 := dbgen.New(app2.db)
	reconciledA, err := q2.CoordinatorGetDispatchByID(ctx, origA.ID)
	if err != nil || reconciledA.Status != coordinator.DispatchStopped || !reconciledA.InterruptedByRestart {
		t.Fatalf("expected origA reconciled stopped+interrupted, got %+v err=%v", reconciledA, err)
	}
	if started, resumed := recSup.counts(); started != 0 || resumed != 1 {
		t.Fatalf("expected started=0 resumed=1 under max_parallel=1, got %d/%d", started, resumed)
	}
	list := recSup.resumedList()
	if list[0].TaskKey != keyA || list[0].ProviderSessionID != "sess-a" || list[0].WorktreePath != wtA {
		t.Fatalf("expected P0 task A auto-resumed, got %+v", list[0])
	}
	if resumedBy, err := crashdb.New(app2.db).CrashGetDispatchResumedBy(ctx, origA.ID); err != nil || resumedBy == nil || *resumedBy != list[0].ID {
		t.Fatalf("expected origA.resumed_by_dispatch_id=%d, got %v err=%v", list[0].ID, resumedBy, err)
	}

	// Complete A and close task A so B becomes next in MWIS: Refresh must auto-resume B via ResumeDispatch (not StartDispatch).
	if _, err := q2.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
		ID: list[0].ID, Status: coordinator.DispatchCompleted,
	}); err != nil {
		t.Fatalf("finish A: %v", err)
	}
	rev2, _ := q2.GetDeskRev(ctx)
	if _, err := app2.change(ctx, Command{Action: "close_task", Rev: rev2, Task: idA, Reason: "done"}); err != nil {
		t.Fatalf("close task A: %v", err)
	}
	if _, err := app2.coordination().RefreshCoordinator(ctx, "manual", 0); err != nil {
		t.Fatalf("RefreshCoordinator: %v", err)
	}
	list = recSup.resumedList()
	if len(list) != 2 || list[1].TaskKey != keyB || list[1].ProviderSessionID != "sess-b" || list[1].WorktreePath != wtB {
		t.Fatalf("expected B resumed via ResumeDispatch on next slot, got %+v", list)
	}
	if startedAfter, _ := recSup.counts(); startedAfter != 0 {
		t.Fatalf("expected B to use ResumeDispatch instead of StartDispatch, got started=%d", startedAfter)
	}
}

func TestCoordinatorRestartAutoResumeGuardsBreakerTaintAndBudget(t *testing.T) {
	cases := []struct {
		name            string
		mode            string
		pausedByBreaker bool
		waveBudget      int32
		waveUsed        int32
		taintActive     bool
		taintEndedPart  bool
		wantResumed     int
	}{
		{name: "SuggestMode", mode: coordinator.ModeSuggest, waveBudget: 6},
		{name: "PausedByBreaker", mode: coordinator.ModeArmed, pausedByBreaker: true, waveBudget: 6},
		{name: "WaveBudgetExhaustedStillAutoResumes", mode: coordinator.ModeArmed, waveBudget: 1, waveUsed: 1, wantResumed: 1},
		{name: "ActiveTaintBlocks", mode: coordinator.ModeArmed, waveBudget: 6, taintActive: true},
		{name: "StickyEndedPartTaintBlocks", mode: coordinator.ModeArmed, waveBudget: 6, taintEndedPart: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dataDir, repoDir, cfgDir, _ := initRecoveryTestEnv(t)
			ctx := t.Context()
			const host = "127.0.0.1:8791"

			app1 := reopenRecoveryApp(t, dataDir, repoDir, cfgDir)
			f1 := &coordTestFixture{app: app1, handler: app1.Handler(host), host: host, cfgDir: cfgDir}
			// Keep background refreshes from superseding the interrupted dispatch.
			app1.coordination().StopCoordinator()
			idA := f1.createApprovedTask(t, "P1 · guarded task A", []string{"pkg/a.go"})
			keyA := lookupRecoveryTaskKey(t, ctx, app1, idA)
			wtA, branchA, headA := mustCreateTestWorktree(t, app1, keyA)
			q1 := dbgen.New(app1.db)
			_ = q1.CoordinatorEnsureSettings(ctx)
			_ = seedInterruptedDispatch(t, ctx, q1, idA, keyA, "P1 · guarded task A", 1, wtA, branchA, "sess-guard", false, 0)

			if tc.taintActive {
				idOther := f1.createApprovedTask(t, "P2 · tainted active task", []string{"pkg/b.go"})
				wtO, branchO, headO := mustCreateTestWorktree(t, app1, lookupRecoveryTaskKey(t, ctx, app1, idOther))
				runRes, err := app1.change(ctx, Command{
					Action: "start", Rev: f1.currentRev(t), Task: idOther, Part: "R1",
					Holder: "agent-taint", Root: wtO, Branch: branchO, SHA: headO,
				})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := q1.TaintMarkRun(ctx, dbgen.TaintMarkRunParams{ID: runRes.Run, TaskID: idOther, TaintSource: "untrusted_external"}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.taintEndedPart {
				runRes, err := app1.change(ctx, Command{
					Action: "start", Rev: f1.currentRev(t), Task: idA, Part: "R1",
					Holder: "agent-taint-a", Root: wtA, Branch: branchA, SHA: headA,
				})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := q1.TaintMarkRun(ctx, dbgen.TaintMarkRunParams{ID: runRes.Run, TaskID: idA, TaintSource: "untrusted_external"}); err != nil {
					t.Fatal(err)
				}
				runners(app1).StopRunnerWorkRunBestEffort(idA, runRes.Run, "agent-taint-a")
			}

			if _, err := q1.CoordinatorUpdateSettings(ctx, dbgen.CoordinatorUpdateSettingsParams{
				Mode: tc.mode, MaxParallel: 2, WaveBudget: tc.waveBudget,
				DefaultProfile: "agy", PausedByBreaker: tc.pausedByBreaker,
			}); err != nil {
				t.Fatal(err)
			}
			for range tc.waveUsed {
				if _, err := q1.CoordinatorIncrementWaveUsed(ctx); err != nil {
					t.Fatal(err)
				}
			}
			app1.Close()

			app2 := reopenRecoveryApp(t, dataDir, repoDir, cfgDir)
			defer app2.Close()
			recSup := &recordingResumeSupervisor{}
			app2.coordination().SetCoordinatorSupervisor(recSup)
			allowRecoveryProfiles(app2, "agy")
			_ = app2.Handler(host)

			if started, resumed := recSup.counts(); started != 0 || resumed != tc.wantResumed {
				t.Fatalf("%s: expected started=0 resumed=%d, got %d/%d", tc.name, tc.wantResumed, started, resumed)
			}
			if tc.wantResumed > 0 {
				if st, err := dbgen.New(app2.db).CoordinatorGetSettings(ctx); err != nil || st.WaveUsed != tc.waveUsed {
					t.Fatalf("%s: auto-resume must not double-increment wave_used: got=%d want=%d err=%v", tc.name, st.WaveUsed, tc.waveUsed, err)
				}
			}
		})
	}
}

func TestCoordinatorRestartReconcilesChiefTurnsAndDrainsIntakeJobs(t *testing.T) {
	dataDir, repoDir, cfgDir, _ := initRecoveryTestEnv(t)
	ctx := t.Context()
	const host = "127.0.0.1:8791"

	app1 := reopenRecoveryApp(t, dataDir, repoDir, cfgDir)
	q1 := dbgen.New(app1.db)
	_ = q1.CoordinatorEnsureSettings(ctx)
	sess, err := q1.CoordinatorChiefCreateSession(ctx, dbgen.CoordinatorChiefCreateSessionParams{
		ProjectKey: app1.project, ProfileID: "claude", CliSessionID: "chief-cli-session-77",
	})
	if err != nil {
		t.Fatalf("create chief session: %v", err)
	}
	mailTurn, err := q1.CoordinatorChiefInsertTurn(ctx, dbgen.CoordinatorChiefInsertTurnParams{
		SessionID: sess.ID, TriggerBatchID: "batch-mail-1", TriggerKinds: []byte(`["mail"]`),
		TriggerRev: 1, InputDigest: "digest-mail-1", PacketBytes: 128,
	})
	if err != nil {
		t.Fatal(err)
	}
	opTurn, err := q1.CoordinatorChiefInsertTurn(ctx, dbgen.CoordinatorChiefInsertTurnParams{
		SessionID: sess.ID, TriggerBatchID: "wake-op-1", TriggerKinds: []byte(`["operator_message"]`),
		TriggerRev: 2, InputDigest: "digest-op-1", PacketBytes: 256,
	})
	if err != nil {
		t.Fatal(err)
	}

	jobMap, err := app1.coordination().EnqueueCoordinatorIntake(ctx, coordination.CoordinatorIntakeEnqueueRequest{SourceKind: "eml", SourceRef: "eml:orphan-map", Body: "Внешнее письмо в фазе mapping."})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = q1.CoordinatorIntakeUpdateProgress(ctx, dbgen.CoordinatorIntakeUpdateProgressParams{ID: jobMap.ID, Status: coordinator.IntakeStatusMapping, ChunkCount: 1})
	jobReduce, err := app1.coordination().EnqueueCoordinatorIntake(ctx, coordination.CoordinatorIntakeEnqueueRequest{SourceKind: "jira", SourceRef: "jira:orphan-reduce", Body: "Задача Jira в фазе reducing."})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = q1.CoordinatorIntakeUpdateProgress(ctx, dbgen.CoordinatorIntakeUpdateProgressParams{ID: jobReduce.ID, Status: coordinator.IntakeStatusReducing, ChunkCount: 2})
	jobQueued, err := app1.coordination().EnqueueCoordinatorIntake(ctx, coordination.CoordinatorIntakeEnqueueRequest{SourceKind: "derived", SourceRef: "derived:queued-1", Body: "Отложенный материал в очереди."})
	if err != nil {
		t.Fatal(err)
	}
	app1.Close()

	app2 := reopenRecoveryApp(t, dataDir, repoDir, cfgDir)
	defer app2.Close()
	allowRecoveryProfiles(app2, "claude", "codex", "agy")
	chiefExec := &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{
			SessionID: req.ResumeSessionID,
			Output:    chiefVrnActionsOutput("Восстановленный ход Шефа выполнен", true, nil),
		}, nil
	}}
	app2.coordination().SetCoordinatorChiefExecutor(chiefExec)
	app2.coordination().SetCoordinatorIntakeExecutor(stubRecoveryIntakeExecutor())
	_ = app2.Handler(host)

	q2 := dbgen.New(app2.db)
	for _, tid := range []int64{mailTurn.ID, opTurn.ID} {
		got, err := q2.CoordinatorChiefGetTurnByID(ctx, tid)
		if err != nil || got.Status != coordinator.TurnStatusCancelled || !strings.Contains(got.ErrorMessage, "interrupted_by_restart") || got.EndedAt == nil {
			t.Fatalf("expected turn %d cancelled with interrupted_by_restart, got %+v err=%v", tid, got, err)
		}
	}

	var wakeReq coordinator.ChiefExecRequest
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		if reqs := chiefExec.snapshotReqs(); len(reqs) > 0 {
			wakeReq = reqs[0]
			break
		}
	}
	if wakeReq.ResumeSessionID != "chief-cli-session-77" {
		t.Fatalf("expected recovery WakeChief in same cli_session_id, got %+v", wakeReq)
	}
	var completedTurn bool
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		if latest, err := q2.CoordinatorChiefGetLatestCompletedTurn(ctx, app2.project); err == nil && latest.SessionID == sess.ID {
			completedTurn = true
			break
		}
	}
	if !completedTurn {
		t.Fatalf("expected recovery WakeChief turn completed on session %d", sess.ID)
	}

	for _, jobID := range []int64{jobMap.ID, jobReduce.ID, jobQueued.ID} {
		var status string
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
			if row, err := q2.CoordinatorIntakeGetJobByID(ctx, jobID); err == nil {
				if status = row.Status; status == coordinator.IntakeStatusCompleted {
					break
				}
			}
		}
		if status != coordinator.IntakeStatusCompleted {
			t.Fatalf("expected intake job %d drained to completed, got %q", jobID, status)
		}
	}
}

func TestCoordinatorRestartNonOperatorTurnCancelledWithoutWake(t *testing.T) {
	dataDir, repoDir, cfgDir, _ := initRecoveryTestEnv(t)
	ctx := t.Context()
	const host = "127.0.0.1:8791"

	app1 := reopenRecoveryApp(t, dataDir, repoDir, cfgDir)
	q1 := dbgen.New(app1.db)
	_ = q1.CoordinatorEnsureSettings(ctx)
	sess, err := q1.CoordinatorChiefCreateSession(ctx, dbgen.CoordinatorChiefCreateSessionParams{
		ProjectKey: app1.project, ProfileID: "claude", CliSessionID: "chief-non-op-sess",
	})
	if err != nil {
		t.Fatal(err)
	}
	bgTurn, err := q1.CoordinatorChiefInsertTurn(ctx, dbgen.CoordinatorChiefInsertTurnParams{
		SessionID: sess.ID, TriggerBatchID: "batch-bg-1", TriggerKinds: []byte(`["decision","git"]`),
		TriggerRev: 5, InputDigest: "digest-bg-1", PacketBytes: 96,
	})
	if err != nil {
		t.Fatal(err)
	}
	app1.Close()

	app2 := reopenRecoveryApp(t, dataDir, repoDir, cfgDir)
	defer app2.Close()
	chiefExec := &stubChiefExecutor{fn: func(context.Context, coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{Output: chiefVrnActionsOutput("unexpected", true, nil)}, nil
	}}
	app2.coordination().SetCoordinatorChiefExecutor(chiefExec)
	_ = app2.Handler(host)
	got, err := dbgen.New(app2.db).CoordinatorChiefGetTurnByID(ctx, bgTurn.ID)
	if err != nil || got.Status != coordinator.TurnStatusCancelled || !strings.Contains(got.ErrorMessage, "interrupted_by_restart") || got.EndedAt == nil {
		t.Fatalf("expected non-operator turn cancelled with interrupted_by_restart, got %+v err=%v", got, err)
	}
	time.Sleep(150 * time.Millisecond)
	if reqs := chiefExec.snapshotReqs(); len(reqs) != 0 {
		t.Fatalf("expected no auto-wake for non-operator turn, got %d requests", len(reqs))
	}
}
