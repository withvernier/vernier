package desk

import (
	"context"
	"strings"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
)

const (
	defaultFastFailCleanupWindow = 30 * time.Second
	coordCleanupGitTimeout       = 10 * time.Second
	coordinatorPartRetryCap      = 2
	exitedWithoutSubmitMsg       = "exited_without_submit: процесс завершился с кодом 0 без сдачи части (submit)"
)

// WithSupervisorFastFailWindow overrides the runtime threshold for treating a
// non-zero CLI exit without commits or working tree edits as a fast failure
// whose empty coord/* worktree and branch are cleaned up automatically.
func WithSupervisorFastFailWindow(window time.Duration) CoordinatorSupervisorOption {
	return func(s *DeskCoordinatorSupervisor) {
		if window > 0 {
			s.fastFailWindow = window
		}
	}
}

func (s *DeskCoordinatorSupervisor) fastFailCleanupWindow() time.Duration {
	if s != nil && s.fastFailWindow > 0 {
		return s.fastFailWindow
	}
	return defaultFastFailCleanupWindow
}

// isStartWorkRunPathConflict reports whether a startWorkRun error represents a
// normal scheduling/path/occupation conflict rather than a runner or
// infrastructure failure that should count toward the circuit breaker.
func isStartWorkRunPathConflict(err error) bool {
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

func (s *DeskCoordinatorSupervisor) maybeCleanupFastFailedWorktree(
	ad *activeDispatch, res coordinator.RunResult, status string, maxTimedOut bool,
) bool {
	if ad == nil || ad.resumed || !isFastFailedDispatch(res, status, maxTimedOut, s.fastFailCleanupWindow()) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), coordCleanupGitTimeout)
	defer cancel()
	if !isCoordinatorWorktreeEmpty(ctx, ad.repoPath, ad.worktreePath, ad.branch, ad.baseSHA) {
		return false
	}
	cleanupRunnerWorktree(ad.repoPath, ad.worktreePath, ad.branch)
	return true
}

func isFastFailedDispatch(res coordinator.RunResult, status string, maxTimedOut bool, window time.Duration) bool {
	if status != coordinator.DispatchFailed || maxTimedOut || res.Stopped || res.ExitCode == 0 {
		return false
	}
	if window <= 0 {
		window = defaultFastFailCleanupWindow
	}
	if !res.StartedAt.IsZero() && !res.EndedAt.IsZero() {
		if res.EndedAt.Sub(res.StartedAt) > window {
			return false
		}
	}
	return true
}

func (c *deskCoordinator) reconcileOrphanedDispatches(ctx context.Context) {
	if c.app.db == nil {
		return
	}
	rCtx, cancel := context.WithTimeout(ctx, coordinatorRefreshWindow)
	defer cancel()
	q := dbgen.New(c.app.db)
	active, err := q.CoordinatorListActiveDispatches(rCtx)
	if err != nil {
		return
	}
	checker, _ := c.resolveSupervisor().(interface{ HasActiveDispatch(int64) bool })
	for _, row := range active {
		if row.Status == coordinator.DispatchPendingConfirm || (checker != nil && checker.HasActiveDispatch(row.ID)) {
			continue
		}
		terminateOrphanDispatchProcessGroup(rCtx, row)
		_, _ = q.CoordinatorMarkDispatchInterruptedByRestart(rCtx, dbgen.CoordinatorMarkDispatchInterruptedByRestartParams{
			ID: row.ID, ExitCode: row.ExitCode,
			ErrorMessage: "остановлен при перезапуске vrn-desk (нет активного процесса)",
		})
		if row.WorkRunID > 0 {
			if taskID, err := (&DeskCoordinatorSupervisor{app: c.app}).resolveDispatchTaskID(rCtx, mapDispatchRow(row)); err == nil {
				c.app.stopRunnerWorkRunBestEffort(taskID, row.WorkRunID, row.Holder)
			}
		}
	}
}
