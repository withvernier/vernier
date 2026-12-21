package coord

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

var ErrDispatchNotFound = errors.New("запуск координатора не найден")

// Reserve approves the entire batch in the caller's transaction.
func (c Dispatcher) Reserve(ctx context.Context, q *dbgen.Queries, ids []int64, profileID string) ([]dbgen.CoordinatorDispatch, coordinator.RunnerProfile, error) {
	var rows []dbgen.CoordinatorDispatch
	var profile coordinator.RunnerProfile
	settings, err := q.CoordinatorGetSettings(ctx)
	if err != nil {
		return nil, profile, err
	}
	cfg, lookPath := c.Runners, c.lookPathFn()
	if settings.DefaultProfile != "" {
		cfg.DefaultProfile = settings.DefaultProfile
	}
	resolvedID, resolved, ok := coordinator.ResolveProfile(cfg, profileID, lookPath)
	if !ok {
		return nil, profile, deskkit.Problem(fmt.Sprintf("Профиль CLI-агента %q не найден или отключён", profileID))
	}
	profile = resolved
	running, err := q.CoordinatorCountRunningDispatches(ctx)
	if err != nil {
		return nil, profile, err
	}
	if len(ids) > int(settings.MaxParallel-running) {
		return nil, profile, deskkit.Problem(fmt.Sprintf("Для %d %s недостаточно мест. Лимит max_parallel=%d, занято %d", len(ids), pluralRu(len(ids), "задачи", "задач", "задач"), settings.MaxParallel, running))
	}
	for _, id := range ids {
		row, err := q.CoordinatorGetDispatchByID(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, profile, ErrDispatchNotFound
		}
		if err != nil {
			return nil, profile, err
		}
		approved, err := q.CoordinatorApproveDispatch(ctx, dbgen.CoordinatorApproveDispatchParams{
			ID: id, ProfileID: resolvedID, Holder: Holder(resolvedID, row.TaskKey, row.PartKey),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, profile, deskkit.Problem(fmt.Sprintf("Запуск #%d повторяется или уже не ожидает подтверждения", id))
		}
		if err != nil {
			return nil, profile, err
		}
		rows = append(rows, approved)
	}

	return rows, profile, nil
}

// Once reserved, each ID needs a result even if the request was cancelled
// during launch. Never turn a failed status read into a whole-batch rejection.
func (c Dispatcher) Outcome(ctx context.Context, q *dbgen.Queries, reserved dbgen.CoordinatorDispatch, accepted bool) coordinator.Dispatch {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	row, err := q.CoordinatorGetDispatchByID(ctx, reserved.ID)
	if err == nil && (accepted || row.Status != coordinator.DispatchQueued) {
		return MapDispatchRow(row, c.reportErr)
	}
	c.reportErr("coordinator.dispatch_outcome", err)
	if !accepted {
		reserved.Status = coordinator.DispatchFailed
		reserved.ErrorMessage = "Запуск не состоялся"
		if err == nil {
			_, err = q.CoordinatorFinishDispatch(ctx, dbgen.CoordinatorFinishDispatchParams{
				ID: reserved.ID, Status: reserved.Status, ErrorMessage: reserved.ErrorMessage,
			})
			c.reportErr("coordinator.finish_cancelled_dispatch", err)
		}
	}
	return MapDispatchRow(reserved, c.reportErr)
}

func DispatchBatchNote(rows []coordinator.Dispatch) string {
	var started, queued int
	for _, row := range rows {
		switch row.Status {
		case coordinator.DispatchRunning, coordinator.DispatchCompleted, coordinator.DispatchStalled:
			started++
		case coordinator.DispatchQueued:
			queued++
		}
	}
	return fmt.Sprintf("Контур 3 (MWIS) запустил %d из %d %s. В очереди %d", started, len(rows), pluralRu(len(rows), "задачи", "задач", "задач"), queued)
}

func pluralRu(n int, one, few, many string) string {
	if n < 0 {
		n = -n
	}
	if mod100 := n % 100; mod100 >= 11 && mod100 <= 14 {
		return many
	}
	switch n % 10 {
	case 1:
		return one
	case 2, 3, 4:
		return few
	default:
		return many
	}
}
