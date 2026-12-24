package coordination

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/pgops"
)

const AttentionRiverQueue = "task_attention"

// AttentionJobArgs addresses a durable obligation in the Desk database.
type AttentionJobArgs struct {
	ProjectID   string `json:"project_id"`
	AttentionID int64  `json:"attention_id"`
}

func (AttentionJobArgs) Kind() string { return "task_attention_delivery" }

func (AttentionJobArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: AttentionRiverQueue,
		UniqueOpts: river.UniqueOpts{
			ByArgs: true,
			// A later domain deferral can enqueue the same obligation again.
			ByState: []rivertype.JobState{
				rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning,
				rivertype.JobStateRetryable, rivertype.JobStateScheduled,
			},
		},
	}
}

// EnqueueTaskAttentionTx inserts the job in the transaction that records the
// obligation. The caller must propagate an insert error to roll back both.
func EnqueueTaskAttentionTx(ctx context.Context, tx pgx.Tx, queue *pgops.RiverQueue, args AttentionJobArgs) (*rivertype.JobInsertResult, error) {
	if args.ProjectID == "" || args.AttentionID <= 0 {
		return nil, errors.New("Task Attention job requires a project and an attention ID")
	}
	result, err := queue.InsertTx(ctx, tx, args, nil)
	if err != nil {
		return nil, fmt.Errorf("enqueue Task Attention %d: %w", args.AttentionID, err)
	}
	return result, nil
}

// AttentionRiverWorker uses the Desk reconciler's domain leases and routing.
type AttentionRiverWorker struct {
	river.WorkerDefaults[AttentionJobArgs]
	engine *Engine
}

// NewAttentionRiverWorker prepares a worker for registration on AttentionRiverQueue.
// The caller owns the cutover from the polling reconciler.
func NewAttentionRiverWorker(engine *Engine) *AttentionRiverWorker {
	return &AttentionRiverWorker{engine: engine}
}

func (*AttentionRiverWorker) Timeout(*river.Job[AttentionJobArgs]) time.Duration {
	return coordinatorRefreshWindow
}

func (*AttentionRiverWorker) NextRetry(job *river.Job[AttentionJobArgs]) time.Time {
	exponent := min(max(job.Attempt-1, 0), 5)
	return time.Now().Add((1 << exponent) * time.Second)
}

func (w *AttentionRiverWorker) Work(ctx context.Context, job *river.Job[AttentionJobArgs]) error {
	project, err := dbgen.New(w.engine.app.DB).GetProjectIdentity(ctx, w.engine.app.Project)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("resolve Task Attention project: %w", err)
	}
	args := job.Args
	if args.ProjectID != project.ProjectID {
		return nil
	}
	claim, wait, err := w.claim(ctx, args)
	if err != nil {
		return fmt.Errorf("claim Task Attention %d: %w", args.AttentionID, err)
	}
	if len(claim.ids) == 0 {
		if wait > 0 {
			return river.JobSnooze(wait)
		}
		return nil
	}
	if err := w.engine.routeAttention(ctx, args.ProjectID, claim); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// A new owner or a concurrent task write invalidated this claim.
			return river.JobSnooze(attentionPollInterval)
		}
		return fmt.Errorf("route Task Attention %d: %w", args.AttentionID, err)
	}
	if !slices.Contains(claim.ids, args.AttentionID) {
		// The older group for this task ran first. Keep this obligation queued.
		return river.JobSnooze(attentionPollInterval)
	}
	return nil
}

func (w *AttentionRiverWorker) claim(ctx context.Context, args AttentionJobArgs) (claim attentionClaim, wait time.Duration, err error) {
	err = pgx.BeginFunc(ctx, w.engine.app.DB, func(tx pgx.Tx) error {
		var taskID string
		var waitSeconds float64
		err := tx.QueryRow(ctx, `
SELECT task_id, extract(epoch FROM (
    greatest(available_at, claim_until) - statement_timestamp()))::float8
FROM task_attention
WHERE project_id = $1 AND id = $2 AND status IN ('pending', 'deferred', 'claimed', 'routing')
`, args.ProjectID, args.AttentionID).Scan(&taskID, &waitSeconds)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// Snoozes preserve River's retry budget while Desk waits for a due
		// group or an existing lease. Clamp the delay so a newer group can
		// observe an early commit or an operator reschedule.
		wait = max(attentionPollInterval, time.Duration(min(waitSeconds, 2)*float64(time.Second)))
		if err := tx.QueryRow(ctx, attentionLockTask, args.ProjectID, taskID).Scan(&claim.taskID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		rows, err := tx.Query(ctx, attentionClaimGroup, args.ProjectID, taskID, attentionLeaseSeconds)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id, &claim.token); err != nil {
				return err
			}
			claim.ids = append(claim.ids, id)
		}
		return rows.Err()
	})
	return claim, wait, err
}
