package coordination

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/pgops"
	"vernier/internal/schedule"
)

const defaultRetryBatchLimit = 5

// RetryFailedBatch retries up to limit failed/stopped/stalled/skipped dispatches
// belonging to open results_due tasks with unfinished parts in the current
// schedule snapshot. Each retry is launched via Engine.retryDispatch
// (StartViaSupervisor) so no zombie queued rows are left behind.
func (c *Engine) RetryFailedBatch(ctx context.Context, target string, limit int) ([]CoordinatorDispatch, error) {
	if c == nil || c.app == nil || c.app.DB == nil {
		return nil, errors.New("база данных не инициализирована")
	}
	if limit <= 0 {
		limit = defaultRetryBatchLimit
	}
	q := dbgen.New(c.app.DB)
	candidates, err := loadRetryBatchCandidates(ctx, q, strings.TrimSpace(target), limit)
	if err != nil || len(candidates) == 0 {
		return nil, err
	}
	snap, err := c.LoadScheduleSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	activeDispatches, err := q.CoordinatorListActiveDispatches(ctx)
	if err != nil {
		return nil, err
	}
	_, _, activeRuns, _ := schedule.CollectActiveRuns(snap.Tasks)
	busyParts := busyRetryDispatchParts(activeDispatches)
	projectKey := strings.TrimSpace(c.app.Project)

	seen := make(map[[2]string]bool, len(candidates))
	retried := make([]CoordinatorDispatch, 0, min(limit, len(candidates)))
	for _, row := range candidates {
		if len(retried) >= limit {
			break
		}
		partKey, ok := retryBatchEligiblePart(snap, row, projectKey, activeRuns, busyParts, seen)
		if !ok {
			continue
		}
		seen[partKey] = true
		created, retryErr := c.retryDispatch(ctx, row.ID, "")
		if retryErr != nil {
			pgops.LogNonFatalErrf(retryErr, "coordinator.retry_batch.retry_dispatch(id=%d)", row.ID)
			continue
		}
		retried = append(retried, created)
	}
	return retried, nil
}

func loadRetryBatchCandidates(ctx context.Context, q *dbgen.Queries, target string, limit int) ([]dbgen.CoordinatorDispatch, error) {
	if id, err := strconv.ParseInt(target, 10, 64); target != "" && err == nil && id > 0 {
		row, getErr := q.CoordinatorGetDispatchByID(ctx, id)
		if errors.Is(getErr, pgx.ErrNoRows) {
			return nil, nil
		}
		if getErr != nil {
			return nil, getErr
		}
		if !isRetryableBatchStatus(row.Status) {
			return nil, nil
		}
		return []dbgen.CoordinatorDispatch{row}, nil
	}
	scanLimit := max(int32(limit*8), coordinatorListLimit)
	rows, err := q.CoordinatorListDispatches(ctx, scanLimit)
	if err != nil {
		return nil, err
	}
	out := make([]dbgen.CoordinatorDispatch, 0, len(rows))
	for _, row := range rows {
		if !isRetryableBatchStatus(row.Status) {
			continue
		}
		if target != "" && !strings.EqualFold(strings.TrimSpace(row.TaskKey), target) {
			continue
		}
		out = append(out, row)
	}
	return out, nil
}

func isRetryableBatchStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case coordinator.DispatchFailed, coordinator.DispatchStopped, coordinator.DispatchStalled, coordinator.DispatchSkipped:
		return true
	default:
		return false
	}
}

func retryBatchPartKey(taskKey, partKey string) [2]string {
	return [2]string{strings.ToUpper(strings.TrimSpace(taskKey)), strings.TrimSpace(partKey)}
}

func busyRetryDispatchParts(active []dbgen.CoordinatorDispatch) map[[2]string]bool {
	busy := make(map[[2]string]bool, len(active))
	for _, row := range active {
		if row.Status == coordinator.DispatchQueued || row.Status == coordinator.DispatchRunning {
			busy[retryBatchPartKey(row.TaskKey, row.PartKey)] = true
		}
	}
	return busy
}

func retryBatchEligiblePart(
	snap schedule.Snapshot,
	row dbgen.CoordinatorDispatch,
	projectKey string,
	activeRuns map[[2]string]schedule.Active,
	busyParts map[[2]string]bool,
	seen map[[2]string]bool,
) ([2]string, bool) {
	task, part, ok := findRetryTaskPart(snap, row)
	if !ok || task.Kind == "group" || task.State != "results_due" || task.Verdict != "approve" || !part.Unfinished() {
		return [2]string{}, false
	}
	repoKey := strings.TrimSpace(task.Repo)
	if repoKey == "" {
		repoKey = strings.TrimSpace(row.Repo)
	}
	if repoKey == "" || (projectKey != "" && repoKey != projectKey) {
		return [2]string{}, false
	}
	pk := retryBatchPartKey(task.Key(), part.Key)
	if seen[pk] || busyParts[pk] {
		return [2]string{}, false
	}
	if row.Status != coordinator.DispatchStalled {
		if _, active := activeRuns[[2]string{task.Key(), part.Key}]; active {
			return [2]string{}, false
		}
	}
	return pk, true
}
