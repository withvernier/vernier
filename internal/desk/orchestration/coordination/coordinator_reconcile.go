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
	return syncDeferredOutcome(
		ctx, c.Dispatcher(), q, settings, compatible, taskByKey,
		triggerKind, snap.Rev, report.Active, activeDispatches,
	)
}

func syncDeferredOutcome(
	ctx context.Context, dispatcher coord.Dispatcher, q *dbgen.Queries, settings dbgen.CoordinatorSetting,
	compatible []schedule.Part, taskByKey map[string]schedule.Task, triggerKind string, rev int64,
	reportActive []schedule.Active, activeDispatches []dbgen.CoordinatorDispatch,
) (refreshOutcome, error) {
	manualCount := countManualActiveRuns(activeDispatches, reportActive)
	changed, launches, err := dispatcher.SyncCompatibleDeferred(ctx, q, settings, compatible, taskByKey, triggerKind, rev, manualCount)
	return refreshOutcome{
		changed:    changed,
		rev:        rev,
		active:     reportActive,
		dispatcher: dispatcher,
		launches:   launches,
	}, err
}

func (c *Engine) refreshWith(
	ctx context.Context, q *dbgen.Queries, triggerKind string,
	runLocked func(context.Context, string) (refreshOutcome, error),
) (CoordinatorStatusResponse, error) {
	out, err := runLocked(ctx, triggerKind)
	if len(out.launches) > 0 {
		launchPendingDispatches(ctx, out.dispatcher, q, out.launches)
	}
	if out.changed && c.app != nil {
		c.app.PublishEvent(StreamEvent{Rev: out.rev, Kind: "coordinator", Private: true})
	}
	if err != nil || out.skipped {
		return CoordinatorStatusResponse{}, err
	}
	return c.status(ctx, out.active, true)
}

// launchPendingDispatches starts previously reserved queued dispatches outside Engine.refreshMu.
// When ctx is explicitly canceled, reserved queued dispatches are finalized as stopped so they
// do not leak queued slots or burn part_retry_cap.
func launchPendingDispatches(ctx context.Context, d coord.Dispatcher, q *dbgen.Queries, launches []coord.PendingDispatchLaunch) {
	for _, item := range launches {
		checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		current, err := q.CoordinatorGetDispatchByID(checkCtx, item.Row.ID)
		cancel()
		if err == nil && current.Status != coordinator.DispatchQueued {
			continue
		}
		pgops.LogNonFatalErrf(err, "coordinator.launch_pending.get_dispatch(id=%d)", item.Row.ID)
		if errors.Is(ctx.Err(), context.Canceled) {
			finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_, finErr := q.CoordinatorFinishDispatch(finishCtx, dbgen.CoordinatorFinishDispatchParams{
				ID:           item.Row.ID,
				Status:       coordinator.DispatchStopped,
				ErrorMessage: "запуск отменён до старта процесса: " + ctx.Err().Error(),
			})
			finishCancel()
			pgops.LogNonFatalErrf(finErr, "coordinator.launch_pending.finish_canceled(id=%d)", item.Row.ID)
			continue
		}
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
