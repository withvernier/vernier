package desk

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/pgops"
)

// Each Desk registers its runtime state before bootstrap and removes it on exit.
var signalRiverWakes sync.Map // *App -> *riverRuntimeState

type riverRuntimeState struct {
	wake   chan struct{}
	active atomic.Bool
}

func (a *App) runRiverRuntime(ctx context.Context, engine *coordination.Engine) {
	state := &riverRuntimeState{wake: make(chan struct{}, 1)}
	if _, running := signalRiverWakes.LoadOrStore(a, state); running {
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
	state.active.Store(true)
	// River stops fetching when Desk cancels ctx. Stop joins its workers while
	// SoftStopTimeout gives in-flight jobs time to finish on the live pool.
	defer func() {
		pgops.LogNonFatalErr("river.stop", runtime.Stop(context.WithoutCancel(ctx)))
	}()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-state.wake:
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

	config := river.Config{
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
	if a.project != "" {
		config.PeriodicJobs = append(config.PeriodicJobs, engine.RegisterAttentionReconciler(workers))
	}
	return config
}

// AttentionRiverActive reports whether River has started on this Desk.
func (a *App) AttentionRiverActive() bool {
	state, ok := signalRiverWakes.Load(a)
	return ok && state.(*riverRuntimeState).active.Load()
}

func (a *App) wakeSignalRiver() {
	if state, running := signalRiverWakes.Load(a); running {
		select {
		case state.(*riverRuntimeState).wake <- struct{}{}:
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
