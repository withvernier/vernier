package coordination

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/crashdb"
)

type ActiveDispatch struct {
	id, workRunID, planVersion int64
	taskID, taskKey, partKey   string
	holder                     string
	repoPath, worktreePath     string
	branch, baseSHA            string
	procMu                     sync.Mutex
	proc                       *coordinator.ManagedProcess
	watchdog                   *coordinator.RunWatchdog
	logStream                  *coord.DispatchLogStream
	done                       chan struct{}
	resumed                    bool
	resumeMeta                 *resumeFallbackMeta
	launchMeta                 *dispatchCompactionMeta
	telemetry                  *dispatchTelemetry
	ledger                     *coordinator.RunLedgerAccumulator
	stopRequested, maxTimedOut atomic.Bool
	rotMu                      sync.Mutex
	compactions                int
	compactPending             bool
	compactDecision            coordinator.RotDecision
	compactSnapshot            coordinator.RunLedgerSnapshot
	rotAborted                 bool
	rotAbortDecision           coordinator.RotDecision
	rotActionInFlight          bool
}

type dispatchCompactionMeta struct {
	isolation    *coordinator.Isolation
	dispatch     CoordinatorDispatch
	profile      coordinator.RunnerProfile
	binPath      string
	allowedPaths []string
	baseRef      string
}

type managedDispatchSpec struct {
	isolation       *coordinator.Isolation
	dispatch        CoordinatorDispatch
	profile         coordinator.RunnerProfile
	binPath         string
	taskID          string
	workRunID       int64
	holder          string
	repoPath        string
	wtPath          string
	branch          string
	baseSHA         string
	baseRef         string
	allowedPaths    []string
	prompt          string
	resumeSessionID string
	resumed         bool
	logStream       *coord.DispatchLogStream
}

func (ad *ActiveDispatch) currentLedger() *coordinator.RunLedgerAccumulator {
	if ad == nil {
		return nil
	}
	ad.rotMu.Lock()
	defer ad.rotMu.Unlock()
	return ad.ledger
}

func (ad *ActiveDispatch) isRotAborted() bool {
	if ad == nil {
		return false
	}
	ad.rotMu.Lock()
	defer ad.rotMu.Unlock()
	return ad.rotAborted
}

func (ad *ActiveDispatch) rotAbortState() (bool, coordinator.RotDecision) {
	if ad == nil {
		return false, coordinator.RotDecision{}
	}
	ad.rotMu.Lock()
	defer ad.rotMu.Unlock()
	return ad.rotAborted, ad.rotAbortDecision
}

func (s *DeskCoordinatorSupervisor) launchManagedDispatch(spec managedDispatchSpec) (*ActiveDispatch, error) {
	d := spec.dispatch
	d.WorktreePath = spec.wtPath
	ad := s.TrackDispatch(d, spec.profile, spec.workRunID)
	ad.taskID, ad.planVersion, ad.holder = spec.taskID, d.PlanVersion, spec.holder
	ad.repoPath, ad.worktreePath = spec.repoPath, spec.wtPath
	ad.branch, ad.baseSHA = spec.branch, spec.baseSHA
	ad.logStream, ad.done, ad.resumed = spec.logStream, make(chan struct{}), spec.resumed
	ad.launchMeta = &dispatchCompactionMeta{
		isolation: spec.isolation, dispatch: d, profile: spec.profile, binPath: spec.binPath,
		allowedPaths: slices.Clone(spec.allowedPaths), baseRef: spec.baseRef,
	}
	proc, wd, err := s.startDispatchProcess(ad, spec)
	if err != nil {
		return nil, err
	}
	ad.proc, ad.watchdog = proc, wd
	return ad, nil
}

func (s *DeskCoordinatorSupervisor) startDispatchProcess(ad *ActiveDispatch, spec managedDispatchSpec) (*coordinator.ManagedProcess, *coordinator.RunWatchdog, error) {
	d := spec.dispatch
	idleTimeout, maxDuration := s.resolveWatchdogTimeouts(spec.profile)
	var lastTouchUnix atomic.Int64
	touchActivity := func(force bool) {
		now, prev := time.Now().UnixNano(), lastTouchUnix.Load()
		if (!force && now-prev < int64(coordActivityTouchThrottle)) || (!lastTouchUnix.CompareAndSwap(prev, now) && !force) {
			return
		}
		go s.touchDispatchActivity(d.ID)
	}
	wd := coordinator.NewRunWatchdog(coordinator.WatchdogConfig{
		IdleTimeout: idleTimeout, MaxDuration: maxDuration,
		OnStalled: func(_ time.Duration) { s.markDispatchStalled(d.ID) },
		OnResumed: func() {
			touchActivity(true)
			s.publishCoordinatorEvent("coordinator", d.ID)
		},
		OnMaxDuration: func(elapsed time.Duration) {
			ad.maxTimedOut.Store(true)
			spec.logStream.Append(coordinator.StreamStderr, fmt.Sprintf("max runtime exceeded (%s); stopping process group", elapsed.Round(time.Second)))
			if proc := ad.currentProc(); proc != nil {
				_ = proc.Stop(context.Background(), s.stopGrace)
			}
		},
	})
	extraEnv := map[string]string{
		"VRN_AGENT_MODE": "1", "VRN_TASK": d.TaskKey, "VRN_PART": d.PartKey,
		"VRN_RUN": strconv.FormatInt(spec.workRunID, 10), "VRN_HOLDER": spec.holder,
		"VRN_PORT": s.port, "VRN_DISPATCH_ID": strconv.FormatInt(d.ID, 10),
	}
	var sessionRecorded atomic.Bool
	initialSessionID := strings.TrimSpace(spec.resumeSessionID)
	allowedPaths := slices.Clone(spec.allowedPaths)
	if len(allowedPaths) == 0 && len(d.Paths) > 0 {
		allowedPaths = slices.Clone(d.Paths)
	}
	proc, err := coordinator.StartProcess(context.Background(), coordinator.StartProcessOptions{
		Isolation: spec.isolation, Binary: spec.binPath, Profile: spec.profile, WorkDir: spec.processDir(), Prompt: spec.prompt,
		ResumeSessionID: initialSessionID, AllowedPaths: allowedPaths, ExtraEnv: extraEnv, StopGrace: s.stopGrace,
		OnRawLine: func(stream coordinator.StreamKind, line string) {
			spec.logStream.Append(stream, line)
			wd.Heartbeat()
			touchActivity(false)
		},
		OnEvent: func(ev coordinator.ParsedEvent) {
			s.HandleDispatchEvent(ad, d.ID, initialSessionID, &sessionRecorded, ev)
		},
	})
	if err != nil {
		return nil, nil, err
	}
	return proc, wd, nil
}

func (s *DeskCoordinatorSupervisor) activateDispatch(ctx context.Context, q *dbgen.Queries, ad *ActiveDispatch, logPath string) error {
	if _, err := q.CoordinatorMarkDispatchRunning(ctx, dbgen.CoordinatorMarkDispatchRunningParams{
		ID: ad.id, WorkRunID: ad.workRunID, Branch: ad.branch, WorktreePath: ad.worktreePath,
		Pid: int32(ad.proc.PID()), Pgid: int32(ad.proc.PGID()), LogPath: logPath,
	}); err != nil {
		ad.stopRequested.Store(true)
		_ = ad.proc.Stop(context.Background(), s.stopGrace)
		ad.logStream.Close()
		close(ad.done)
		return err
	}
	if !ad.resumed {
		s.recordDispatchSkillSHA(ctx, ad.id, ad.telemetry)
	}
	s.mu.Lock()
	s.active[ad.id] = ad
	s.mu.Unlock()
	ad.watchdog.Start(context.Background())
	go s.waitDispatch(ad)
	s.publishCoordinatorEvent("coordinator", ad.id)
	return nil
}

func (s *DeskCoordinatorSupervisor) waitDispatch(ad *ActiveDispatch) {
	defer close(ad.done)
	var res coordinator.RunResult
	for {
		res = ad.currentProc().Wait()
		if wd := ad.currentWatchdog(); wd != nil {
			wd.Stop()
		}
		if ad.stopRequested.Load() || ad.maxTimedOut.Load() {
			break
		}
		if s.tryAutoCompactDispatch(ad) {
			continue
		}
		if ad.isRotAborted() {
			break
		}
		if !s.tryFallbackResumeWorktreeOnly(ad, res) {
			break
		}
	}
	ad.logStream.Close()
	s.mu.Lock()
	if cur, ok := s.active[ad.id]; ok && cur == ad {
		delete(s.active, ad.id)
	}
	s.mu.Unlock()
	s.stopDispatchWorkRuns(ad)

	wasStopped := ad.stopRequested.Load()
	maxTimedOut := ad.maxTimedOut.Load()
	rotAborted, rotDec := ad.rotAbortState()
	exitCode32 := int32(res.ExitCode)
	status, errMsg := classifyDispatchOutcome(res, wasStopped, maxTimedOut)
	if !wasStopped && rotAborted {
		status = coordinator.DispatchFailed
		errMsg = formatThrashingAbortMessage(rotDec)
	}
	if !wasStopped {
		if status == coordinator.DispatchCompleted {
			status, errMsg = s.verifyExitZeroOutcome(ad)
		}
		s.cleanupDispatchFastFailure(ad, res, status, maxTimedOut)
		s.withDB(func(ctx context.Context, q *dbgen.Queries) {
			_, _ = q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
				ID: ad.id, Status: status, ExitCode: &exitCode32, ErrorMessage: errMsg,
			})
		})
		if status == coordinator.DispatchCompleted {
			s.breaker.RecordSuccess()
		} else if status == coordinator.DispatchFailed {
			s.breaker.RecordFailure(errors.New(errMsg))
		}
	}
	s.FinalizeDispatchTelemetry(ad, res, status, errMsg)
	s.publishCoordinatorEvent("coordinator", ad.id)
}

func (s *DeskCoordinatorSupervisor) stopDispatchWorkRuns(ad *ActiveDispatch) {
	if ad.workRunID > 0 {
		s.app.StopRunnerWorkRunBestEffort(ad.taskID, ad.workRunID, ad.holder)
	}
	if ad.taskID == "" || ad.partKey == "" || strings.TrimSpace(ad.holder) == "" {
		return
	}
	var ids []int64
	s.withDB(func(ctx context.Context, q *dbgen.Queries) {
		ids, _ = q.CoordinatorListOpenWorkRunsByTaskPartHolder(ctx, dbgen.CoordinatorListOpenWorkRunsByTaskPartHolderParams{TaskID: ad.taskID, Part: ad.partKey, Holder: ad.holder})
	})
	for _, id := range ids {
		if id > 0 && id != ad.workRunID {
			s.app.StopRunnerWorkRunBestEffort(ad.taskID, id, ad.holder)
		}
	}
}

func (s *DeskCoordinatorSupervisor) tryAutoCompactDispatch(ad *ActiveDispatch) bool {
	if s == nil || ad == nil || ad.launchMeta == nil || s.app == nil || s.app.DB == nil {
		return false
	}
	ad.rotMu.Lock()
	if !ad.compactPending {
		ad.rotMu.Unlock()
		return false
	}
	dec := ad.compactDecision
	snap := ad.compactSnapshot
	ad.compactPending = false
	ad.compactions++
	compactionIndex := ad.compactions
	ad.rotMu.Unlock()

	clearInFlight := func() {
		ad.rotMu.Lock()
		ad.rotActionInFlight = false
		ad.rotMu.Unlock()
	}

	if ad.telemetry != nil {
		ad.telemetry.acc.CommitSegment()
		ad.telemetry.recordCompactedSnapshot(snap)
	}
	s.recordContextCompactionEvent(ad, dec, snap, compactionIndex)

	ctx, cancel := context.WithTimeout(context.Background(), coord.CleanupGitTimeout)
	defer cancel()
	gitStatus, _ := CoordinatorWorktrees().GitOutput(ctx, ad.worktreePath, "status", "--short")
	diffStat, _ := CoordinatorWorktrees().GitOutput(ctx, ad.worktreePath, "diff", "--stat")
	brief := coordinator.BuildCompactionBrief(firstNonEmptyString(dec.Advice, dec.Code), diffStat, snap)

	meta := ad.launchMeta
	d := meta.dispatch
	d.ProviderSessionID = ""
	baseRef := meta.baseRef
	if baseRef == "" {
		if repo, err := s.ResolveDispatchRepo(d.Repo); err == nil {
			baseRef = coord.ResolveDispatchBaseRef(d, repo.Branch)
		}
	}
	q := dbgen.New(s.app.DB)
	prev := d
	prev.Status = coordinator.DispatchStopped
	prev.ErrorMessage = fmt.Sprintf("auto-compaction %d/%d (%s)", compactionIndex, s.maxAutoCompactionLimit(), firstNonEmptyString(dec.Code, "context_rot"))
	prompt, err := s.BuildResumePrompt(ctx, q, d, prev, ad.taskID, ad.workRunID, ad.holder, ad.worktreePath, ad.branch, baseRef, gitStatus, brief, false)
	if err != nil {
		clearInFlight()
		return false
	}
	var profileID string
	if ad.telemetry != nil {
		profileID = ad.telemetry.profileID
	}
	freshLedger := s.newDispatchLedger(meta.profile, profileID, ad.worktreePath)
	ad.rotMu.Lock()
	ad.ledger = freshLedger
	ad.rotActionInFlight = false
	ad.rotMu.Unlock()
	ad.resumeMeta = nil

	proc, wd, err := s.startDispatchProcess(ad, managedDispatchSpec{
		isolation: meta.isolation, dispatch: d, profile: meta.profile, binPath: meta.binPath,
		taskID: ad.taskID, workRunID: ad.workRunID, holder: ad.holder, repoPath: ad.repoPath,
		wtPath: ad.worktreePath, branch: ad.branch, baseSHA: ad.baseSHA, baseRef: baseRef,
		allowedPaths: slices.Clone(meta.allowedPaths), prompt: prompt,
		resumeSessionID: "", resumed: true, logStream: ad.logStream,
	})
	if err != nil {
		return false
	}
	ad.swapRuntime(proc, wd)
	_ = crashdb.New(s.app.DB).CrashUpdateDispatchRunningProcess(ctx, crashdb.CrashUpdateDispatchRunningProcessParams{
		ID: ad.id, Pid: int32(proc.PID()), Pgid: int32(proc.PGID()),
	})
	wd.Start(context.Background())
	s.publishCoordinatorEvent("coordinator", ad.id)
	return true
}

func classifyDispatchOutcome(res coordinator.RunResult, wasStopped, maxTimedOut bool) (status, errMsg string) {
	switch {
	case wasStopped:
		return coordinator.DispatchStopped, "Остановлено оператором"
	case maxTimedOut:
		return coordinator.DispatchFailed, "Превышено максимальное время выполнения (max_runtime)"
	case res.Err == nil && res.ExitCode == 0:
		return coordinator.DispatchCompleted, ""
	case res.Err != nil:
		return coordinator.DispatchFailed, res.Err.Error()
	default:
		return coordinator.DispatchFailed, fmt.Sprintf("процесс завершился с кодом %d", res.ExitCode)
	}
}

// StopDispatch terminates the child process group for dispatchID and waits for cleanup.
func (s *DeskCoordinatorSupervisor) StopDispatch(ctx context.Context, dispatchID int64) error {
	s.mu.Lock()
	ad, ok := s.active[dispatchID]
	s.mu.Unlock()
	if !ok {
		return nil
	}
	ad.stopRequested.Store(true)
	if wd := ad.currentWatchdog(); wd != nil {
		wd.Stop()
	}
	var err error
	if proc := ad.currentProc(); proc != nil {
		err = proc.Stop(ctx, s.stopGrace)
	}
	waitTimer := time.NewTimer(s.stopGrace + 2*time.Second)
	defer waitTimer.Stop()
	select {
	case <-ad.done:
	case <-ctx.Done():
	case <-waitTimer.C:
	}
	return err
}

// HasActiveDispatch reports whether dispatchID currently has a live supervised process.
func (s *DeskCoordinatorSupervisor) HasActiveDispatch(dispatchID int64) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	_, ok := s.active[dispatchID]
	s.mu.Unlock()
	return ok
}

// StopAll terminates all live supervised process groups cleanly.
func (s *DeskCoordinatorSupervisor) StopAll(ctx context.Context) { s.Shutdown(ctx) }

// Shutdown terminates all active supervised dispatches cleanly.
func (s *DeskCoordinatorSupervisor) Shutdown(ctx context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	ids := make([]int64, 0, len(s.active))
	for id := range s.active {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	var wg sync.WaitGroup
	for _, dispatchID := range ids {
		wg.Go(func() {
			_ = s.StopDispatch(ctx, dispatchID)
			s.withDB(func(dbCtx context.Context, q *dbgen.Queries) {
				_, _ = q.CoordinatorMarkDispatchInterruptedByRestart(dbCtx, dbgen.CoordinatorMarkDispatchInterruptedByRestartParams{
					ID: dispatchID, ErrorMessage: "остановлен при завершении работы vrn-desk",
				})
			})
		})
	}
	wg.Wait()
	s.logs.CloseAll()
}

// ReadLogTail returns trailing log lines from the live ring buffer or persisted log file.
func (s *DeskCoordinatorSupervisor) ReadLogTail(dispatchID int64, maxLines int) (string, error) {
	if lines, ok := s.logs.Tail(dispatchID, maxLines); ok && lines != "" {
		return lines, nil
	}
	if s.app == nil || s.app.DB == nil {
		return "", nil
	}
	qCtx, cancel := context.WithTimeout(context.Background(), coordDBOpTimeout)
	defer cancel()
	row, err := dbgen.New(s.app.DB).CoordinatorGetDispatchByID(qCtx, dispatchID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errDispatchNotFound
	}
	if err != nil || row.LogPath == "" {
		return "", err
	}
	return coord.ReadTailFromFile(row.LogPath, maxLines)
}

func (s *DeskCoordinatorSupervisor) handleBreakerTrip(reason string) {
	s.withDB(func(ctx context.Context, q *dbgen.Queries) {
		_ = q.CoordinatorEnsureSettings(ctx)
		_, _ = q.CoordinatorSetPausedByBreaker(ctx, reason)
		s.publishCoordinatorEvent("coordinator", 0)
	})
}

func (s *DeskCoordinatorSupervisor) markDispatchStalled(dispatchID int64) {
	s.withDB(func(ctx context.Context, q *dbgen.Queries) {
		if _, err := q.CoordinatorMarkDispatchStalled(ctx, dispatchID); err == nil {
			s.publishCoordinatorEvent("coordinator", dispatchID)
		}
	})
}

func (s *DeskCoordinatorSupervisor) touchDispatchActivity(dispatchID int64) {
	s.withDB(func(ctx context.Context, q *dbgen.Queries) { _ = q.CoordinatorTouchDispatchActivity(ctx, dispatchID) })
}

func (s *DeskCoordinatorSupervisor) publishCoordinatorEvent(kind string, dispatchID int64) {
	if s.app == nil {
		return
	}
	var rev int64
	s.withDB(func(ctx context.Context, q *dbgen.Queries) { rev, _ = q.GetDeskRev(ctx) })
	s.app.PublishEvent(StreamEvent{Rev: rev, Kind: kind, Request: dispatchID, Private: true})
}

func (s *DeskCoordinatorSupervisor) resolveWatchdogTimeouts(profile coordinator.RunnerProfile) (time.Duration, time.Duration) {
	coord := s.app.CoordinatorEngine()
	coord.mu.RLock()
	cfg := coord.coordCfg
	coord.mu.RUnlock()

	idle, maxDur := coordinator.ResolveTimeouts(cfg, profile)
	if s.overrideIdle > 0 {
		idle = s.overrideIdle
	}
	if s.overrideMax > 0 {
		maxDur = s.overrideMax
	}
	return idle, maxDur
}

func (s *DeskCoordinatorSupervisor) recordDispatchSessionID(dispatchID int64, sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	s.withDB(func(ctx context.Context, q *dbgen.Queries) {
		_ = q.CoordinatorSetDispatchSessionID(ctx, dbgen.CoordinatorSetDispatchSessionIDParams{
			ID: dispatchID, ProviderSessionID: sid,
		})
	})
}

func (s *DeskCoordinatorSupervisor) verifyExitZeroOutcome(ad *ActiveDispatch) (string, string) {
	if s == nil || s.app == nil || s.app.DB == nil || ad == nil || ad.taskID == "" || ad.partKey == "" {
		return coordinator.DispatchCompleted, ""
	}
	if coordinator.IsPlanDispatch(ad.partKey) {
		return s.verifyPlanOutcome(ad.taskID)
	}
	var partState string
	var stateErr error
	var hasPendingGate bool
	s.withDB(func(ctx context.Context, q *dbgen.Queries) {
		partState, stateErr = q.RunGetPartState(ctx, dbgen.RunGetPartStateParams{
			TaskID: ad.taskID, PlanRev: int32(max(ad.planVersion, 1)), Part: ad.partKey,
		})
		if stateErr != nil || !coord.UnsubmittedPartState(partState) {
			return
		}
		if qs, err := q.HandoffListOpenPublicQuestions(ctx, ad.taskID); err == nil && len(qs) > 0 {
			hasPendingGate = true
		} else if cs, err := q.HandoffListOpenCriticalGates(ctx, ad.taskID); err == nil && len(cs) > 0 {
			hasPendingGate = true
		}
	})
	if stateErr != nil || hasPendingGate || !coord.UnsubmittedPartState(partState) {
		return coordinator.DispatchCompleted, ""
	}
	if ad.resumed {
		ctx, cancel := context.WithTimeout(context.Background(), coord.CleanupGitTimeout)
		empty := CoordinatorWorktrees().Empty(ctx, ad.repoPath, ad.worktreePath, ad.branch, ad.baseSHA)
		cancel()
		if !empty {
			return coordinator.DispatchCompleted, ""
		}
	}
	return coordinator.DispatchFailed, fmt.Sprintf("%s (состояние части: %s)", coord.ExitedWithoutSubmitMsg, partState)
}

func (s *DeskCoordinatorSupervisor) tryFallbackResumeWorktreeOnly(ad *ActiveDispatch, res coordinator.RunResult) bool {
	if ad == nil || !ad.resumed || ad.resumeMeta == nil || ad.resumeMeta.fallbackAttempted {
		return false
	}
	if strings.TrimSpace(ad.resumeMeta.resumeSessionID) == "" || !coord.IsFastFailedDispatch(res, coordinator.DispatchFailed, false, s.fastFailCleanupWindow()) {
		return false
	}
	meta := ad.resumeMeta
	meta.fallbackAttempted, meta.resumeSessionID = true, ""
	ad.logStream.Append(coordinator.StreamStderr, "stale provider session failed quickly; falling back to worktree-only resume")
	ctx, cancel := context.WithTimeout(context.Background(), coord.CleanupGitTimeout)
	defer cancel()
	gitStatus, _ := CoordinatorWorktrees().GitOutput(ctx, ad.worktreePath, "status", "--short")
	q := dbgen.New(s.app.DB)
	d := meta.dispatch
	d.ProviderSessionID = ""
	repo, err := s.ResolveDispatchRepo(d.Repo)
	if err != nil {
		return false
	}
	prompt, err := s.BuildResumePrompt(ctx, q, d, meta.prev, ad.taskID, ad.workRunID, ad.holder, ad.worktreePath, ad.branch, coord.ResolveDispatchBaseRef(d, repo.Branch), gitStatus, meta.operatorNote, false)
	if err != nil {
		return false
	}
	if ad.telemetry != nil {
		ad.telemetry.acc.CommitSegment()
	}
	proc, wd, err := s.startDispatchProcess(ad, managedDispatchSpec{
		dispatch: d, profile: meta.profile, binPath: meta.binPath, taskID: ad.taskID, workRunID: ad.workRunID,
		holder: ad.holder, repoPath: ad.repoPath, wtPath: ad.worktreePath, branch: ad.branch, baseSHA: ad.baseSHA,
		allowedPaths: resolveDispatchAllowedPaths(ctx, q, d, ad.taskID, ad.workRunID),
		prompt: prompt, resumeSessionID: "", resumed: true, logStream: ad.logStream,
	})
	if err != nil {
		return false
	}
	ad.swapRuntime(proc, wd)
	_ = crashdb.New(s.app.DB).CrashUpdateDispatchRunningProcess(ctx, crashdb.CrashUpdateDispatchRunningProcessParams{
		ID: ad.id, Pid: int32(proc.PID()), Pgid: int32(proc.PGID()),
	})
	wd.Start(context.Background())
	s.publishCoordinatorEvent("coordinator", ad.id)
	return true
}
