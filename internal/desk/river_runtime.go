package desk

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/pgops"
)

// riverRuntimeState holds per-Desk River wake and readiness state on App.riverState.
type riverRuntimeState struct {
	wake   chan struct{}
	active atomic.Bool
}

func runRiverRuntime(ctx context.Context, a *App, engine *coordination.Engine) {
	state := &riverRuntimeState{wake: make(chan struct{}, 1)}
	if !a.riverState.CompareAndSwap(nil, state) {
		return
	}
	defer a.riverState.CompareAndSwap(state, nil)

	bootstrapCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	runtime, err := pgops.BootstrapRiver(bootstrapCtx, a.db, riverConfig(a, engine))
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

func riverConfig(a *App, engine *coordination.Engine) river.Config {
	services := a.coordination()
	intake := services.IntakeEngine()
	autonomy := services.AutonomyEngine()

	workers := river.NewWorkers()
	river.AddWorker(workers, &signalRiverWorker{pipeline: NewSignalPipeline(a.db)})
	river.AddWorker(workers, &signalRiverDispatcher{db: a.db})
	river.AddWorker(workers, coordination.NewAttentionRiverWorker(engine))
	river.AddWorker(workers, coordination.NewIntakeRiverWorker(intake))
	river.AddWorker(workers, coordination.NewA4VetoRiverWorker(autonomy))

	config := river.Config{
		Workers: workers,
		Queues: map[string]river.QueueConfig{
			signalRiverQueueName:               {MaxWorkers: 4},
			coordination.AttentionRiverQueue:   {MaxWorkers: 2},
			coordination.IntakeRiverQueue:      {MaxWorkers: 2},
			coordination.AutonomyVetoRiverQueue: {MaxWorkers: 2},
		},
		PeriodicJobs: []*river.PeriodicJob{
			river.NewPeriodicJob(river.PeriodicInterval(signalRiverInterval), signalDispatchJob,
				&river.PeriodicJobOpts{RunOnStart: true}),
		},
		SoftStopTimeout: 10 * time.Second,
	}
	if a.project != "" {
		config.PeriodicJobs = append(config.PeriodicJobs,
			engine.RegisterAttentionReconciler(workers),
			intake.RegisterIntakeReconciler(workers),
			autonomy.RegisterA4VetoReconciler(workers),
		)
	}
	return config
}

// AttentionRiverActive reports whether River has started on this Desk.
func (a *App) AttentionRiverActive() bool {
	if a == nil {
		return false
	}
	state := a.riverState.Load()
	return state != nil && state.active.Load()
}

func wakeSignalRiver(a *App) {
	if a == nil {
		return
	}
	if state := a.riverState.Load(); state != nil {
		select {
		case state.wake <- struct{}{}:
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
