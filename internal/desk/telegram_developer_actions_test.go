package desk

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/plugindesk"
	"vernier/pkg/pluginapi"
)

type stubDevRetrySupervisor struct {
	mu      sync.Mutex
	q       *dbgen.Queries
	started []coordination.CoordinatorDispatch
}

func (s *stubDevRetrySupervisor) StartDispatch(ctx context.Context, d coordination.CoordinatorDispatch, _ coordinator.RunnerProfile) error {
	s.mu.Lock()
	s.started = append(s.started, d)
	q := s.q
	s.mu.Unlock()
	if q != nil {
		_, err := q.CoordinatorMarkDispatchRunning(ctx, dbgen.CoordinatorMarkDispatchRunningParams{
			ID: d.ID, Branch: "coord/dev-retry-" + strconv.FormatInt(d.ID, 10), Pid: 55, Pgid: 55,
		})
		return err
	}
	return nil
}

func (s *stubDevRetrySupervisor) StopDispatch(context.Context, int64) error { return nil }
func (s *stubDevRetrySupervisor) ReadLogTail(int64, int) (string, error)    { return "", nil }
func (s *stubDevRetrySupervisor) startedCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.started)
}

func createOpenDeveloperRetryTask(t *testing.T, a *App, q *dbgen.Queries, title string) (string, string) {
	t.Helper()
	ctx := t.Context()
	opCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: RoleOperator, ID: "operator:local"})
	agentCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: RoleAgent, ID: "agent:token"})
	curRev, err := q.GetDeskRev(ctx)
	if err != nil {
		t.Fatalf("GetDeskRev: %v", err)
	}
	created, err := applyChange(a, opCtx, Command{Action: "create", Rev: curRev, Title: title, Repo: a.project, Branch: "main"})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	planRes, err := applyChange(a, agentCtx, Command{
		Action: "plan", Task: created.Task, Rev: created.Rev,
		Rows: []Criteria{{Text: title + " part", Paths: []string{"README.md"}}},
	})
	if err != nil {
		t.Fatalf("plan task: %v", err)
	}
	if _, err := applyChange(a, opCtx, Command{Action: "approve", ID: planRes.Request, Rev: planRes.Rev}); err != nil {
		t.Fatalf("approve plan: %v", err)
	}
	snap, err := a.coordination().CoordinatorEngine().LoadScheduleSnapshot(ctx)
	if err != nil || len(snap.Tasks) == 0 {
		t.Fatalf("LoadScheduleSnapshot: tasks=%d err=%v", len(snap.Tasks), err)
	}
	return created.Task, snap.Tasks[0].Key()
}

func syntheticDeveloperSecret() string {
	return "ghp_" + "1234567890abcdef1234567890abcdef1234"
}

func seedDeveloperConsoleFixture(t *testing.T) (plugindesk.DeskChatFacade, int64, int64, string) {
	t.Helper()
	ctx := t.Context()
	repoDir := filepath.Join(t.TempDir(), "vernier-dev-console")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = initTempGitRepo(t, repoDir)
	for i := 1; i <= 5; i++ {
		f := filepath.Join(repoDir, "file"+strconv.Itoa(i)+".txt")
		if err := os.WriteFile(f, []byte("v"+strconv.Itoa(i)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGitInDirForTest(t, repoDir, "add", ".")
		runGitInDirForTest(t, repoDir, "commit", "-m", "commit #"+strconv.Itoa(i))
	}
	if err := os.WriteFile(filepath.Join(repoDir, "untracked.tmp"), []byte("dirty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := openSharedProjectApp(t, filepath.Join(t.TempDir(), "data"), repoDir, "main")
	facade := newAppChatSurfaceFacade(a)
	if facade == nil {
		t.Fatal("newAppChatSurfaceFacade returned nil")
	}
	q := dbgen.New(a.db)
	_ = q.CoordinatorEnsureSettings(ctx)
	if _, err := q.CoordinatorUpdateSettings(ctx, dbgen.CoordinatorUpdateSettingsParams{
		Mode: coordinator.ModeArmed, MaxParallel: 3, WaveBudget: 12, DefaultProfile: "codex",
	}); err != nil {
		t.Fatalf("CoordinatorUpdateSettings: %v", err)
	}
	_, _ = q.CoordinatorIncrementWaveUsed(ctx)
	_, _ = q.CoordinatorIncrementWaveUsed(ctx)

	logPath := filepath.Join(t.TempDir(), "dispatch-failed.log")
	secret := syntheticDeveloperSecret()
	if err := os.WriteFile(logPath, []byte("[out] starting tests\n[err] leaked_token="+secret+"\n[out] FAIL pkg/foo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	failedRow, err := q.CoordinatorInsertQueuedRetry(ctx, dbgen.CoordinatorInsertQueuedRetryParams{
		TaskKey: "VRN-1348", TaskTitle: "Dev console", PartKey: "R2", PlanVersion: 3,
		Repo: a.project, Priority: 1, ProfileID: "codex", Holder: "coord:codex:VRN-1348:R2",
		BaseRef: "main", TriggerEvent: "test", Paths: []byte(`["internal/desk/chat_surface_helpers.go"]`),
	})
	if err != nil {
		t.Fatalf("seed failed dispatch: %v", err)
	}
	if _, err := q.CoordinatorMarkDispatchRunning(ctx, dbgen.CoordinatorMarkDispatchRunningParams{
		ID: failedRow.ID, Branch: "feat/vrn-1348-r2", Pid: 123, Pgid: 123, LogPath: logPath,
	}); err != nil {
		t.Fatalf("mark running: %v", err)
	}
	if _, err := q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
		ID: failedRow.ID, Status: coordinator.DispatchFailed, ErrorMessage: "test failure",
	}); err != nil {
		t.Fatalf("finish failed: %v", err)
	}
	queuedRow, err := q.CoordinatorInsertQueuedRetry(ctx, dbgen.CoordinatorInsertQueuedRetryParams{
		TaskKey: "VRN-1349", TaskTitle: "Next task", PartKey: "R1", PlanVersion: 1,
		Repo: a.project, Priority: 2, ProfileID: "codex", Holder: "coord:codex:VRN-1349:R1",
		BaseRef: "main", TriggerEvent: "test", Paths: []byte(`["README.md"]`),
	})
	if err != nil {
		t.Fatalf("seed queued dispatch: %v", err)
	}
	return facade, failedRow.ID, queuedRow.ID, secret
}

func TestTelegramDeveloperActionsFleetLogsDoctorGit(t *testing.T) {
	requireDeskPostgres(t)
	ctx := t.Context()
	facade, failedID, queuedID, secret := seedDeveloperConsoleFixture(t)

	// 1. Fleet
	fleet, err := facade.RunDeveloperCommand(ctx, "fleet", "", pluginapi.NotifyRedactionSummary)
	if err != nil {
		t.Fatalf("RunDeveloperCommand(fleet): %v", err)
	}
	if !strings.Contains(fleet.Text, fmt.Sprintf("#%d", failedID)) {
		t.Fatalf("fleet output missing failed dispatch #%d: %s", failedID, fleet.Text)
	}
	if queuedID <= 0 || !strings.Contains(fleet.Text, "Очередь: **1**") {
		t.Fatalf("fleet output missing queued count (queuedID=%d): %s", queuedID, fleet.Text)
	}
	for _, want := range []string{"`armed`", "**0/3**", "**2/12**", fmt.Sprintf("#%d VRN-1348 R2", failedID)} {
		if !strings.Contains(fleet.Text, want) {
			t.Fatalf("fleet output missing %q: %s", want, fleet.Text)
		}
	}

	// 2. Logs (by ID, by task key) — MUST redact secret line while keeping normal lines.
	for _, target := range []string{strconv.FormatInt(failedID, 10), "VRN-1348"} {
		logs, err := facade.RunDeveloperCommand(ctx, "logs", target, pluginapi.NotifyRedactionSummary)
		if err != nil {
			t.Fatalf("RunDeveloperCommand(logs, %q): %v", target, err)
		}
		if !strings.Contains(logs.Text, fmt.Sprintf("#%d", failedID)) {
			t.Fatalf("logs(%q) missing dispatch id #%d: %s", target, failedID, logs.Text)
		}
		if strings.Contains(logs.Text, secret) {
			t.Fatalf("logs(%q) leaked secret! text=%q", target, logs.Text)
		}
		if !strings.Contains(logs.Text, "[REDACTED") || !strings.Contains(logs.Text, "FAIL pkg/foo") {
			t.Fatalf("logs(%q) unexpected text: %q", target, logs.Text)
		}
	}
	metaLogs, err := facade.RunDeveloperCommand(ctx, "logs", strconv.FormatInt(failedID, 10), pluginapi.NotifyRedactionMetadataOnly)
	if err != nil {
		t.Fatalf("RunDeveloperCommand(logs, metadata_only): %v", err)
	}
	if !strings.Contains(metaLogs.Text, "metadata_only") || strings.Contains(metaLogs.Text, "FAIL pkg/foo") {
		t.Fatalf("logs(metadata_only) = %+v", metaLogs)
	}

	// 3. Doctor
	doc, err := facade.RunDeveloperCommand(ctx, "doctor", "", pluginapi.NotifyRedactionSummary)
	if err != nil {
		t.Fatalf("RunDeveloperCommand(doctor): %v", err)
	}
	for _, want := range []string{"PostgreSQL: **OK**", "Координатор: `armed`", "MiB"} {
		if !strings.Contains(doc.Text, want) {
			t.Fatalf("doctor output missing %q: %s", want, doc.Text)
		}
	}

	// 4. Git
	gitRep, err := facade.RunDeveloperCommand(ctx, "git", "", pluginapi.NotifyRedactionSummary)
	if err != nil {
		t.Fatalf("RunDeveloperCommand(git): %v", err)
	}
	for _, want := range []string{"`main` → `main`", "dirty (1)", "commit #5"} {
		if !strings.Contains(gitRep.Text, want) {
			t.Fatalf("git output missing %q: %s", want, gitRep.Text)
		}
	}
}

func TestTelegramDeveloperActionsBreakerAndRetry(t *testing.T) {
	requireDeskPostgres(t)
	ctx := t.Context()

	repoDir := filepath.Join(t.TempDir(), "vernier-dev-breaker")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = initTempGitRepo(t, repoDir)
	a := openSharedProjectApp(t, filepath.Join(t.TempDir(), "data"), repoDir, "main")
	facade := newAppChatSurfaceFacade(a)
	if facade == nil {
		t.Fatal("newAppChatSurfaceFacade returned nil")
	}

	q := dbgen.New(a.db)
	_ = q.CoordinatorEnsureSettings(ctx)
	if _, err := q.CoordinatorSetPausedByBreaker(ctx, "2 consecutive runner failures"); err != nil {
		t.Fatalf("CoordinatorSetPausedByBreaker: %v", err)
	}

	// 1. Reset breaker unpauses coordinator and clears paused_by_breaker + pause_reason.
	bMsg, err := facade.RunDeveloperCommand(ctx, "breaker", "", pluginapi.NotifyRedactionSummary)
	if err != nil {
		t.Fatalf("RunDeveloperCommand(breaker): %v", err)
	}
	if !strings.Contains(bMsg.Text, "Breaker сброшен") || !strings.Contains(bMsg.Text, "`suggest`") {
		t.Fatalf("unexpected breaker reset message: %+v", bMsg)
	}
	stAfter, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		t.Fatalf("CoordinatorGetSettings: %v", err)
	}
	if stAfter.PausedByBreaker || stAfter.PauseReason != "" || stAfter.Mode != coordinator.ModeSuggest {
		t.Fatalf("breaker state not cleared in DB: %+v", stAfter)
	}

	// 2. Create a real open task (results_due, unfinished R1), seed one failed dispatch and one running dispatch.
	taskID, taskKey := createOpenDeveloperRetryTask(t, a, q, "Retry target")
	sup := &stubDevRetrySupervisor{q: q}
	a.coordination().SetCoordinatorSupervisor(sup)
	failedRow, err := q.CoordinatorInsertQueuedRetry(ctx, dbgen.CoordinatorInsertQueuedRetryParams{
		TaskID: &taskID, TaskKey: taskKey, TaskTitle: "Retry target", PartKey: "R1", PlanVersion: 1,
		Repo: a.project, Priority: 1, ProfileID: "codex", Holder: "coord:codex:" + taskKey + ":R1",
		BaseRef: "main", TriggerEvent: "test", Paths: []byte(`["README.md"]`),
	})
	if err != nil {
		t.Fatalf("seed failed dispatch: %v", err)
	}
	if _, err := q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
		ID: failedRow.ID, Status: coordinator.DispatchFailed, ErrorMessage: "boom",
	}); err != nil {
		t.Fatalf("finish failed: %v", err)
	}
	runningRow, err := q.CoordinatorInsertQueuedRetry(ctx, dbgen.CoordinatorInsertQueuedRetryParams{
		TaskKey: "VRN-1350", TaskTitle: "Active target", PartKey: "R1", PlanVersion: 1,
		Repo: a.project, Priority: 1, ProfileID: "codex", Holder: "coord:codex:VRN-1350:R1",
		BaseRef: "main", TriggerEvent: "test", Paths: []byte(`["README.md"]`),
	})
	if err != nil {
		t.Fatalf("seed running dispatch: %v", err)
	}
	if _, err := q.CoordinatorMarkDispatchRunning(ctx, dbgen.CoordinatorMarkDispatchRunningParams{
		ID: runningRow.ID, Branch: "feat/running", Pid: 99, Pgid: 99,
	}); err != nil {
		t.Fatalf("mark running: %v", err)
	}

	// Retrying a running dispatch by ID MUST NOT re-queue it.
	runRetry, err := facade.RunDeveloperCommand(ctx, "retry", strconv.FormatInt(runningRow.ID, 10), pluginapi.NotifyRedactionSummary)
	if err != nil || !strings.Contains(runRetry.Text, "Нет failed/stalled запусков") {
		t.Fatalf("retry(running) = (%+v, %v), want no-op message", runRetry, err)
	}

	// Retrying failed dispatch by ID MUST launch a new dispatch via supervisor (no zombie queued row).
	rMsg, err := facade.RunDeveloperCommand(ctx, "retry", strconv.FormatInt(failedRow.ID, 10), pluginapi.NotifyRedactionSummary)
	if err != nil || !strings.Contains(rMsg.Text, "**1**") {
		t.Fatalf("RunDeveloperCommand(retry, failed) = (%+v, %v)", rMsg, err)
	}
	if sup.startedCount() != 1 {
		t.Fatalf("supervisor started count = %d, want 1", sup.startedCount())
	}
	rows, err := q.CoordinatorListDispatches(ctx, 10)
	if err != nil {
		t.Fatalf("CoordinatorListDispatches: %v", err)
	}
	foundNew := false
	for _, r := range rows {
		if r.ID != failedRow.ID && r.TaskKey == taskKey && r.TriggerEvent == "retry" && r.Status == coordinator.DispatchRunning {
			foundNew = true
			break
		}
	}
	if !foundNew {
		t.Fatalf("expected new running retry dispatch for %s with trigger_event=retry, got rows=%+v", taskKey, rows)
	}
}

func TestTelegramDeveloperActionsWorktreeAuditAndSafePrune(t *testing.T) {
	requireDeskPostgres(t)
	ctx := t.Context()

	prevStale := developerWorktreeStaleAfter
	developerWorktreeStaleAfter = 0
	t.Cleanup(func() { developerWorktreeStaleAfter = prevStale })

	repoDir := filepath.Join(t.TempDir(), "vernier-dev-prune")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = initTempGitRepo(t, repoDir)
	a := openSharedProjectApp(t, filepath.Join(t.TempDir(), "data"), repoDir, "main")
	facade := newAppChatSurfaceFacade(a)
	if facade == nil {
		t.Fatal("newAppChatSurfaceFacade returned nil")
	}

	// Create two linked worktrees on merged HEAD:
	// 1) activeWT — protected by an active work_run in DB (MUST NEVER be pruned!)
	// 2) staleWT — unused merged worktree (MUST appear in SafeToPrune and be pruned on confirm!)
	wtRoot := filepath.Join(repoDir, ".worktrees")
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	activeWT := filepath.Join(wtRoot, "active-run-wt")
	staleWT := filepath.Join(wtRoot, "stale-unused-wt")
	runGitInDirForTest(t, repoDir, "worktree", "add", "-b", "work/active-run", activeWT, "main")
	runGitInDirForTest(t, repoDir, "worktree", "add", "-b", "work/stale-unused", staleWT, "main")
	activeWT = canonicalPathForTest(t, activeWT)
	staleWT = canonicalPathForTest(t, staleWT)
	oldTime := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(staleWT, oldTime, oldTime)

	// Register an active work_run bound to activeWT.
	opCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: RoleOperator, ID: "operator:local"})
	agentCtx := deskkit.WithPrincipal(ctx, deskkit.Principal{Role: RoleAgent, ID: "agent:token"})
	curRev, err := dbgen.New(a.db).GetDeskRev(ctx)
	if err != nil {
		t.Fatalf("GetDeskRev: %v", err)
	}
	created, err := applyChange(a, opCtx, Command{Action: "create", Rev: curRev, Title: "Active run protection", Repo: a.project, Branch: "main"})
	if err != nil {
		t.Fatalf("new task: %v", err)
	}
	planRes, err := applyChange(a, agentCtx, Command{
		Action: "plan", Task: created.Task, Rev: created.Rev,
		Rows: []Criteria{{Text: "Protect active worktree", Paths: []string{"README.md"}}},
	})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	appPlan, err := applyChange(a, opCtx, Command{Action: "approve", ID: planRes.Request, Rev: planRes.Rev})
	if err != nil {
		t.Fatalf("approve plan: %v", err)
	}
	headSHA := runGitInDirForTest(t, activeWT, "rev-parse", "HEAD")
	if _, err := applyChange(a, agentCtx, Command{
		Action: "start", Task: created.Task, Part: "R1", Rev: appPlan.Rev,
		Holder: "agent", Root: activeWT, Branch: "work/active-run", SHA: headSHA,
	}); err != nil {
		t.Fatalf("start active run: %v", err)
	}

	// 1. Audit must list ONLY 1 safe-to-prune worktree and include confirm buttons.
	auditMsg, err := facade.RunDeveloperCommand(ctx, "prune", "", pluginapi.NotifyRedactionSummary)
	if err != nil {
		t.Fatalf("RunDeveloperCommand(prune): %v", err)
	}
	if !strings.Contains(auditMsg.Text, "Готовы к очистке: **1**") {
		t.Fatalf("unexpected prune audit text: %+v", auditMsg)
	}
	if len(auditMsg.Buttons) == 0 {
		t.Fatalf("expected confirm buttons in prune audit message: %+v", auditMsg)
	}

	// 2. Confirmed prune removes ONLY staleWT; activeWT MUST remain intact on disk!
	pruneMsg, err := facade.RunDeveloperCommand(ctx, "prune:confirm", "", pluginapi.NotifyRedactionSummary)
	if err != nil {
		t.Fatalf("RunDeveloperCommand(prune:confirm): %v", err)
	}
	if !strings.Contains(pruneMsg.Text, "удалено **1**, ошибок **0**") {
		t.Fatalf("unexpected prune confirm message: %+v", pruneMsg)
	}
	if _, err := os.Stat(staleWT); !os.IsNotExist(err) {
		t.Fatalf("expected staleWT to be removed, stat err = %v", err)
	}
	if _, err := os.Stat(activeWT); err != nil {
		t.Fatalf("active run worktree MUST NOT be removed! stat err = %v", err)
	}
}
