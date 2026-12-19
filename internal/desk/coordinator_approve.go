package desk

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
)

// Serialize capacity checks with Refresh and other approvals. Reserve the entire
// batch before calling the supervisor, which cannot be rolled back with SQL.
func (c *deskCoordinator) reserveDispatches(ctx context.Context, ids []int64, profileID string) ([]dbgen.CoordinatorDispatch, coordinator.RunnerProfile, error) {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()

	var rows []dbgen.CoordinatorDispatch
	var profile coordinator.RunnerProfile
	err := pgx.BeginFunc(ctx, c.app.db, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		settings, err := q.CoordinatorGetSettings(ctx)
		if err != nil {
			return err
		}
		c.mu.RLock()
		cfg, lookPath := c.runnersCfg, c.lookPath
		c.mu.RUnlock()
		if settings.DefaultProfile != "" {
			cfg.DefaultProfile = settings.DefaultProfile
		}
		resolvedID, resolved, ok := coordinator.ResolveProfile(cfg, profileID, lookPath)
		if !ok {
			return problem(fmt.Sprintf("Профиль CLI-агента %q не найден или отключён", profileID))
		}
		profile = resolved
		running, err := q.CoordinatorCountRunningDispatches(ctx)
		if err != nil {
			return err
		}
		if len(ids) > int(settings.MaxParallel-running) {
			return problem(fmt.Sprintf("Для %d задач недостаточно мест. Лимит max_parallel=%d, занято %d", len(ids), settings.MaxParallel, running))
		}
		for _, id := range ids {
			row, err := q.CoordinatorGetDispatchByID(ctx, id)
			if errors.Is(err, pgx.ErrNoRows) {
				return errDispatchNotFound
			}
			if err != nil {
				return err
			}
			approved, err := q.CoordinatorApproveDispatch(ctx, dbgen.CoordinatorApproveDispatchParams{
				ID: id, ProfileID: resolvedID, Holder: buildCoordinatorHolder(resolvedID, row.TaskKey, row.PartKey),
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return problem(fmt.Sprintf("Запуск #%d повторяется или уже не ожидает подтверждения", id))
			}
			if err != nil {
				return err
			}
			rows = append(rows, approved)
		}
		return nil
	})
	return rows, profile, err
}

// Once reserved, each ID needs a result even if the request was cancelled
// during launch. Never turn a failed status read into a whole-batch rejection.
func dispatchOutcome(ctx context.Context, q *dbgen.Queries, reserved dbgen.CoordinatorDispatch, accepted bool) CoordinatorDispatch {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	row, err := q.CoordinatorGetDispatchByID(ctx, reserved.ID)
	if err == nil && (accepted || row.Status != coordinator.DispatchQueued) {
		return mapDispatchRow(row)
	}
	logNonFatalErr("coordinator.dispatch_outcome", err)
	if !accepted {
		reserved.Status = coordinator.DispatchFailed
		reserved.ErrorMessage = "Запуск не состоялся"
		if err == nil {
			_, err = q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
				ID: reserved.ID, Status: reserved.Status, ErrorMessage: reserved.ErrorMessage,
			})
			logNonFatalErr("coordinator.finish_cancelled_dispatch", err)
		}
	}
	return mapDispatchRow(reserved)
}

func dispatchBatchNote(rows []CoordinatorDispatch) string {
	var started, queued int
	for _, row := range rows {
		switch row.Status {
		case coordinator.DispatchRunning, coordinator.DispatchCompleted, coordinator.DispatchStalled:
			started++
		case coordinator.DispatchQueued:
			queued++
		}
	}
	return fmt.Sprintf("Контур 3 (MWIS) запустил %d из %d задач. В очереди %d", started, len(rows), queued)
}
