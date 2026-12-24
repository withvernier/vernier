package transaction

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/security"
)

// Hold the same task lock as closeTask until the work transaction finishes.
func ensureTaskOpenForWork(ctx context.Context, tx pgx.Tx, taskID string) error {
	task, err := dbgen.New(tx).WorkLockTaskForCloseByID(ctx, taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return problem("Задача не найдена")
	}
	if err != nil {
		return err
	}
	if task.ClosedStatus != "" {
		return problem("Задача закрыта (" + task.ClosedStatus + ")")
	}
	return nil
}

func (w Work) checkSubmitWork(c Command) error {
	if err := ensureTaskOpenForWork(w.Context, w.Tx, c.Task); err != nil {
		return err
	}
	return w.CheckRunTaint(c.Run, c.Task, security.ActionSubmit)
}

func (w Work) decideOpenWork(taskID string, requestID int64, verdict, comment string) error {
	if err := ensureTaskOpenForWork(w.Context, w.Tx, taskID); err != nil {
		return err
	}
	return w.decideWithOrigin(requestID, verdict, comment)
}

func (w Work) ensureCriticalTaskOpen(letterID int64) error {
	var taskID string
	if err := w.Tx.QueryRow(w.Context,
		"SELECT task_id::text FROM critical_request WHERE letter_id = $1", letterID,
	).Scan(&taskID); err != nil {
		return err
	}
	return ensureTaskOpenForWork(w.Context, w.Tx, taskID)
}

func (w Work) countEligibleOpenParts(taskID string, requestIDs []int64) (int64, error) {
	if err := ensureTaskOpenForWork(w.Context, w.Tx, taskID); err != nil {
		return 0, err
	}
	return dbgen.New(w.Tx).DecisionsCountEligibleParts(w.Context, dbgen.DecisionsCountEligiblePartsParams{
		TaskID:     taskID,
		RequestIds: requestIDs,
		ActorID:    currentActorID(w.Context),
	})
}

func (w Work) openBatchSnapshot(requestIDs []int64) (json.RawMessage, error) {
	rows, err := w.Tx.Query(w.Context, `
		SELECT DISTINCT task_id::text FROM inbox
		WHERE id = ANY($1::bigint[])
		ORDER BY 1
	`, requestIDs)
	if err != nil {
		return nil, err
	}
	taskIDs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	for _, taskID := range taskIDs {
		if err := ensureTaskOpenForWork(w.Context, w.Tx, taskID); err != nil {
			return nil, err
		}
	}
	return dbgen.New(w.Tx).DecisionsGetBatchSnapshot(w.Context, requestIDs)
}
