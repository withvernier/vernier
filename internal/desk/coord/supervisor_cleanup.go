package coord

import (
	"context"
	"strings"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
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

// ReconcileOrphans interrupts abandoned dispatches before releasing their work runs.
func ReconcileOrphans(rCtx context.Context, q *dbgen.Queries, supervisor func() Supervisor, terminate func(context.Context, dbgen.CoordinatorDispatch), stopRun func(context.Context, dbgen.CoordinatorDispatch)) {
	active, err := q.CoordinatorListActiveDispatches(rCtx)
	if err != nil {
		return
	}
	checker, _ := supervisor().(interface{ HasActiveDispatch(int64) bool })
	for _, row := range active {
		if row.Status == coordinator.DispatchPendingConfirm || (checker != nil && checker.HasActiveDispatch(row.ID)) {
			continue
		}
		terminate(rCtx, row)
		_, _ = q.CoordinatorMarkDispatchInterruptedByRestart(rCtx, dbgen.CoordinatorMarkDispatchInterruptedByRestartParams{
			ID: row.ID, ExitCode: row.ExitCode,
			ErrorMessage: "остановлен при перезапуске vrn-desk (нет активного процесса)",
		})
		if row.WorkRunID > 0 {
			stopRun(rCtx, row)
		}
	}
}
