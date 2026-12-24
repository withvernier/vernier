package desk

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/pgops"
)

// Each live Desk owns one coalescing dispatcher wake channel. Its background
// worker registers it on startup and removes it before releasing the DB.
var signalRiverWakes sync.Map // *App -> chan struct{}

func (a *App) runRiverRuntime(ctx context.Context, engine *coordination.Engine) {
	wake := make(chan struct{}, 1)
	if _, running := signalRiverWakes.LoadOrStore(a, wake); running {
		return
	}
	defer signalRiverWakes.Delete(a)

	bootstrapCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	runtime, err := pgops.BootstrapRiver(bootstrapCtx, a.db, a.riverConfig(engine))
	cancel()
	if err != nil {
		pgops.LogNonFatalErr("river.bootstrap", err, context.Canceled)
		return
	}
	if err := runtime.Start(ctx); err != nil {
		pgops.LogNonFatalErr("river.start", err, context.Canceled)
		return
	}
	// River stops fetching when Desk cancels ctx. Stop joins its workers while
	// SoftStopTimeout gives in-flight jobs time to finish on the live pool.
	defer func() {
		pgops.LogNonFatalErr("river.stop", runtime.Stop(context.WithoutCancel(ctx)))
	}()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-wake:
			err := enqueueSignalDispatch(ctx, a, runtime)
			pgops.LogNonFatalErr("river.signal_dispatch", err, context.Canceled)
		}
	}
}

func (a *App) riverConfig(engine *coordination.Engine) river.Config {
	workers := river.NewWorkers()
	river.AddWorker(workers, &signalRiverWorker{pipeline: NewSignalPipeline(a.db)})
	river.AddWorker(workers, &signalRiverDispatcher{db: a.db})
	river.AddWorker(workers, coordination.NewAttentionRiverWorker(engine))

	return river.Config{
		Workers: workers,
		Queues: map[string]river.QueueConfig{
			signalRiverQueueName:             {MaxWorkers: 4},
			coordination.AttentionRiverQueue: {MaxWorkers: 2},
		},
		PeriodicJobs: []*river.PeriodicJob{
			river.NewPeriodicJob(river.PeriodicInterval(signalRiverInterval), signalDispatchJob,
				&river.PeriodicJobOpts{RunOnStart: true}),
		},
		SoftStopTimeout: 10 * time.Second,
	}
}

func (a *App) wakeSignalRiver() {
	if wake, running := signalRiverWakes.Load(a); running {
		select {
		case wake.(chan struct{}) <- struct{}{}:
		default: // A dispatch wake is already pending.
		}
	}
}

func signalDispatchJob() (river.JobArgs, *river.InsertOpts) {
	return signalRiverDispatchArgs{}, &river.InsertOpts{
		Queue:       signalRiverQueueName,
		MaxAttempts: 1, // The next sweep can retry the durable outbox.
		UniqueOpts:  river.UniqueOpts{ByPeriod: signalRiverInterval},
	}
}

func enqueueSignalDispatch(ctx context.Context, a *App, runtime *pgops.RiverRuntime) error {
	args, opts := signalDispatchJob()
	return pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		_, err := runtime.InsertTx(ctx, tx, args, opts)
		return err
	})
}
