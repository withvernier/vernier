package pgops

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// RiverRuntime owns one River client. The caller owns the database pool and
// must stop the runtime before closing that pool.
type RiverRuntime struct {
	queue     *RiverQueue
	lifecycle chan struct{}
	runCtx    context.Context
	draining  bool
}

// BootstrapRiver configures a River client and applies outstanding migrations
// after the Desk schema exists. Bootstrap calls for the same database serialize
// across processes. Workers are started separately by the caller.
func BootstrapRiver(ctx context.Context, pool *pgxpool.Pool, config river.Config) (*RiverRuntime, error) {
	if pool == nil {
		return nil, errors.New("bootstrap River: PostgreSQL pool is required")
	}
	queue, err := NewRiverQueue(pool, config)
	if err != nil {
		return nil, err
	}
	if err := migrateRiverWithLock(ctx, pool); err != nil {
		return nil, err
	}
	return &RiverRuntime{queue: queue, lifecycle: make(chan struct{}, 1)}, nil
}

func migrateRiverWithLock(ctx context.Context, pool *pgxpool.Pool) error {
	// River commits migrations separately. Reserve a session outside the
	// caller's pool for the lock so migration also works with MaxConns=1.
	config := pool.Config()
	config.MaxConns = 1
	config.MinConns = 0
	config.MinIdleConns = 0
	lockPool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return fmt.Errorf("create River migration lock pool: %w", err)
	}
	defer lockPool.Close()
	conn, err := lockPool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("connect for River migration lock: %w", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_catalog.pg_advisory_lock(
		pg_catalog.hashtext('vernier.river.bootstrap'), pg_catalog.hashtext($1))`, riverSchema); err != nil {
		return fmt.Errorf("acquire River migration lock: %w", err)
	}
	// Closing the private pool releases the session lock, even on failure.
	return MigrateRiverQueue(ctx, pool)
}

// InsertTx enqueues a job using the caller's Desk transaction. It is
// available before workers start and after they stop.
func (r *RiverRuntime) InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	return r.queue.InsertTx(ctx, tx, args, opts)
}

// Start runs configured workers. Repeated starts share the running client.
// The context of the successful start controls that run's lifetime.
func (r *RiverRuntime) Start(ctx context.Context) error {
	if err := r.lockLifecycle(ctx); err != nil {
		return err
	}
	defer r.unlockLifecycle()
	if r.runCtx != nil {
		if !r.draining && r.runCtx.Err() == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-r.queue.client.Stopped():
			r.runCtx = nil
			r.draining = false
		}
	}
	if err := r.queue.Start(ctx); err != nil {
		return fmt.Errorf("start River workers: %w", err)
	}
	r.runCtx = ctx
	return nil
}

// Stop stops fetching jobs and waits for active jobs. If ctx expires while
// draining, a later Stop or Start can wait for the drain to finish.
func (r *RiverRuntime) Stop(ctx context.Context) error {
	if err := r.lockLifecycle(ctx); err != nil {
		return err
	}
	defer r.unlockLifecycle()
	if err := r.queue.Stop(ctx); err != nil {
		r.draining = true
		return fmt.Errorf("stop River workers: %w", err)
	}
	r.runCtx = nil
	r.draining = false
	return nil
}

func (r *RiverRuntime) lockLifecycle(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case r.lifecycle <- struct{}{}:
		if err := ctx.Err(); err != nil {
			r.unlockLifecycle()
			return err
		}
		return nil
	}
}

func (r *RiverRuntime) unlockLifecycle() {
	<-r.lifecycle
}
