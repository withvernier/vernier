package desk

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"vernier/internal/desk/pgops"
)

const (
	signalRiverQueueName = "signal_propagation"
	signalRiverInterval  = 2 * time.Second
	signalRiverBatchSize = 100
)

// SignalPropagationArgs identifies a committed Signal v1 outbox event.
type SignalPropagationArgs struct {
	ProjectID string `json:"project_id"`
	OutboxID  int64  `json:"outbox_id"`
}

func (SignalPropagationArgs) Kind() string { return "signal_propagation_v1" }

func (SignalPropagationArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:      signalRiverQueueName,
		UniqueOpts: river.UniqueOpts{ByArgs: true},
	}
}

type signalRiverWorker struct {
	river.WorkerDefaults[SignalPropagationArgs]
	pipeline *SignalPipeline
}

func (w *signalRiverWorker) Work(ctx context.Context, job *river.Job[SignalPropagationArgs]) error {
	args := job.Args
	if args.ProjectID == "" || args.OutboxID <= 0 {
		return river.JobCancel(errors.New("signal propagation requires a project and outbox ID"))
	}
	var event signalPropagation
	var ready bool
	err := event.scan(w.pipeline.db.QueryRow(ctx, `SELECT `+signalPropagationColumns+`, `+signalPropagationReady+`
		`+signalPropagationFrom+`
		WHERE o.project_id = $1 AND o.id = $2 AND o.status = 'pending'`, args.ProjectID, args.OutboxID), &ready)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load signal event %d: %w", args.OutboxID, err)
	}
	if !ready {
		return river.JobSnooze(signalRiverInterval)
	}
	_, err = w.pipeline.processSignalPropagation(ctx, event)
	return err
}

type signalRiverDispatchArgs struct{}

func (signalRiverDispatchArgs) Kind() string { return "signal_propagation_dispatch_v1" }

// The dispatcher picks up both new deliveries and pending rows from before
// River was enabled. The ledger trigger commits the outbox row with the signal.
type signalRiverDispatcher struct {
	river.WorkerDefaults[signalRiverDispatchArgs]
	db *pgxpool.Pool
}

func (w *signalRiverDispatcher) Work(ctx context.Context, _ *river.Job[signalRiverDispatchArgs]) error {
	client := river.ClientFromContext[pgx.Tx](ctx)
	var after int64
	for {
		var count int
		err := pgx.BeginFunc(ctx, w.db, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT o.project_id, o.id, o.revision_num
				FROM signal_propagation_outbox o
				WHERE o.status = 'pending' AND o.revision_num > $1 AND `+signalPropagationReady+`
				ORDER BY o.revision_num LIMIT $2`, after, signalRiverBatchSize)
			if err != nil {
				return err
			}
			params, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (river.InsertManyParams, error) {
				var args SignalPropagationArgs
				err := row.Scan(&args.ProjectID, &args.OutboxID, &after)
				return river.InsertManyParams{Args: args}, err
			})
			if err != nil || len(params) == 0 {
				return err
			}
			count = len(params)
			_, err = client.InsertManyTx(ctx, tx, params)
			return err
		})
		if err != nil {
			return fmt.Errorf("dispatch signal propagation jobs: %w", err)
		}
		if count < signalRiverBatchSize {
			return nil
		}
	}
}

// NewSignalRiverQueue configures the consumer and the periodic outbox dispatch.
// The caller applies pgops.MigrateRiverQueue and owns the queue's Start and Stop.
func NewSignalRiverQueue(db *pgxpool.Pool) (*pgops.RiverQueue, error) {
	workers := river.NewWorkers()
	river.AddWorker(workers, &signalRiverWorker{pipeline: NewSignalPipeline(db)})
	river.AddWorker(workers, &signalRiverDispatcher{db: db})
	dispatch := river.NewPeriodicJob(river.PeriodicInterval(signalRiverInterval), func() (river.JobArgs, *river.InsertOpts) {
		return signalRiverDispatchArgs{}, &river.InsertOpts{
			Queue:       signalRiverQueueName,
			MaxAttempts: 1, // The next sweep can retry dispatch from the durable outbox.
			UniqueOpts:  river.UniqueOpts{ByPeriod: signalRiverInterval},
		}
	}, &river.PeriodicJobOpts{RunOnStart: true})
	return pgops.NewRiverQueue(db, river.Config{
		Workers:      workers,
		Queues:       map[string]river.QueueConfig{signalRiverQueueName: {MaxWorkers: 4}},
		PeriodicJobs: []*river.PeriodicJob{dispatch},
	})
}
