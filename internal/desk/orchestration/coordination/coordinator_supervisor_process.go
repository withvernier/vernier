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

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/pgops"
)

const (
	defaultStallGrace = 2 * time.Minute
	minStallGrace     = 2 * time.Second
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
	stallTimedOut              atomic.Bool
	stallMu                    sync.Mutex
	stallTimer                 *time.Timer
	stallEpoch                 uint64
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

func (ad *ActiveDispatch) isRotStopping() bool {
	if ad == nil {
		return false
	}
	ad.rotMu.Lock()
	defer ad.rotMu.Unlock()
	return ad.rotAborted || ad.compactPending
}

func (ad *ActiveDispatch) armStallGrace(grace time.Duration, onExpire func()) {
	if ad == nil || grace <= 0 || onExpire == nil {
		return
	}
	ad.stallMu.Lock()
	defer ad.stallMu.Unlock()
	if ad.stallTimer != nil {
		ad.stallTimer.Stop()
	}
	ad.stallEpoch++
	epoch := ad.stallEpoch
	ad.stallTimer = time.AfterFunc(grace, func() {
		ad.stallMu.Lock()
		if ad.stallEpoch != epoch {
			ad.stallMu.Unlock()
			return
		}
		ad.stallTimer = nil
		ad.stallMu.Unlock()
		onExpire()
	})
}

func (ad *ActiveDispatch) cancelStallGrace() {
	if ad == nil {
		return
	}
	ad.stallMu.Lock()
	ad.stallEpoch++
	if ad.stallTimer != nil {
		ad.stallTimer.Stop()
		ad.stallTimer = nil
	}
	ad.stallMu.Unlock()
}

func resolveStallGrace(idleTimeout, maxDuration time.Duration) time.Duration {
	if idleTimeout <= 0 {
		return 0
	}
	grace := max(min(idleTimeout, defaultStallGrace), minStallGrace)
	if maxDuration > 0 && idleTimeout < maxDuration {
		grace = min(grace, maxDuration-idleTimeout)
	}
	return grace
}

func (s *DeskCoordinatorSupervisor) handleStallGraceExpired(ad *ActiveDispatch, dispatchID int64, logStream *coord.DispatchLogStream, grace time.Duration) {
	if ad == nil || ad.stopRequested.Load() || ad.maxTimedOut.Load() || ad.isRotStopping() {
		return
	}
	if wd := ad.currentWatchdog(); wd != nil && !wd.IsStalled() {
		return
	}
	if !ad.stallTimedOut.CompareAndSwap(false, true) {
		return
	}
	if logStream != nil {
		logStream.Append(coordinator.StreamStderr, fmt.Sprintf("stall grace exceeded (%s after stall); stopping process group to release slot", grace.Round(time.Second)))
	}
	if proc := ad.currentProc(); proc != nil {
		pgops.LogNonFatalErrf(proc.Stop(context.Background(), s.stopGrace), "supervisor.stall_grace.stop_process(dispatch=%d)", dispatchID)
	}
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
	stallGrace := resolveStallGrace(idleTimeout, maxDuration)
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
		OnStalled: func(_ time.Duration) {
			s.markDispatchStalled(d.ID)
			ad.armStallGrace(stallGrace, func() {
				s.handleStallGraceExpired(ad, d.ID, spec.logStream, stallGrace)
			})
		},
		OnResumed: func() {
			ad.cancelStallGrace()
			touchActivity(true)
			s.publishCoordinatorEvent("coordinator", d.ID)
		},
		OnMaxDuration: func(elapsed time.Duration) {
			ad.cancelStallGrace()
			ad.maxTimedOut.Store(true)
			spec.logStream.Append(coordinator.StreamStderr, fmt.Sprintf("max runtime exceeded (%s); stopping process group", elapsed.Round(time.Second)))
			if proc := ad.currentProc(); proc != nil {
				pgops.LogNonFatalErrf(proc.Stop(context.Background(), s.stopGrace), "supervisor.max_duration.stop_process(dispatch=%d)", d.ID)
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
		pgops.LogNonFatalErrf(ad.proc.Stop(context.Background(), s.stopGrace), "supervisor.activate.stop_process(dispatch=%d)", ad.id)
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
		ad.cancelStallGrace()
		if wd := ad.currentWatchdog(); wd != nil {
			wd.Stop()
		}
		if ad.stopRequested.Load() || ad.maxTimedOut.Load() || ad.stallTimedOut.Load() {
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
	stallTimedOut := ad.stallTimedOut.Load()
	rotAborted, rotDec := ad.rotAbortState()
	exitCode32 := int32(res.ExitCode)
	status, errMsg := classifyDispatchOutcome(res, wasStopped, maxTimedOut, stallTimedOut)
	if !wasStopped && rotAborted {
		status = coordinator.DispatchFailed
		errMsg = formatThrashingAbortMessage(rotDec)
	}
	if !wasStopped {
		if status == coordinator.DispatchCompleted {
			status, errMsg = s.verifyExitZeroOutcome(ad)
		}
		s.cleanupDispatchFastFailure(ad, res, status, maxTimedOut || stallTimedOut)
		s.finishDispatchState(ad.id, status, &exitCode32, errMsg)
		if status == coordinator.DispatchCompleted {
			s.breaker.RecordSuccess()
		} else if status == coordinator.DispatchFailed {
			s.breaker.RecordFailure(errors.New(errMsg))
		}
	}
	s.FinalizeDispatchTelemetry(ad, res, status, errMsg)
	eventKind := "coordinator"
	if status == coordinator.DispatchFailed {
		eventKind = "dispatch_failed"
	}
	s.publishCoordinatorEvent(eventKind, ad.id)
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
	s.updateRunningDispatchProcess(ctx, ad.id, proc, "auto_compact")
	wd.Start(context.Background())
	s.publishCoordinatorEvent("coordinator", ad.id)
	return true
}

func classifyDispatchOutcome(res coordinator.RunResult, wasStopped, maxTimedOut, stallTimedOut bool) (status, errMsg string) {
	switch {
	case wasStopped:
		return coordinator.DispatchStopped, "Остановлено оператором"
	case maxTimedOut:
		return coordinator.DispatchFailed, "Превышено максимальное время выполнения (max_runtime)"
	case stallTimedOut:
		return coordinator.DispatchFailed, "Превышено время ожидания зависшего запуска (stall_grace); слот освобождён"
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
	ad.cancelStallGrace()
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
			pgops.LogNonFatalErrf(s.StopDispatch(ctx, dispatchID), "supervisor.shutdown.stop_dispatch(id=%d)", dispatchID)
			s.markDispatchInterruptedByRestart(dispatchID, "остановлен при завершении работы vrn-desk")
		})
	}
	wg.Wait()
	s.logs.CloseAll()
	if s.worktreePool != nil {
		s.worktreePool.Drain("")
	}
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
		prompt:       prompt, resumeSessionID: "", resumed: true, logStream: ad.logStream,
	})
	if err != nil {
		return false
	}
	ad.swapRuntime(proc, wd)
	s.updateRunningDispatchProcess(ctx, ad.id, proc, "fallback_resume")
	wd.Start(context.Background())
	s.publishCoordinatorEvent("coordinator", ad.id)
	return true
}
