package desk

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/crashdb"
	"vernier/internal/desk/pgops"
	"vernier/internal/schedule"
	"vernier/internal/security"
)

const (
	coordinatorIntakeRecoveryLimit = 64
	chiefInterruptedByRestartMsg   = "interrupted_by_restart: ход Шеф-Координатора прерван при перезапуске vrn-desk"
	chiefRecoveryWakeInstruction   = "Предыдущий ход по сообщению оператора был прерван перезапуском vrn-desk (interrupted_by_restart). Проверь актуальное состояние и заверши ответ в текущей сессии."
)

var (
	errDispatchAlreadyResumed = errors.New("dispatch already resumed")
	orphanPGIDAliveFn         = func(pgid int) error { return syscall.Kill(-pgid, 0) }
	orphanPGIDSignalFn        = syscall.Kill
	orphanPGIDInspectFn       = defaultInspectPGIDProcesses
	orphanPGIDStopGrace       = coordinator.DefaultStopGrace
)

type resumeFallbackMeta struct {
	dispatch          CoordinatorDispatch
	prev              CoordinatorDispatch
	profile           coordinator.RunnerProfile
	binPath           string
	operatorNote      string
	resumeSessionID   string
	fallbackAttempted bool
}

type orphanProcInfo struct {
	PID       int
	PGID      int
	StartedAt time.Time
	Comm      string
	Args      string
}

type occupiedPartScope struct {
	repo  string
	paths []string
}

func (ad *activeDispatch) currentProc() *coordinator.ManagedProcess {
	ad.procMu.Lock()
	defer ad.procMu.Unlock()
	return ad.proc
}

func (ad *activeDispatch) currentWatchdog() *coordinator.RunWatchdog {
	ad.procMu.Lock()
	defer ad.procMu.Unlock()
	return ad.watchdog
}

func (ad *activeDispatch) swapRuntime(proc *coordinator.ManagedProcess, wd *coordinator.RunWatchdog) {
	ad.procMu.Lock()
	ad.proc = proc
	ad.watchdog = wd
	ad.procMu.Unlock()
}

// SyncBreakerFromDB synchronizes in-memory circuit breaker state from PostgreSQL on startup.
func (s *DeskCoordinatorSupervisor) SyncBreakerFromDB(ctx context.Context) {
	if s == nil || s.app == nil || s.app.db == nil {
		return
	}
	q := dbgen.New(s.app.db)
	logNonFatalErr("coordinator_recovery.ensure_settings", q.CoordinatorEnsureSettings(ctx))
	if settings, err := q.CoordinatorGetSettings(ctx); err == nil {
		s.pausedByBreaker.Store(settings.PausedByBreaker)
	} else {
		logNonFatalErr("coordinator_recovery.get_settings", err)
	}
}

// IsBreakerOpen reports whether the circuit breaker is open in memory or persisted as paused in DB.
func (s *DeskCoordinatorSupervisor) IsBreakerOpen() bool {
	if s == nil {
		return false
	}
	return s.pausedByBreaker.Load() || (s.breaker != nil && s.breaker.IsOpen())
}

func (c *deskCoordinator) recoverOnStartup(ctx context.Context) {
	if c.app == nil || c.app.db == nil {
		return
	}
	if err := c.app.reconcileReservedCommands(ctx); err != nil {
		log.Printf("crash recovery: reconcile reserved commands warning: %v", err)
	}
	if dsup, ok := c.resolveSupervisor().(*DeskCoordinatorSupervisor); ok && dsup != nil {
		dsup.SyncBreakerFromDB(ctx)
	}
	c.autoResumeInterruptedDispatches(ctx)
	c.reconcileOrphanedChiefTurns(ctx)
	c.reconcileOrphanedIntakeJobs(ctx)
}

func (c *deskCoordinator) buildScheduleSnapshot(ctx context.Context) (schedule.Snapshot, schedule.Report, error) {
	snap, err := c.loadScheduleSnapshot(ctx)
	if err != nil {
		return schedule.Snapshot{}, schedule.Report{}, err
	}
	report := schedule.Build(ctx, snap, "", schedule.Options{})
	if report.Failure != nil {
		return snap, report, report.Failure
	}
	c.mu.Lock()
	c.lastReport = report
	c.mu.Unlock()
	return snap, report, nil
}

func (c *deskCoordinator) isAutoResumeBlocked(
	ctx context.Context, q *dbgen.Queries, settings dbgen.CoordinatorSetting, sup CoordinatorSupervisor,
) bool {
	if settings.Mode != coordinator.ModeArmed || settings.PausedByBreaker || sup == nil {
		return true
	}
	if dsup, ok := sup.(*DeskCoordinatorSupervisor); ok && dsup != nil && dsup.IsBreakerOpen() {
		return true
	}
	return coord.HasActiveTaintFailClosed(ctx, q)
}

func (c *deskCoordinator) isPartTaintedForAutoResume(ctx context.Context, q *dbgen.Queries, prev dbgen.CoordinatorDispatch) bool {
	taskID, err := (&DeskCoordinatorSupervisor{app: c.app}).resolveDispatchTaskID(ctx, mapDispatchRow(prev))
	if err != nil || strings.TrimSpace(taskID) == "" {
		return true
	}
	if coord.HasActiveTaskTaintFailClosed(ctx, q, taskID) {
		return true
	}
	endedRow, err := q.RunGetLatestEndedTaint(ctx, dbgen.RunGetLatestEndedTaintParams{
		TaskID: taskID, Part: prev.PartKey,
	})
	if err != nil {
		return !errors.Is(err, pgx.ErrNoRows)
	}
	st := security.TaintState{
		Tainted: endedRow.Tainted, Source: endedRow.TaintSource,
		TaintedAt: endedRow.TaintedAt, EndorsedAt: endedRow.TaintEndorsedAt, EndorsedBy: endedRow.TaintEndorsedBy,
	}
	return st.IsActiveTaint()
}

func isAutoResumeCandidateValid(prev dbgen.CoordinatorDispatch, part schedule.Part) bool {
	if prev.Status != coordinator.DispatchStopped || !prev.InterruptedByRestart {
		return false
	}
	if prev.PlanVersion != part.Plan || strings.TrimSpace(prev.ProviderSessionID) == "" {
		return false
	}
	return coord.HasLiveResumeWorktree(prev.WorktreePath, prev.Branch)
}

func (c *deskCoordinator) claimAndInsertAutoResume(
	ctx context.Context, prev dbgen.CoordinatorDispatch, resolvedID string, rev int64,
) (dbgen.CoordinatorDispatch, bool, error) {
	var created dbgen.CoordinatorDispatch
	err := pgx.BeginFunc(ctx, c.app.db, func(tx pgx.Tx) error {
		qTx := dbgen.New(tx)
		holder := coord.Holder(resolvedID, prev.TaskKey, prev.PartKey)
		candidate, checkErr := c.checkRecoveryClaim(ctx, tx, qTx, prev, holder, rev)
		if checkErr != nil {
			return checkErr
		}
		if delErr := qTx.CoordinatorDeletePendingForTaskPart(ctx, dbgen.CoordinatorDeletePendingForTaskPartParams{TaskKey: prev.TaskKey, PartKey: prev.PartKey}); delErr != nil {
			return delErr
		}
		row, insErr := qTx.CoordinatorInsertQueuedResume(ctx, dbgen.CoordinatorInsertQueuedResumeParams{
			TaskID: prev.TaskID, TaskKey: prev.TaskKey, TaskTitle: prev.TaskTitle, PartKey: prev.PartKey,
			PlanVersion: prev.PlanVersion, Repo: candidate.Repo, Priority: prev.Priority, ProfileID: resolvedID,
			Holder: holder, BaseRef: prev.BaseRef,
			StackBasePart: prev.StackBasePart, StackBaseBranch: prev.StackBaseBranch, StackBaseSha: prev.StackBaseSha,
			Branch: prev.Branch, WorktreePath: prev.WorktreePath, ProviderSessionID: strings.TrimSpace(prev.ProviderSessionID),
			TriggerEvent: "auto_resume", TriggerRev: rev, Paths: candidate.Paths,
		})
		if insErr != nil {
			return insErr
		}
		claim := crashdb.CrashClaimDispatchResumeParams{ID: prev.ID, ResumedByDispatchID: &row.ID}
		if _, claimErr := crashdb.New(tx).CrashClaimDispatchResume(ctx, claim); claimErr != nil {
			if errors.Is(claimErr, pgx.ErrNoRows) {
				return errDispatchAlreadyResumed
			}
			return claimErr
		}
		created = row
		return nil
	})
	if err != nil {
		var conflict *pgconn.PgError
		if errors.Is(err, errDispatchAlreadyResumed) ||
			(errors.As(err, &conflict) && conflict.Code == "23505" && conflict.ConstraintName == "coordinator_dispatch_active_uniq") {
			return dbgen.CoordinatorDispatch{}, false, nil
		}
		return dbgen.CoordinatorDispatch{}, false, err
	}
	return created, true, nil
}

func (c *deskCoordinator) launchAutoResume(
	ctx context.Context, q *dbgen.Queries, prev dbgen.CoordinatorDispatch, part schedule.Part,
	settings dbgen.CoordinatorSetting, runnersCfg coordinator.RunnersConfig,
	lookPath func(string) (string, error), sup CoordinatorSupervisor, rev int64, runningCount *int32,
) (bool, int32, error) {
	if !isAutoResumeCandidateValid(prev, part) {
		return false, settings.WaveUsed, nil
	}
	skipped, err := q.CoordinatorHasSkippedForPlan(ctx, dbgen.CoordinatorHasSkippedForPlanParams{
		TaskKey: part.Task, PartKey: part.Part, PlanVersion: part.Plan,
	})
	if err != nil || skipped {
		return false, settings.WaveUsed, err
	}
	if c.isPartTaintedForAutoResume(ctx, q, prev) {
		return false, settings.WaveUsed, nil
	}
	if settings.DefaultProfile != "" {
		runnersCfg.DefaultProfile = settings.DefaultProfile
	}
	requestedProfile := strings.TrimSpace(prev.ProfileID)
	resolvedID, profile, ok := coordinator.ResolveProfile(runnersCfg, requestedProfile, lookPath)
	if !ok || (requestedProfile != "" && resolvedID != requestedProfile) {
		return false, settings.WaveUsed, nil
	}
	created, claimed, err := c.claimAndInsertAutoResume(ctx, prev, resolvedID, rev)
	if err != nil || !claimed {
		return false, settings.WaveUsed, err
	}
	// Auto-resume continues work already paid before restart: never double-increment wave_used.
	*runningCount++
	if !c.dispatcher().ResumeViaSupervisor(ctx, q, sup, created, prev, profile, "") {
		*runningCount--
	}
	return true, settings.WaveUsed, nil
}

func crashDispatchToDBGen(r crashdb.CoordinatorDispatch) dbgen.CoordinatorDispatch {
	return dbgen.CoordinatorDispatch{
		ID: r.ID, TaskID: r.TaskID, TaskKey: r.TaskKey, TaskTitle: r.TaskTitle, PartKey: r.PartKey,
		PlanVersion: r.PlanVersion, Repo: r.Repo, Priority: r.Priority, ProfileID: r.ProfileID,
		Holder: r.Holder, Status: r.Status, BaseRef: r.BaseRef, StackBasePart: r.StackBasePart,
		StackBaseBranch: r.StackBaseBranch, StackBaseSha: r.StackBaseSha, WorkRunID: r.WorkRunID,
		Branch: r.Branch, WorktreePath: r.WorktreePath, Pid: r.Pid, Pgid: r.Pgid, ExitCode: r.ExitCode,
		LogPath: r.LogPath, ErrorMessage: r.ErrorMessage, TriggerEvent: r.TriggerEvent,
		TriggerRev: r.TriggerRev, Paths: r.Paths, CreatedAt: r.CreatedAt, StartedAt: r.StartedAt,
		LastActivityAt: r.LastActivityAt, EndedAt: r.EndedAt, UpdatedAt: r.UpdatedAt,
		ProviderSessionID: r.ProviderSessionID, InterruptedByRestart: r.InterruptedByRestart,
	}
}

func collectOccupiedScopes(activeRuns []schedule.Active, activeDispatches []dbgen.CoordinatorDispatch) []occupiedPartScope {
	scopes := make([]occupiedPartScope, 0, len(activeRuns)+len(activeDispatches))
	for _, act := range activeRuns {
		if len(act.Paths) > 0 {
			scopes = append(scopes, occupiedPartScope{repo: act.Repo, paths: act.Paths})
		}
	}
	for _, d := range activeDispatches {
		if d.Status == coordinator.DispatchPendingConfirm {
			continue
		}
		var paths []string
		if len(d.Paths) > 0 {
			logNonFatalErrf(json.Unmarshal(d.Paths, &paths), "coordinator_recovery.unmarshal_dispatch_paths(id=%d)", d.ID)
		}
		if len(paths) > 0 {
			scopes = append(scopes, occupiedPartScope{repo: d.Repo, paths: paths})
		}
	}
	return scopes
}

func (c *deskCoordinator) autoResumeInterruptedDispatches(ctx context.Context) {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	if c.app == nil || c.app.db == nil {
		return
	}
	rCtx, cancel := context.WithTimeout(ctx, coordinatorRefreshWindow)
	defer cancel()
	q := dbgen.New(c.app.db)
	if err := q.CoordinatorEnsureSettings(rCtx); err != nil {
		return
	}
	settings, err := q.CoordinatorGetSettings(rCtx)
	if err != nil {
		return
	}
	c.mu.RLock()
	runnersCfg, lookPath, sup := c.runnersCfg, c.lookPath, c.supervisor
	c.mu.RUnlock()
	if c.isAutoResumeBlocked(rCtx, q, settings, sup) {
		return
	}
	candidates, err := crashdb.New(c.app.db).CrashListInterruptedDispatchesForResume(rCtx)
	if err != nil || len(candidates) == 0 {
		return
	}
	eligibility, err := c.loadRecoveryEligibility(rCtx, q)
	if err != nil {
		return
	}
	runningCount, err := q.CoordinatorCountRunningDispatches(rCtx)
	if err != nil {
		return
	}
	resumedAny := false
	for _, cand := range candidates {
		if runningCount >= settings.MaxParallel {
			break
		}
		prev := crashDispatchToDBGen(cand)
		part, refusal := eligibility.check(prev)
		if refusal != "" {
			continue
		}
		blocked, blockErr := c.dispatcher().PartBlockedForPlan(rCtx, q, part)
		if blockErr != nil || blocked {
			continue
		}
		resumed, _, launchErr := c.launchAutoResume(rCtx, q, prev, part, settings, runnersCfg, lookPath, sup, eligibility.snap.Rev, &runningCount)
		if launchErr != nil {
			log.Printf("coordinator auto-resume error (%s %s dispatch=%d): %v", prev.TaskKey, prev.PartKey, prev.ID, launchErr)
			continue
		}
		if resumed {
			resumedAny = true
			next, err := c.loadRecoveryEligibility(rCtx, q)
			if err != nil {
				break
			}
			eligibility = next
		}
	}
	if resumedAny {
		c.app.publishEvent(StreamEvent{Rev: eligibility.snap.Rev, Kind: "coordinator", Private: true})
	}
}

func (c *deskCoordinator) tryAutoResumeCompatiblePart(
	ctx context.Context, q *dbgen.Queries, part schedule.Part, settings dbgen.CoordinatorSetting,
	runnersCfg coordinator.RunnersConfig, lookPath func(string) (string, error),
	sup CoordinatorSupervisor, rev int64, runningCount *int32,
) (bool, int32, error) {
	if c.isAutoResumeBlocked(ctx, q, settings, sup) {
		return false, settings.WaveUsed, nil
	}
	prev, err := q.CoordinatorGetLatestDispatchForTaskPart(ctx, dbgen.CoordinatorGetLatestDispatchForTaskPartParams{
		TaskKey: part.Task, PartKey: part.Part,
	})
	if err != nil {
		return false, settings.WaveUsed, nil
	}
	if !isAutoResumeCandidateValid(prev, part) {
		return false, settings.WaveUsed, nil
	}
	resumedBy, err := crashdb.New(c.app.db).CrashGetDispatchResumedBy(ctx, prev.ID)
	if err != nil || resumedBy != nil {
		return false, settings.WaveUsed, err
	}
	eligibility, err := c.loadRecoveryEligibility(ctx, q)
	if err != nil {
		return false, settings.WaveUsed, err
	}
	current, refusal := eligibility.check(prev)
	if refusal != "" || eligibility.snap.Rev != rev {
		return false, settings.WaveUsed, stale
	}
	return c.launchAutoResume(ctx, q, prev, current, settings, runnersCfg, lookPath, sup, rev, runningCount)
}

func terminateOrphanDispatchProcessGroup(ctx context.Context, row dbgen.CoordinatorDispatch) {
	pgid := int(row.Pgid)
	if pgid <= 0 || pgid == os.Getpid() || pgid == syscall.Getpgrp() {
		return
	}
	if errors.Is(orphanPGIDAliveFn(pgid), syscall.ESRCH) {
		return
	}
	procs, err := orphanPGIDInspectFn(int(row.Pid), pgid)
	if err != nil || !isVerifiedOrphanGroup(procs, row) {
		return
	}
	logNonFatalErr("coordinator_recovery.signal_orphan_sigterm", orphanPGIDSignalFn(-pgid, syscall.SIGTERM), syscall.ESRCH)
	deadline := time.Now().Add(orphanPGIDStopGrace)
	for time.Now().Before(deadline) {
		if errors.Is(orphanPGIDAliveFn(pgid), syscall.ESRCH) {
			return
		}
		select {
		case <-ctx.Done():
			logNonFatalErr("coordinator_recovery.signal_orphan_sigkill", orphanPGIDSignalFn(-pgid, syscall.SIGKILL), syscall.ESRCH)
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
	logNonFatalErr("coordinator_recovery.signal_orphan_sigkill", orphanPGIDSignalFn(-pgid, syscall.SIGKILL), syscall.ESRCH)
	for range 10 {
		if errors.Is(orphanPGIDAliveFn(pgid), syscall.ESRCH) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func isVerifiedOrphanGroup(procs []orphanProcInfo, row dbgen.CoordinatorDispatch) bool {
	selfPID := os.Getpid()
	for _, p := range procs {
		if p.PID <= 0 || p.PID == selfPID || p.PGID != int(row.Pgid) {
			continue
		}
		if pgops.IsPostgresCommand(p.Comm, p.Args) || strings.Contains(strings.ToLower(p.Comm), "vrn-desk") {
			continue
		}
		if row.WorktreePath != "" && strings.Contains(p.Args, row.WorktreePath) {
			return true
		}
		if row.StartedAt != nil && !p.StartedAt.IsZero() {
			delta := p.StartedAt.Sub(*row.StartedAt)
			if delta >= -5*time.Second && delta <= 2*time.Minute {
				return true
			}
		}
		if row.StartedAt == nil && row.ProfileID != "" && strings.Contains(strings.ToLower(p.Comm+" "+p.Args), strings.ToLower(row.ProfileID)) {
			return true
		}
	}
	return false
}

func defaultInspectPGIDProcesses(_, pgid int) ([]orphanProcInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,pgid=,lstart=,comm=,args=").Output()
	if err != nil {
		return nil, err
	}
	var res []orphanProcInfo
	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 9 {
			continue
		}
		pPID, err1 := strconv.Atoi(fields[0])
		pPGID, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || pPGID != pgid {
			continue
		}
		startedAt, parseErr := time.ParseInLocation("Mon Jan _2 15:04:05 2006", strings.Join(fields[2:7], " "), time.Local)
		logNonFatalErr("coordinator_recovery.parse_proc_lstart", parseErr)
		res = append(res, orphanProcInfo{PID: pPID, PGID: pPGID, StartedAt: startedAt, Comm: fields[7], Args: strings.Join(fields[8:], " ")})
	}
	return res, nil
}

func turnHasTriggerKind(raw json.RawMessage, target string) bool {
	if len(raw) == 0 {
		return false
	}
	var kinds []string
	if json.Unmarshal(raw, &kinds) != nil {
		return false
	}
	return slices.Contains(kinds, target)
}

func (c *deskCoordinator) reconcileOrphanedChiefTurns(ctx context.Context) {
	if c.app == nil || c.app.db == nil {
		return
	}
	rCtx, cancel := context.WithTimeout(ctx, coordinatorRefreshWindow)
	defer cancel()
	q := dbgen.New(c.app.db)
	cancelled, err := q.CoordinatorChiefCancelOrphanedTurns(rCtx, chiefInterruptedByRestartMsg)
	if err != nil || len(cancelled) == 0 {
		logNonFatalErr("coordinator_recovery.cancel_orphaned_chief_turns", err, context.Canceled)
		return
	}
	rev, revErr := q.GetDeskRev(rCtx)
	logNonFatalErr("coordinator_recovery.chief_reconcile.get_desk_rev", revErr)
	projectKey := c.app.chiefEngine().projectKey()
	var (
		shouldWake    bool
		wakeProfileID string
		latestTurnID  int64
	)
	for _, turn := range cancelled {
		c.app.publishEvent(StreamEvent{Rev: rev, Kind: "coordinator_turn", Request: turn.ID, Private: true})
		if !turnHasTriggerKind(turn.TriggerKinds, "operator_message") {
			continue
		}
		sess, sErr := q.CoordinatorChiefGetSessionByID(rCtx, turn.SessionID)
		if sErr != nil || sess.ProjectKey != projectKey || sess.Status != coordinator.SessionStatusActive {
			continue
		}
		if !shouldWake || turn.ID > latestTurnID {
			shouldWake, latestTurnID, wakeProfileID = true, turn.ID, sess.ProfileID
		}
	}
	if !shouldWake {
		return
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		wakeCtx, wakeCancel := context.WithTimeout(ctx, coord.ChiefRecoveryBudget(c.executionConfig()))
		defer wakeCancel()
		if _, wakeErr := c.app.chiefEngine().wake(wakeCtx, CoordinatorChiefWakeRequest{Instruction: chiefRecoveryWakeInstruction, ProfileID: wakeProfileID}); wakeErr != nil && !errors.Is(wakeErr, context.Canceled) {
			log.Printf("coordinator chief recovery wake error: %v", wakeErr)
		}
	}()
}

func (c *deskCoordinator) reconcileOrphanedIntakeJobs(ctx context.Context) {
	if c.app == nil || c.app.db == nil {
		return
	}
	rCtx, cancel := context.WithTimeout(ctx, coordinatorRefreshWindow)
	defer cancel()
	q := dbgen.New(c.app.db)
	requeued, err := q.CoordinatorIntakeRequeueOrphanedJobs(rCtx)
	logNonFatalErr("coordinator_recovery.requeue_orphaned_intake", err, context.Canceled)
	if err == nil && len(requeued) > 0 {
		rev, revErr := q.GetDeskRev(rCtx)
		logNonFatalErr("coordinator_recovery.intake_reconcile.get_desk_rev", revErr)
		for _, job := range requeued {
			c.app.publishEvent(StreamEvent{Rev: rev, Kind: "coordinator_intake", Private: job.Confidentiality == coordinator.IntakeConfidentialityPrivate})
		}
	}
	queued, err := q.CoordinatorIntakeListQueuedJobs(rCtx, coordinatorIntakeRecoveryLimit)
	if err != nil || len(queued) == 0 {
		return
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.app.intakeEngine().drainQueuedJobs(ctx)
	}()
}

func (c *deskCoordinator) reconcileOrphanedDispatches(ctx context.Context) {
	if c.app.db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, coordinatorRefreshWindow)
	defer cancel()
	coord.ReconcileOrphans(ctx, dbgen.New(c.app.db), c.resolveSupervisor, terminateOrphanDispatchProcessGroup, func(ctx context.Context, row dbgen.CoordinatorDispatch) {
		if taskID, err := (&DeskCoordinatorSupervisor{app: c.app}).resolveDispatchTaskID(ctx, mapDispatchRow(row)); err == nil {
			c.app.stopRunnerWorkRunBestEffort(taskID, row.WorkRunID, row.Holder)
		}
	})
}
