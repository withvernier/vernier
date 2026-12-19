package desk

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/crashdb"
	"vernier/internal/desk/pgops"
)

func TestWriteFileDurableWritesAtomicallyWithPermAndSync(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "state.conf")

	var syncCalls atomic.Int32
	origHook := syncFileDurableHook
	t.Cleanup(func() { syncFileDurableHook = origHook })
	syncFileDurableHook = func(f *os.File) error {
		syncCalls.Add(1)
		return origHook(f)
	}

	if err := WriteFileDurable(target, []byte("first-version\n"), 0600); err != nil {
		t.Fatalf("WriteFileDurable first: %v", err)
	}
	if syncCalls.Load() < 2 {
		t.Fatalf("expected >= 2 durable sync calls (file + parent dir), got %d", syncCalls.Load())
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "first-version\n" {
		t.Fatalf("read after first write: got=%q err=%v", got, err)
	}
	info, err := os.Stat(target)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected mode 0600, got %v err=%v", info.Mode().Perm(), err)
	}

	if err := WriteFileDurable(target, []byte("second-version\n"), 0600); err != nil {
		t.Fatalf("WriteFileDurable overwrite: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != "state.conf" {
		t.Fatalf("unexpected directory entries after durable write: %v err=%v", entries, err)
	}
}

func TestSyncPostgresRuntimeConfEnsuresDarwinWalSyncMethod(t *testing.T) {
	dir := t.TempDir()
	confPath := filepath.Join(dir, "postgresql.conf")
	if err := os.WriteFile(confPath, []byte("listen_addresses = ''\nunix_socket_directories = '/old'\nfsync = on\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := pgops.SyncRuntimeConf(confPath, dir, "darwin", WriteFileDurable); err != nil {
		t.Fatalf("syncPostgresRuntimeConf(darwin): %v", err)
	}
	raw, _ := os.ReadFile(confPath)
	text := string(raw)
	if !strings.Contains(text, "unix_socket_directories = '"+dir+"'") ||
		!strings.Contains(text, "wal_sync_method = 'fsync_writethrough'") ||
		!strings.Contains(text, "full_page_writes = on") {
		t.Fatalf("unexpected darwin postgresql.conf:\n%s", text)
	}

	confLinux := filepath.Join(dir, "postgresql-linux.conf")
	if err := os.WriteFile(confLinux, []byte("listen_addresses = ''\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := pgops.SyncRuntimeConf(confLinux, dir, "linux", WriteFileDurable); err != nil {
		t.Fatalf("syncPostgresRuntimeConf(linux): %v", err)
	}
	rawLinux, _ := os.ReadFile(confLinux)
	if strings.Contains(string(rawLinux), "fsync_writethrough") {
		t.Fatalf("linux config must not force fsync_writethrough: %s", string(rawLinux))
	}
	if runtime.GOOS == "darwin" {
		if extra := pgops.InitExtraConf(dir, runtime.GOOS); !strings.Contains(extra, "wal_sync_method = 'fsync_writethrough'") {
			t.Fatalf("expected init extra conf to set fsync_writethrough on darwin: %s", extra)
		}
	}
}

func TestCoordinatorAutoResumePriorityOverMWISAndAtomicBarrier(t *testing.T) {
	dataDir, repoDir, cfgDir, _ := initRecoveryTestEnv(t)
	ctx := t.Context()
	const host = "127.0.0.1:8791"

	app1 := reopenRecoveryApp(t, dataDir, repoDir, cfgDir)
	f1 := &coordTestFixture{app: app1, handler: app1.Handler(host), host: host, cfgDir: cfgDir}
	// Interrupted P2 task A overlaps on pkg/a.go with unstarted higher-priority P0 task B (which MWIS prefers).
	idA := f1.createApprovedTask(t, "P2 · interrupted worker A", []string{"pkg/a.go"})
	_ = f1.createApprovedTask(t, "P0 · unstarted higher prio B", []string{"pkg/a.go"})
	keyA := lookupRecoveryTaskKey(t, ctx, app1, idA)
	wtA, branchA, _ := mustCreateTestWorktree(t, app1, keyA)

	q1 := dbgen.New(app1.db)
	_ = q1.CoordinatorEnsureSettings(ctx)
	if _, err := q1.CoordinatorUpdateSettings(ctx, dbgen.CoordinatorUpdateSettingsParams{
		Mode: coordinator.ModeArmed, MaxParallel: 2, WaveBudget: 1, DefaultProfile: "agy",
	}); err != nil {
		t.Fatal(err)
	}
	// Exhaust wave_budget before restart: auto-resume must ignore wave_budget and NOT increment wave_used.
	if _, err := q1.CoordinatorIncrementWaveUsed(ctx); err != nil {
		t.Fatal(err)
	}
	origA := seedInterruptedDispatch(t, ctx, q1, idA, keyA, "P2 · interrupted worker A", 2, wtA, branchA, "sess-mwis-a", false, 0)
	app1.Close()

	app2 := reopenRecoveryApp(t, dataDir, repoDir, cfgDir)
	defer app2.Close()
	recSup := &recordingResumeSupervisor{}
	app2.SetCoordinatorSupervisor(recSup)
	allowRecoveryProfiles(app2, "agy")
	_ = app2.Handler(host)

	if started, resumed := recSup.counts(); started != 0 || resumed != 1 {
		t.Fatalf("expected interrupted P2 task A to beat unstarted P0 task B in MWIS, got started=%d resumed=%d", started, resumed)
	}
	resumedList := recSup.resumedList()
	if resumedList[0].TaskKey != keyA {
		t.Fatalf("expected %s resumed, got %+v", keyA, resumedList[0])
	}
	resumedBy, err := crashdb.New(app2.db).CrashGetDispatchResumedBy(ctx, origA.ID)
	if err != nil || resumedBy == nil || *resumedBy != resumedList[0].ID {
		t.Fatalf("expected atomic resumed_by_dispatch_id=%d, got %v err=%v", resumedList[0].ID, resumedBy, err)
	}
	if st, err := dbgen.New(app2.db).CoordinatorGetSettings(ctx); err != nil || st.WaveUsed != 1 {
		t.Fatalf("expected wave_used unchanged at 1, got %d err=%v", st.WaveUsed, err)
	}

	// Complete resumed dispatch and re-trigger autoResumeInterruptedDispatches: origA must NEVER be resumed twice!
	if _, err := dbgen.New(app2.db).CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
		ID: resumedList[0].ID, Status: coordinator.DispatchFailed, ErrorMessage: "simulated",
	}); err != nil {
		t.Fatal(err)
	}
	app2.coordinatorEngine().autoResumeInterruptedDispatches(ctx)
	if _, resumedAfter := recSup.counts(); resumedAfter != 1 {
		t.Fatalf("atomic resumed_by_dispatch_id must prevent duplicate auto-resume, got count=%d", resumedAfter)
	}
}

func TestAppCloseStopsCoordinatorBeforeDBCloseAndFallbackBeforeBreaker(t *testing.T) {
	dataDir, repoDir, cfgDir, logDir := initRecoveryTestEnv(t)
	ctx := t.Context()
	const host = "127.0.0.1:8791"

	// Fake CLI: fails immediately when called with stale --conversation, succeeds cleanly on worktree-only fallback.
	fakeAgy := filepath.Join(t.TempDir(), "agy")
	script := `#!/bin/sh
case "$*" in
  *"--conversation conv-stale-fallback"*)
    echo "error: conversation not found" >&2
    exit 1 ;;
esac
if [ -f pkg/a.go ] && grep -q "wip-saved" pkg/a.go; then
  echo "FALLBACK_WORKTREE_OK"
  exit 0
fi
mkdir -p pkg
printf '// wip-saved' > pkg/a.go
printf '{"type":"step_update","conversation_id":"conv-stale-fallback","status":"editing"}\n'
sleep 30
`
	if err := os.WriteFile(fakeAgy, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	app1 := reopenRecoveryApp(t, dataDir, repoDir, cfgDir)
	app1.AttachCoordinatorSupervisor(WithSupervisorLogDir(logDir), WithSupervisorStopGrace(150*time.Millisecond))
	f1 := &coordTestFixture{app: app1, handler: app1.Handler(host), host: host, cfgDir: cfgDir}
	allowTestBinaries(f1, fakeAgy)
	saveTestRunnerProfile(t, f1, "agy", coordinator.RunnerProfile{
		Label: "Fake Agy", Binary: fakeAgy,
		Args: []string{"--output-format", "stream-json", "-p={{prompt}}"}, Parser: coordinator.ParserClaudeJSONL, PromptMode: coordinator.PromptModeArg,
	})
	_ = f1.createApprovedTask(t, "P1 · app close and fallback", []string{"pkg/a.go"})
	agyProf := "agy"
	if rec := f1.doOperator(t, http.MethodPost, "/api/coordinator/mode", CoordinatorModeRequest{
		Mode: coordinator.ModeArmed, DefaultProfile: &agyProf,
	}); rec.Code != http.StatusOK {
		app1.Close()
		t.Fatalf("POST armed mode = %d %s", rec.Code, rec.Body.String())
	}

	var first CoordinatorDispatch
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && first.ID == 0; time.Sleep(25 * time.Millisecond) {
		for _, d := range f1.getStatus(t).Dispatches {
			if d.ProviderSessionID == "conv-stale-fallback" {
				first = d
				break
			}
		}
	}
	if first.ID == 0 {
		app1.Close()
		t.Fatalf("expected running dispatch with captured session ID")
	}

	// Call ONLY app1.Close() (no manual StopCoordinator/Shutdown): App.Close() must stop coordinator BEFORE db.Close()!
	app1.Close()

	// Reopen with FailFastBreaker limit=1: stale session fast-fail MUST fall back to worktree-only BEFORE tripping breaker!
	app2 := reopenRecoveryApp(t, dataDir, repoDir, cfgDir)
	defer app2.Close()
	sup2 := app2.AttachCoordinatorSupervisor(WithSupervisorLogDir(logDir), WithSupervisorStopGrace(150*time.Millisecond), WithSupervisorBreaker(1, 2*time.Minute))
	allowTestBinaries(&coordTestFixture{app: app2}, fakeAgy)
	f2 := &coordTestFixture{app: app2, handler: app2.Handler(host), host: host, cfgDir: cfgDir}

	stopped, ok := findDispatchByID(f2.getStatus(t), first.ID)
	if !ok || stopped.Status != coordinator.DispatchStopped || !stopped.InterruptedByRestart {
		t.Fatalf("App.Close() must persist stopped + interrupted_by_restart=true before db.Close(), got %+v", stopped)
	}
	var resumed CoordinatorDispatch
	for _, d := range f2.getStatus(t).Dispatches {
		if d.ID != first.ID && d.TriggerEvent == "auto_resume" {
			resumed = d
			break
		}
	}
	if resumed.ID == 0 {
		t.Fatalf("expected auto_resume dispatch after App.Close(), got %+v", f2.getStatus(t).Dispatches)
	}
	if done := waitForDispatchTerminal(t, f2, resumed.ID, 5*time.Second); done.Status != coordinator.DispatchCompleted {
		t.Fatalf("expected worktree-only fallback to succeed, got %+v", done)
	}
	if sup2.IsBreakerOpen() {
		t.Fatal("stale-session fallback must happen BEFORE counting against FailFastBreaker")
	}
	logs := fetchDispatchLogs(t, f2, resumed.ID, 80)
	if !strings.Contains(logs.Lines, "FALLBACK_WORKTREE_OK") {
		t.Fatalf("expected worktree-only fallback marker in logs:\n%s", logs.Lines)
	}
	_ = ctx
}

func TestTerminateOrphanPGIDAndBreakerSyncFromDB(t *testing.T) {
	origAlive, origSignal, origInspect, origGrace := orphanPGIDAliveFn, orphanPGIDSignalFn, orphanPGIDInspectFn, orphanPGIDStopGrace
	t.Cleanup(func() {
		orphanPGIDAliveFn, orphanPGIDSignalFn, orphanPGIDInspectFn, orphanPGIDStopGrace = origAlive, origSignal, origInspect, origGrace
	})
	orphanPGIDStopGrace = 40 * time.Millisecond

	var mu sync.Mutex
	var signals []syscall.Signal
	alive := true
	started := time.Now().Add(-10 * time.Second)

	orphanPGIDAliveFn = func(pgid int) error {
		mu.Lock()
		defer mu.Unlock()
		if !alive {
			return syscall.ESRCH
		}
		return nil
	}
	orphanPGIDSignalFn = func(pid int, sig syscall.Signal) error {
		mu.Lock()
		signals = append(signals, sig)
		if sig == syscall.SIGTERM {
			alive = false
		}
		mu.Unlock()
		return nil
	}
	orphanPGIDInspectFn = func(_, pgid int) ([]orphanProcInfo, error) {
		return []orphanProcInfo{{PID: 55555, PGID: pgid, StartedAt: started, Comm: "claude", Args: "claude --work /tmp/wt"}}, nil
	}

	terminateOrphanDispatchProcessGroup(t.Context(), dbgen.CoordinatorDispatch{
		Pid: 55555, Pgid: 55555, WorktreePath: "/tmp/wt", StartedAt: &started,
	})
	if len(signals) != 1 || signals[0] != syscall.SIGTERM {
		t.Fatalf("expected SIGTERM to verified orphan PGID, got %v", signals)
	}

	// Recycled unrelated PID (started much later, different args) must NOT be signaled.
	signals, alive = nil, true
	unrelatedStart := time.Now().Add(10 * time.Minute)
	orphanPGIDInspectFn = func(_, pgid int) ([]orphanProcInfo, error) {
		return []orphanProcInfo{{PID: 55556, PGID: pgid, StartedAt: unrelatedStart, Comm: "python3", Args: "python3 -m http.server"}}, nil
	}
	terminateOrphanDispatchProcessGroup(t.Context(), dbgen.CoordinatorDispatch{
		Pid: 55556, Pgid: 55556, WorktreePath: "/tmp/wt", StartedAt: &started,
	})
	if len(signals) != 0 {
		t.Fatalf("recycled unrelated PGID must not be signaled, got %v", signals)
	}

	t.Run("breaker state from PostgreSQL", func(t *testing.T) {
		requireDeskPostgres(t)
		// Verify SyncBreakerFromDB blocks fresh supervisor when paused_by_breaker=true in PG17.
		dir := newTempDeskDir(t, "ctx-brk-sync-")
		app, err := Open(t.Context(), dir, "", "main")
		if err != nil {
			t.Fatal(err)
		}
		defer app.Close()
		q := dbgen.New(app.db)
		_ = q.CoordinatorEnsureSettings(t.Context())
		if _, err := q.CoordinatorSetPausedByBreaker(t.Context(), "tripped before restart"); err != nil {
			t.Fatal(err)
		}
		sup := NewDeskCoordinatorSupervisor(app)
		sup.SyncBreakerFromDB(t.Context())
		if !sup.IsBreakerOpen() {
			t.Fatal("expected SyncBreakerFromDB to reflect paused_by_breaker=true")
		}
		if err := sup.checkOrSyncBreaker(t.Context(), q); err == nil {
			t.Fatal("expected checkOrSyncBreaker to block when DB paused_by_breaker=true")
		}
	})
}

func TestChiefRetryMarksTurn1FailedPersistsIntakeWatermarkAndReconcilesCommands(t *testing.T) {
	dataDir, repoDir, cfgDir, _ := initRecoveryTestEnv(t)
	ctx := t.Context()
	const host = "127.0.0.1:8791"

	app1 := reopenRecoveryApp(t, dataDir, repoDir, cfgDir)
	q1 := dbgen.New(app1.db)
	_ = q1.CoordinatorEnsureSettings(ctx)

	// 1. Seed a non-merge reserved command in desk_commands -> must be reconciled to uncertain on restart.
	if _, err := q1.CommandReserve(ctx, dbgen.CommandReserveParams{
		CommandID: "cmd-reserved-nonmerge-1", Actor: "operator", Operation: "decide",
		RequestSha256: strings.Repeat("a", 64), Status: commandStatusReserved,
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Chief retryAfterResumeFailure must mark Turn #1 failed BEFORE inserting Turn #2.
	sess, err := q1.CoordinatorChiefCreateSession(ctx, dbgen.CoordinatorChiefCreateSessionParams{
		ProjectKey: app1.project, ProfileID: "claude", CliSessionID: "stale-chief-sess",
	})
	if err != nil {
		t.Fatal(err)
	}
	var callNum atomic.Int32
	app1.SetCoordinatorChiefExecutor(&stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		if callNum.Add(1) == 1 {
			return coordinator.ChiefExecResult{ResumeFailed: true, ExitCode: 1}, errors.New("stale chief session")
		}
		return coordinator.ChiefExecResult{SessionID: "fresh-chief-sess", Output: chiefVrnActionsOutput("fallback ok", true, nil)}, nil
	}})
	allowRecoveryProfiles(app1, "claude")
	if _, err := app1.chiefEngine().wake(ctx, CoordinatorChiefWakeRequest{Instruction: "status check"}); err != nil {
		t.Fatalf("chief wake with resume fallback: %v", err)
	}
	oldTurns, err := q1.CoordinatorChiefListTurnsBySession(ctx, dbgen.CoordinatorChiefListTurnsBySessionParams{SessionID: sess.ID, Limit: 5})
	if err != nil || len(oldTurns) != 1 || oldTurns[0].Status != coordinator.TurnStatusFailed || oldTurns[0].EndedAt == nil {
		t.Fatalf("expected Turn #1 marked failed with ended_at before Turn #2, got %+v err=%v", oldTurns, err)
	}

	// 3. Background drain of async intake + persistent last_synthesized_intake_id across restart.
	app1.SetCoordinatorIntakeExecutor(stubRecoveryIntakeExecutor())
	_ = app1.Handler(host)
	asyncJob, err := app1.EnqueueCoordinatorIntake(ctx, CoordinatorIntakeEnqueueRequest{
		SourceKind: "eml", SourceRef: "eml:bg-drain-1", Body: "Внешнее письмо для фоновой очереди.", Confidentiality: "public", Sync: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	var drained bool
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		if row, gErr := q1.CoordinatorIntakeGetJobByID(ctx, asyncJob.ID); gErr == nil && row.Status == coordinator.IntakeStatusCompleted {
			drained = true
			break
		}
	}
	if !drained {
		t.Fatalf("expected async queued intake job %d to drain in background", asyncJob.ID)
	}
	// Trigger ephemeral synthesis -> advances persistent last_synthesized_intake_id in PG17.
	resp1, err := app1.chiefEngine().wake(ctx, CoordinatorChiefWakeRequest{Instruction: "synthesize intake"})
	if err != nil || resp1.EphemeralTurn == nil {
		t.Fatalf("expected ephemeral intake turn on wake #1, resp=%+v err=%v", resp1, err)
	}
	if gotID, err := crashdb.New(app1.db).CrashGetLastSynthesizedIntakeID(ctx); err != nil || gotID < asyncJob.ID {
		t.Fatalf("expected persisted last_synthesized_intake_id >= %d, got %d err=%v", asyncJob.ID, gotID, err)
	}
	app1.Close()

	// Reopen app2: reserved command reconciled to uncertain, and intake job is NOT re-synthesized!
	app2 := reopenRecoveryApp(t, dataDir, repoDir, cfgDir)
	defer app2.Close()
	rec, err := dbgen.New(app2.db).CommandGetRecord(ctx, "cmd-reserved-nonmerge-1")
	if err != nil || rec.Status != commandStatusUncertain {
		t.Fatalf("expected non-merge reserved command reconciled to uncertain, got %+v err=%v", rec, err)
	}
	app2.SetCoordinatorChiefExecutor(&stubChiefExecutor{fn: func(_ context.Context, _ coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		return coordinator.ChiefExecResult{SessionID: "fresh-chief-sess", Output: chiefVrnActionsOutput("after restart", true, nil)}, nil
	}})
	allowRecoveryProfiles(app2, "claude")
	resp2, err := app2.chiefEngine().wake(ctx, CoordinatorChiefWakeRequest{Instruction: "post-restart check"})
	if err != nil {
		t.Fatalf("wake after restart: %v", err)
	}
	if resp2.EphemeralTurn != nil {
		t.Fatalf("persisted last_synthesized_intake_id must prevent re-synthesizing old intake after restart, got %+v", resp2.EphemeralTurn)
	}
}
