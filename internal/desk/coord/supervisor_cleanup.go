package coord

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"syscall"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/pgops"
)

const (
	DefaultFastFailCleanupWindow = 30 * time.Second
	CleanupGitTimeout            = 10 * time.Second
	ExitedWithoutSubmitMsg       = "exited_without_submit: процесс завершился с кодом 0 без сдачи части (submit)"
)

// IsStartWorkRunPathConflict reports whether a startWorkRun error represents a
// normal scheduling/path/occupation conflict rather than a runner or
// infrastructure failure that should count toward the circuit breaker.
func IsStartWorkRunPathConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	if msg == "" {
		return false
	}
	return (strings.Contains(msg, "путь") && strings.Contains(msg, "занят")) ||
		strings.Contains(msg, "занят активным запуском") ||
		strings.Contains(msg, "занята активным запуском") ||
		strings.Contains(msg, "уже заняты") ||
		strings.Contains(msg, "пересечение с ")
}

// preLaunchStatus classifies a pre-launch failure into a terminal dispatch status.
// Transient scheduling/path/revision conflicts and disk exhaustion (ENOSPC) are
// recorded as stopped so they do not burn part_retry_cap, while launch timeouts,
// cancellations, and real CLI/environment failures remain failed.
func preLaunchStatus(cause error) string {
	if cause == nil {
		return coordinator.DispatchFailed
	}
	if errors.Is(cause, context.DeadlineExceeded) || errors.Is(cause, context.Canceled) {
		return coordinator.DispatchFailed
	}
	if errors.Is(cause, deskkit.Stale) || IsStartWorkRunPathConflict(cause) ||
		errors.Is(cause, syscall.ENOSPC) || strings.Contains(strings.ToLower(cause.Error()), "no space left on device") {
		return coordinator.DispatchStopped
	}
	return coordinator.DispatchFailed
}

// CleanupFastFailure preserves resumed worktrees and any local changes.
func (w Worktrees) CleanupFastFailure(res coordinator.RunResult, status string, maxTimedOut, resumed bool, window time.Duration, repoPath, worktreePath, branch, baseSHA string) bool {
	if resumed || !IsFastFailedDispatch(res, status, maxTimedOut, window) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), CleanupGitTimeout)
	defer cancel()
	if !w.Empty(ctx, repoPath, worktreePath, branch, baseSHA) {
		return false
	}
	w.Runtime.Cleanup(repoPath, worktreePath, branch)
	return true
}

func IsFastFailedDispatch(res coordinator.RunResult, status string, maxTimedOut bool, window time.Duration) bool {
	if status != coordinator.DispatchFailed || maxTimedOut || res.Stopped || res.ExitCode == 0 {
		return false
	}
	if window <= 0 {
		window = DefaultFastFailCleanupWindow
	}
	if !res.StartedAt.IsZero() && !res.EndedAt.IsZero() {
		if res.EndedAt.Sub(res.StartedAt) > window {
			return false
		}
	}
	return true
}

type orphanTelemetryRecorder interface {
	RecordOrphanInterrupted(ctx context.Context, d coordinator.Dispatch, errMsg string)
}

// ReconcileOrphans interrupts abandoned dispatches before releasing their work runs.
func ReconcileOrphans(rCtx context.Context, q *dbgen.Queries, supervisor func() Supervisor, terminate func(context.Context, dbgen.CoordinatorDispatch), stopRun func(context.Context, dbgen.CoordinatorDispatch)) {
	ReconcileOrphansWithTelemetry(rCtx, q, supervisor, terminate, stopRun, nil)
}

// ReconcileOrphansWithTelemetry interrupts abandoned dispatches, records interrupted telemetry,
// and closes orphaned open work_run rows left behind by terminal dispatches.
func ReconcileOrphansWithTelemetry(
	rCtx context.Context, q *dbgen.Queries, supervisor func() Supervisor,
	terminate func(context.Context, dbgen.CoordinatorDispatch),
	stopRun func(context.Context, dbgen.CoordinatorDispatch),
	onInterrupted func(context.Context, dbgen.CoordinatorDispatch, string),
) {
	if q == nil {
		return
	}
	var sup Supervisor
	if supervisor != nil {
		sup = supervisor()
	}
	checker, _ := sup.(interface{ HasActiveDispatch(int64) bool })
	recorder, _ := sup.(orphanTelemetryRecorder)
	stoppedRuns := make(map[int64]struct{})
	const interruptMsg = "остановлен при перезапуске vrn-desk (нет активного процесса)"
	active, err := q.CoordinatorListActiveDispatches(rCtx)
	if err != nil {
		pgops.LogNonFatalErr("coord.reconcile_orphans.list_active", err, context.Canceled)
	}
	for _, row := range active {
		if row.Status == coordinator.DispatchPendingConfirm || (checker != nil && checker.HasActiveDispatch(row.ID)) {
			continue
		}
		if terminate != nil {
			terminate(rCtx, row)
		}
		_, markErr := q.CoordinatorMarkDispatchInterruptedByRestart(rCtx, dbgen.CoordinatorMarkDispatchInterruptedByRestartParams{
			ID: row.ID, ExitCode: row.ExitCode,
			ErrorMessage: interruptMsg,
		})
		pgops.LogNonFatalErrf(markErr, "coord.reconcile_orphans.mark_interrupted(id=%d)", row.ID)
		recordOrphanInterruptedTelemetry(rCtx, q, recorder, onInterrupted, row, interruptMsg)
		if row.WorkRunID > 0 {
			stoppedRuns[row.WorkRunID] = struct{}{}
			if stopRun != nil {
				stopRun(rCtx, row)
			}
		}
	}
	terminal, err := q.CoordinatorListTerminalDispatchesWithOpenWorkRun(rCtx)
	if err != nil {
		pgops.LogNonFatalErr("coord.reconcile_orphans.list_terminal_open_runs", err, context.Canceled)
		return
	}
	for _, row := range terminal {
		if row.WorkRunID <= 0 || (checker != nil && checker.HasActiveDispatch(row.ID)) {
			continue
		}
		if _, already := stoppedRuns[row.WorkRunID]; already {
			continue
		}
		stoppedRuns[row.WorkRunID] = struct{}{}
		if stopRun != nil {
			stopRun(rCtx, dbgen.CoordinatorDispatch{
				ID:        row.ID,
				TaskID:    row.TaskID,
				TaskKey:   row.TaskKey,
				PartKey:   row.PartKey,
				Holder:    row.Holder,
				Status:    row.Status,
				WorkRunID: row.WorkRunID,
			})
		}
	}
}

func recordOrphanInterruptedTelemetry(
	ctx context.Context, q *dbgen.Queries, recorder orphanTelemetryRecorder,
	onInterrupted func(context.Context, dbgen.CoordinatorDispatch, string),
	row dbgen.CoordinatorDispatch, errMsg string,
) {
	if onInterrupted != nil {
		onInterrupted(ctx, row, errMsg)
		return
	}
	if recorder != nil {
		recorder.RecordOrphanInterrupted(ctx, MapDispatchRow(row, pgops.LogNonFatalErr), errMsg)
		return
	}
	if q == nil || row.ID <= 0 {
		return
	}
	var durMS int64
	if row.StartedAt != nil && !row.StartedAt.IsZero() {
		durMS = max(time.Since(*row.StartedAt).Milliseconds(), 0)
	}
	_, telErr := q.ZoneInsertTelemetry(ctx, dbgen.ZoneInsertTelemetryParams{
		RunID:           max(row.WorkRunID, 0),
		TaskID:          strings.TrimSpace(row.TaskKey),
		Part:            strings.TrimSpace(row.PartKey),
		Model:           strings.TrimSpace(row.ProfileID),
		DurationMs:      durMS,
		DispatchID:      row.ID,
		RunnerProfile:   strings.TrimSpace(row.ProfileID),
		Status:          coordinator.DispatchStopped,
		ActorKind:       "worker",
		TelemetryStatus: "interrupted",
		Ledger:          json.RawMessage(`{}`),
	})
	pgops.LogNonFatalErrf(telErr, "coord.reconcile_orphans.insert_telemetry(dispatch=%d)", row.ID)
}
