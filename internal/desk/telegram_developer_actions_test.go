package desk

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/plugindesk"
)

func syntheticDeveloperSecret() string {
	return "ghp_" + "1234567890abcdef1234567890abcdef1234"
}

func seedDeveloperConsoleFixture(t *testing.T) (plugindesk.TelegramDeveloperActions, int64, int64, string) {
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
	devActs, ok := newAppTelegramActions(a).(plugindesk.TelegramDeveloperActions)
	if !ok {
		t.Fatal("newAppTelegramActions does not implement plugindesk.TelegramDeveloperActions")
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
		BaseRef: "main", TriggerEvent: "test", Paths: []byte(`["internal/desk/telegram_developer_actions.go"]`),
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
	return devActs, failedRow.ID, queuedRow.ID, secret
}

func TestTelegramDeveloperActionsFleetLogsDoctorGit(t *testing.T) {
	requireDeskPostgres(t)
	ctx := t.Context()
	devActs, failedID, queuedID, secret := seedDeveloperConsoleFixture(t)

	// 1. Fleet
	fleet, err := devActs.GetDeveloperFleet(ctx)
	if err != nil {
		t.Fatalf("GetDeveloperFleet: %v", err)
	}
	if fleet.Mode != coordinator.ModeArmed || fleet.MaxParallel != 3 || fleet.WaveUsed != 2 || fleet.WaveBudget != 12 {
		t.Fatalf("unexpected fleet header: %+v", fleet)
	}
	if fleet.QueuedCount != 1 || len(fleet.Queued) != 1 || fleet.Queued[0].ID != queuedID {
		t.Fatalf("unexpected fleet queued: %+v", fleet.Queued)
	}
	if len(fleet.RecentFailed) != 1 || fleet.RecentFailed[0].ID != failedID {
		t.Fatalf("unexpected fleet failed: %+v", fleet.RecentFailed)
	}

	// 2. Logs (by ID, by task key, and default) — MUST redact secret line while keeping normal lines.
	for _, target := range []string{strconv.FormatInt(failedID, 10), "VRN-1348", ""} {
		logs, err := devActs.GetDeveloperLogs(ctx, target, 20)
		if err != nil {
			t.Fatalf("GetDeveloperLogs(%q): %v", target, err)
		}
		if logs.DispatchID != failedID {
			t.Fatalf("GetDeveloperLogs(%q) dispatch_id = %d, want %d", target, logs.DispatchID, failedID)
		}
		if strings.Contains(logs.Lines, secret) {
			t.Fatalf("GetDeveloperLogs(%q) leaked secret! lines=%q", target, logs.Lines)
		}
		if !strings.Contains(logs.Lines, "[REDACTED") || !strings.Contains(logs.Lines, "FAIL pkg/foo") {
			t.Fatalf("GetDeveloperLogs(%q) unexpected lines: %q", target, logs.Lines)
		}
	}

	// 3. Doctor
	doc, err := devActs.GetDeveloperDoctor(ctx)
	if err != nil {
		t.Fatalf("GetDeveloperDoctor: %v", err)
	}
	if !doc.DeskHealthy || !doc.PostgresOK || doc.DiskFreeMB <= 0 || doc.DiskFreePct <= 0 || doc.CoordinatorMode != coordinator.ModeArmed {
		t.Fatalf("unexpected doctor report: %+v", doc)
	}

	// 4. Git
	gitRep, err := devActs.GetDeveloperGit(ctx)
	if err != nil {
		t.Fatalf("GetDeveloperGit: %v", err)
	}
	if gitRep.ActiveBranch != "main" || gitRep.TargetBranch != "main" || gitRep.Clean || gitRep.DirtyFiles != 1 {
		t.Fatalf("unexpected git report: %+v", gitRep)
	}
	if len(gitRep.Commits) != 5 || gitRep.Commits[0].Subject != "commit #5" {
		t.Fatalf("unexpected git commits: %+v", gitRep.Commits)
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
	devActs := newAppTelegramActions(a).(plugindesk.TelegramDeveloperActions)

	q := dbgen.New(a.db)
	_ = q.CoordinatorEnsureSettings(ctx)
	if _, err := q.CoordinatorSetPausedByBreaker(ctx, "2 consecutive runner failures"); err != nil {
		t.Fatalf("CoordinatorSetPausedByBreaker: %v", err)
	}

	// 1. Reset breaker unpauses coordinator and clears paused_by_breaker + pause_reason.
	bRep, err := devActs.ResetCoordinatorBreaker(ctx)
	if err != nil {
		t.Fatalf("ResetCoordinatorBreaker: %v", err)
	}
	if !bRep.WasPaused || bRep.Mode != coordinator.ModeSuggest || !strings.Contains(bRep.PreviousReason, "runner failures") {
		t.Fatalf("unexpected breaker reset report: %+v", bRep)
	}
	stAfter, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		t.Fatalf("CoordinatorGetSettings: %v", err)
	}
	if stAfter.PausedByBreaker || stAfter.PauseReason != "" || stAfter.Mode != coordinator.ModeSuggest {
		t.Fatalf("breaker state not cleared in DB: %+v", stAfter)
	}

	// 2. Seed one failed dispatch and one running dispatch.
	failedRow, err := q.CoordinatorInsertQueuedRetry(ctx, dbgen.CoordinatorInsertQueuedRetryParams{
		TaskKey: "VRN-1348", TaskTitle: "Retry target", PartKey: "R2", PlanVersion: 3,
		Repo: a.project, Priority: 1, ProfileID: "codex", Holder: "coord:codex:VRN-1348:R2",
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

	// Retrying a running dispatch by ID MUST fail.
	if _, err := devActs.RetryDeveloperDispatches(ctx, strconv.FormatInt(runningRow.ID, 10)); err == nil {
		t.Fatal("expected error when retrying a running dispatch")
	}

	// Retrying failed dispatch by ID MUST enqueue a new dispatch row.
	rRep, err := devActs.RetryDeveloperDispatches(ctx, strconv.FormatInt(failedRow.ID, 10))
	if err != nil {
		t.Fatalf("RetryDeveloperDispatches: %v", err)
	}
	if len(rRep.Retried) != 1 || rRep.Retried[0].ID == failedRow.ID || rRep.Retried[0].TaskKey != "VRN-1348" {
		t.Fatalf("unexpected retry report: %+v", rRep)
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
	devActs := newAppTelegramActions(a).(plugindesk.TelegramDeveloperActions)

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
	// Backdate staleWT mtime so even non-zero retention treats it as old.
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

	// 1. Audit must list ONLY staleWT as safe to prune and protect activeWT.
	audit, err := devActs.AuditDeveloperWorktrees(ctx)
	if err != nil {
		t.Fatalf("AuditDeveloperWorktrees: %v", err)
	}
	if audit.ActiveCount < 1 {
		t.Fatalf("expected ActiveCount >= 1, got %+v", audit)
	}
	if len(audit.SafeToPrune) != 1 || audit.SafeToPrune[0].Path != "stale-unused-wt" {
		t.Fatalf("expected only stale-unused-wt in SafeToPrune, got %+v", audit)
	}

	// 2. Confirmed prune removes ONLY staleWT; activeWT MUST remain intact on disk!
	pruned, err := devActs.PruneDeveloperWorktrees(ctx)
	if err != nil {
		t.Fatalf("PruneDeveloperWorktrees: %v", err)
	}
	if len(pruned.Pruned) != 1 || pruned.Pruned[0].Path != "stale-unused-wt" || len(pruned.Errors) != 0 {
		t.Fatalf("unexpected prune result: %+v", pruned)
	}
	if _, err := os.Stat(staleWT); !os.IsNotExist(err) {
		t.Fatalf("expected staleWT to be removed, stat err = %v", err)
	}
	if _, err := os.Stat(activeWT); err != nil {
		t.Fatalf("active run worktree MUST NOT be removed! stat err = %v", err)
	}
}
