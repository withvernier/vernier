package coordination

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/pgops"
	"vernier/internal/schedule"
)

const (
	fleetReconcileTrigger  = "reconcile"
	fleetReconcileInterval = 30 * time.Second
	fleetRetryDelay        = 2 * time.Second
)

type fleetCapacityReader interface {
	CoordinatorGetSettings(context.Context) (dbgen.CoordinatorSetting, error)
	CoordinatorCountRunningDispatches(context.Context) (int32, error)
}

// Called under refreshMu. Avoid a full Git assessment when automatic
// dispatch is disabled or all slots (including manual runs) are occupied.
// SyncCompatible still owns admission and reads settings again after the slow schedule assessment.
func canReconcileFleet(ctx context.Context, q fleetCapacityReader, manualActive int32) (bool, error) {
	settings, err := q.CoordinatorGetSettings(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if settings.Mode != coordinator.ModeArmed || settings.PausedByBreaker ||
		(settings.WaveBudget > 0 && settings.WaveUsed >= settings.WaveBudget) {
		return false, nil
	}
	running, err := q.CoordinatorCountRunningDispatches(ctx)
	if err != nil {
		return false, err
	}
	return running+max(manualActive, 0) < settings.MaxParallel, nil
}

func (c *Engine) canReconcileFleet(ctx context.Context, q *dbgen.Queries) (bool, error) {
	ok, err := canReconcileFleet(ctx, q, 0)
	if err != nil || !ok {
		return ok, err
	}
	activeRuns := c.liveActiveRuns(ctx, nil)
	if len(activeRuns) == 0 {
		return true, nil
	}
	dispatches, err := q.CoordinatorListActiveDispatches(ctx)
	if err != nil {
		return false, err
	}
	manualCount := countManualActiveRuns(dispatches, activeRuns)
	if manualCount == 0 {
		return true, nil
	}
	return canReconcileFleet(ctx, q, manualCount)
}

func countManualActiveRuns(dispatches []dbgen.CoordinatorDispatch, reportActive []schedule.Active) int32 {
	if len(reportActive) == 0 {
		return 0
	}
	active := make([]CoordinatorDispatch, 0, len(dispatches))
	for _, row := range dispatches {
		switch row.Status {
		case coordinator.DispatchQueued, coordinator.DispatchRunning, coordinator.DispatchStalled:
			active = append(active, CoordinatorDispatch{
				TaskKey:   row.TaskKey,
				PartKey:   row.PartKey,
				Status:    row.Status,
				WorkRunID: row.WorkRunID,
			})
		}
	}
	return int32(len(BuildCoordinatorManualRuns(active, reportActive)))
}

type refreshOutcome struct {
	skipped    bool
	changed    bool
	rev        int64
	active     []schedule.Active
	dispatcher coord.Dispatcher
	launches   []coord.PendingDispatchLaunch
}

func (c *Engine) refreshLocked(ctx context.Context, triggerKind string) (refreshOutcome, error) {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	q := dbgen.New(c.app.DB)
	if triggerKind == fleetReconcileTrigger {
		ok, err := c.canReconcileFleet(ctx, q)
		if err != nil || !ok {
			return refreshOutcome{skipped: true}, err
		}
	}
	snap, report, err := c.BuildScheduleSnapshot(ctx)
	if err != nil {
		return refreshOutcome{}, err
	}
	if err := q.CoordinatorEnsureSettings(ctx); err != nil {
		return refreshOutcome{}, err
	}
	settings, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return refreshOutcome{}, err
	}
	taskByKey := make(map[string]schedule.Task, len(snap.Tasks))
	for _, t := range snap.Tasks {
		taskByKey[t.Key()] = t
	}
	compatible, err := collectDispatchCandidates(ctx, q, report.Compatible, snap.Tasks, taskByKey, c.app.Project)
	if err != nil {
		return refreshOutcome{}, err
	}
	activeDispatches, err := q.CoordinatorListActiveDispatches(ctx)
	if err != nil {
		return refreshOutcome{}, err
	}
	compatible, err = withoutReservedDispatchesWith(snap, compatible, activeDispatches)
	if err != nil {
		return refreshOutcome{}, err
	}
	keepKeys := make([]string, 0, len(compatible))
	for _, p := range compatible {
		keepKeys = append(keepKeys, p.Task+":"+p.Part)
	}
	if err := q.CoordinatorDeleteStalePending(ctx, keepKeys); err != nil {
		return refreshOutcome{}, err
	}
	dispatcher := c.Dispatcher()
	manualCount := countManualActiveRuns(activeDispatches, report.Active)
	changed, launches, err := dispatcher.SyncCompatibleDeferred(ctx, q, settings, compatible, taskByKey, triggerKind, snap.Rev, manualCount)
	if err != nil {
		return refreshOutcome{}, err
	}
	return refreshOutcome{
		changed:    changed,
		rev:        snap.Rev,
		active:     report.Active,
		dispatcher: dispatcher,
		launches:   launches,
	}, nil
}

// launchPendingDispatches starts previously reserved queued dispatches outside Engine.refreshMu.
func launchPendingDispatches(ctx context.Context, d coord.Dispatcher, q *dbgen.Queries, launches []coord.PendingDispatchLaunch) {
	for _, item := range launches {
		checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		current, err := q.CoordinatorGetDispatchByID(checkCtx, item.Row.ID)
		cancel()
		if err == nil && current.Status != coordinator.DispatchQueued {
			continue
		}
		pgops.LogNonFatalErrf(err, "coordinator.launch_pending.get_dispatch(id=%d)", item.Row.ID)
		d.StartViaSupervisor(ctx, q, d.Supervisor, item.Row, item.Profile, item.HasProfile)
	}
}

type fleetRefreshFunc func(context.Context, string, int64) (CoordinatorStatusResponse, error)

// Subscribe and recovery do not provide a replay barrier. Reconcile once at
// startup, then on dispatch transitions or silence. The timer belongs to the
// existing serial worker, so a long launch cannot accumulate a backlog of ticks.
func runFleetRefreshLoop(ctx context.Context, events <-chan StreamEvent, refresh fleetRefreshFunc) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	retry := fleetRetryDelay
	for ctx.Err() == nil {
		ev := StreamEvent{Kind: fleetReconcileTrigger}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case next, ok := <-events:
			if !ok {
				// A disconnected subscription must not stop active supervisors.
				events = nil
				continue
			}
			switch {
			case shouldCoordinatorReact(next.Kind):
				ev = drainReactEvents(events, next)
			case next.Kind == "coordinator" && next.Request > 0:
				// Refresh publishes a summary with no dispatch ID. Ignore that
				// echo to prevent a self-triggering refresh loop.
				ev = drainReactEvents(events, ev)
			default:
				continue
			}
		}
		if ctx.Err() != nil {
			return
		}
		window := coordinatorRefreshWindow
		if ev.Kind == fleetReconcileTrigger {
			// Recovery may require a second complete schedule assessment
			// before a resume can be claimed. Each Git probe remains bounded.
			window = 3 * coordinatorRefreshWindow
		}
		rCtx, cancel := context.WithTimeout(ctx, window)
		_, err := refresh(rCtx, ev.Kind, ev.Rev)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Warn(fmt.Sprintf("coordinator refresh error (%s rev=%d): %v", ev.Kind, ev.Rev, err))
			timer.Reset(retry)
			retry = min(retry*2, fleetReconcileInterval)
			continue
		}
		retry = fleetRetryDelay
		timer.Reset(fleetReconcileInterval)
	}
}

// A reservation can precede work_run registration or appear while Git is
// checking the snapshot. Pending suggestions do not reserve paths. A newer
// plan for the same task must reach SyncCompatible to supersede the old one.
func withoutReservedDispatches(ctx context.Context, q *dbgen.Queries, snap schedule.Snapshot, parts []schedule.Part) ([]schedule.Part, error) {
	if len(parts) == 0 {
		return parts, nil
	}
	rows, err := q.CoordinatorListActiveDispatches(ctx)
	if err != nil {
		return nil, err
	}
	return withoutReservedDispatchesWith(snap, parts, rows)
}

func withoutReservedDispatchesWith(snap schedule.Snapshot, parts []schedule.Part, rows []dbgen.CoordinatorDispatch) ([]schedule.Part, error) {
	if len(parts) == 0 {
		return parts, nil
	}
	blocked := make([]bool, len(parts))
	for _, row := range rows {
		if row.Status == coordinator.DispatchPendingConfirm {
			continue
		}
		paths, err := deskkit.DecodeRunPaths(row.Paths)
		if err != nil {
			return nil, err
		}
		for i, part := range parts {
			if blocked[i] || part.Repo != row.Repo || (row.TaskKey == part.Task && row.PlanVersion < part.Plan) {
				continue
			}
			if row.TaskKey == part.Task && row.PartKey == part.Part {
				blocked[i] = true
				continue
			}
			derived := snap.DerivedPathsFor(part.Repo, part.Branch)
			blocked[i] = len(schedule.NonDerivedOverlappingPaths(paths, part.Paths, derived)) > 0
		}
	}
	available := make([]schedule.Part, 0, len(parts))
	for i, part := range parts {
		if !blocked[i] {
			available = append(available, part)
		}
	}
	return available, nil
}
