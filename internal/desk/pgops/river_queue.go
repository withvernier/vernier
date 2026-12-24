package pgops

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
	"github.com/riverqueue/river/rivertype"
)

const riverSchema = "ctx_next"

// MigrateRiverQueue applies River's additive migrations after the Desk schema
// exists. Call it from a single migration owner before starting queue clients.
// River runs each migration in its own transaction and tracks applied versions.
func MigrateRiverQueue(ctx context.Context, pool *pgxpool.Pool) error {
	if _, err := VerifyPGMajorVersion(ctx, pool, 17); err != nil {
		return fmt.Errorf("verify PostgreSQL for River: %w", err)
	}
	migrator, err := rivermigrate.New(riverpgxv5.New(pool), &rivermigrate.Config{Schema: riverSchema})
	if err != nil {
		return fmt.Errorf("configure River migrations: %w", err)
	}
	if _, err := migrator.Migrate(ctx, rivermigrate.DirectionUp, nil); err != nil {
		return fmt.Errorf("migrate River in %s: %w", riverSchema, err)
	}
	return nil
}

// RiverQueue inserts jobs in the same PostgreSQL transaction as Desk writes.
type RiverQueue struct {
	client *river.Client[pgx.Tx]
}

// NewRiverQueue configures a client for the Desk schema. Use an empty config
// for an insert-only client, or register queues and workers to process jobs.
func NewRiverQueue(pool *pgxpool.Pool, config river.Config) (*RiverQueue, error) {
	config.Schema = riverSchema
	client, err := river.NewClient(riverpgxv5.New(pool), &config)
	if err != nil {
		return nil, fmt.Errorf("configure River queue: %w", err)
	}
	return &RiverQueue{client: client}, nil
}

// InsertTx enqueues a job using the caller's transaction on the Desk database.
// River applies opts.UniqueOpts and opts.ScheduledAt during insertion.
// Workers should use durable identifiers and make their effects idempotent.
func (q *RiverQueue) InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	return q.client.InsertTx(ctx, tx, args, opts)
}

// Start runs the configured workers and River's maintenance services. The
// leader rescues abandoned jobs after RescueStuckJobsAfter for retry or discard.
func (q *RiverQueue) Start(ctx context.Context) error {
	return q.client.Start(ctx)
}

// Stop stops fetching jobs and waits for active jobs to finish.
func (q *RiverQueue) Stop(ctx context.Context) error {
	return q.client.Stop(ctx)
}
