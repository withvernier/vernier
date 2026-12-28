package coordination

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/crashdb"
	"vernier/internal/desk/pgops"
)

func (s *DeskCoordinatorSupervisor) finishDispatchState(dispatchID int64, status string, exitCode *int32, errMsg string) {
	s.withDB(func(ctx context.Context, q *dbgen.Queries) {
		_, err := q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
			ID: dispatchID, Status: status, ExitCode: exitCode, ErrorMessage: errMsg,
		})
		pgops.LogNonFatalErrf(err, "supervisor.finish_dispatch(id=%d status=%s)", dispatchID, status)
	})
}

func (s *DeskCoordinatorSupervisor) markDispatchInterruptedByRestart(dispatchID int64, errMsg string) {
	s.withDB(func(dbCtx context.Context, q *dbgen.Queries) {
		_, err := q.CoordinatorMarkDispatchInterruptedByRestart(dbCtx, dbgen.CoordinatorMarkDispatchInterruptedByRestartParams{
			ID: dispatchID, ErrorMessage: errMsg,
		})
		pgops.LogNonFatalErrf(err, "supervisor.shutdown.mark_interrupted(id=%d)", dispatchID)
	})
}

func (s *DeskCoordinatorSupervisor) updateRunningDispatchProcess(ctx context.Context, dispatchID int64, proc *coordinator.ManagedProcess, stage string) {
	if s == nil || s.app == nil || s.app.DB == nil || proc == nil {
		return
	}
	err := crashdb.New(s.app.DB).CrashUpdateDispatchRunningProcess(ctx, crashdb.CrashUpdateDispatchRunningProcessParams{
		ID: dispatchID, Pid: int32(proc.PID()), Pgid: int32(proc.PGID()),
	})
	pgops.LogNonFatalErrf(err, "supervisor.%s.update_running_process(id=%d)", stage, dispatchID)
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
		var err error
		ids, err = q.CoordinatorListOpenWorkRunsByTaskPartHolder(ctx, dbgen.CoordinatorListOpenWorkRunsByTaskPartHolderParams{
			TaskID: ad.taskID, Part: ad.partKey, Holder: ad.holder,
		})
		pgops.LogNonFatalErrf(err, "supervisor.list_open_work_runs(dispatch=%d)", ad.id)
	})
	for _, id := range ids {
		if id > 0 && id != ad.workRunID {
			s.app.StopRunnerWorkRunBestEffort(ad.taskID, id, ad.holder)
		}
	}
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
		pgops.LogNonFatalErr("supervisor.breaker_trip.ensure_settings", q.CoordinatorEnsureSettings(ctx))
		_, err := q.CoordinatorSetPausedByBreaker(ctx, reason)
		pgops.LogNonFatalErr("supervisor.breaker_trip.set_paused", err)
		s.publishCoordinatorEvent("breaker_tripped", 0)
	})
}

func (s *DeskCoordinatorSupervisor) handleBreakerRecover(_ string) {
	if s == nil {
		return
	}
	s.publishCoordinatorEvent("coordinator", 0)
}

// BreakerBackoffRemaining returns the active transient 504/429 backoff duration, if any.
func (s *DeskCoordinatorSupervisor) BreakerBackoffRemaining() time.Duration {
	if s == nil || s.breaker == nil {
		return 0
	}
	return s.breaker.RetryAfter()
}

// BreakerSnapshot returns the classified FailFastBreaker diagnostic snapshot.
func (s *DeskCoordinatorSupervisor) BreakerSnapshot() coordinator.BreakerSnapshot {
	if s == nil || s.breaker == nil {
		return coordinator.BreakerSnapshot{}
	}
	return s.breaker.Snapshot()
}

func (s *DeskCoordinatorSupervisor) markDispatchStalled(dispatchID int64) {
	s.withDB(func(ctx context.Context, q *dbgen.Queries) {
		if _, err := q.CoordinatorMarkDispatchStalled(ctx, dispatchID); err == nil {
			s.publishCoordinatorEvent("dispatch_stalled", dispatchID)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			pgops.LogNonFatalErrf(err, "supervisor.mark_dispatch_stalled(id=%d)", dispatchID)
		}
	})
}

func (s *DeskCoordinatorSupervisor) touchDispatchActivity(dispatchID int64) {
	s.withDB(func(ctx context.Context, q *dbgen.Queries) {
		pgops.LogNonFatalErrf(q.CoordinatorTouchDispatchActivity(ctx, dispatchID), "supervisor.touch_dispatch_activity(id=%d)", dispatchID)
	})
}

func (s *DeskCoordinatorSupervisor) publishCoordinatorEvent(kind string, dispatchID int64) {
	if s.app == nil {
		return
	}
	if kind == "coordinator_log" {
		rev := s.app.LastObservedRev()
		s.app.PublishEvent(StreamEvent{Rev: rev, Kind: kind, Request: dispatchID, Private: true})
		return
	}
	var rev int64
	s.withDB(func(ctx context.Context, q *dbgen.Queries) {
		var err error
		rev, err = q.GetDeskRev(ctx)
		pgops.LogNonFatalErr("supervisor.publish_event.get_desk_rev", err)
	})
	s.app.PublishEvent(StreamEvent{Rev: rev, Kind: kind, Request: dispatchID, Private: true})
}

func (s *DeskCoordinatorSupervisor) resolveWatchdogTimeouts(profile coordinator.RunnerProfile) (time.Duration, time.Duration) {
	coordEng := s.app.CoordinatorEngine()
	coordEng.mu.RLock()
	cfg := coordEng.coordCfg
	coordEng.mu.RUnlock()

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
		err := q.CoordinatorSetDispatchSessionID(ctx, dbgen.CoordinatorSetDispatchSessionIDParams{
			ID: dispatchID, ProviderSessionID: sid,
		})
		pgops.LogNonFatalErrf(err, "supervisor.set_dispatch_session_id(id=%d)", dispatchID)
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
		if stateErr != nil {
			pgops.LogNonFatalErrf(stateErr, "supervisor.verify_exit_zero.get_part_state(dispatch=%d)", ad.id)
			return
		}
		if !coord.UnsubmittedPartState(partState) {
			return
		}
		if qs, err := q.HandoffListOpenPublicQuestions(ctx, ad.taskID); err == nil && len(qs) > 0 {
			hasPendingGate = true
		} else {
			pgops.LogNonFatalErrf(err, "supervisor.verify_exit_zero.list_questions(dispatch=%d)", ad.id)
			if cs, cErr := q.HandoffListOpenCriticalGates(ctx, ad.taskID); cErr == nil && len(cs) > 0 {
				hasPendingGate = true
			} else {
				pgops.LogNonFatalErrf(cErr, "supervisor.verify_exit_zero.list_critical_gates(dispatch=%d)", ad.id)
			}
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
