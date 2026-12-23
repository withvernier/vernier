package coordination

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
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
// dispatch is disabled or all slots are occupied. SyncCompatible still owns
// admission and reads settings again after the slow schedule assessment.
func canReconcileFleet(ctx context.Context, q fleetCapacityReader) (bool, error) {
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
	return err == nil && running < settings.MaxParallel, err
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
			log.Printf("coordinator refresh error (%s rev=%d): %v", ev.Kind, ev.Rev, err)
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
