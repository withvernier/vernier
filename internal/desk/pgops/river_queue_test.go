package pgops_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"vernier/internal/desk/desktest"
	"vernier/internal/desk/pgops"
)

const (
	riverCrashSocket = "VRN_RIVER_TEST_CRASH_SOCKET"
	riverCrashQueue  = "crash_test"
	riverCrashExit   = 37
)

type riverTestArgs struct {
	RecordID int `json:"record_id"`
}

func (riverTestArgs) Kind() string { return "pgops_test_record" }

func TestRiverPG17Queue(t *testing.T) {
	if socket := os.Getenv(riverCrashSocket); socket != "" {
		runRiverCrashWorker(t, socket)
		return
	}
	requireDeskPostgres(t)
	socket := desktest.TempDeskDir(t, "vrn-river-pg-")
	app, err := Open(t.Context(), socket, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)

	config := app.db.Config()
	config.ConnConfig.RuntimeParams["search_path"] = "public,pg_catalog"
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	desktest.AssertRowInt(t, t.Context(), pool, `SELECT current_setting('server_version_num')::int / 10000`, 17)
	for i := 0; i < 2; i++ {
		if err := pgops.MigrateRiverQueue(t.Context(), pool); err != nil {
			t.Fatalf("apply River migrations (call %d): %v", i+1, err)
		}
	}
	desktest.AssertRowInt(t, t.Context(), pool, `SELECT count(*) FROM information_schema.tables
		WHERE table_schema = 'ctx_next' AND table_name IN ('river_job', 'river_migration')`, 2)
	desktest.AssertRowInt(t, t.Context(), pool, `SELECT count(*) FROM information_schema.tables
		WHERE table_schema = 'public' AND table_name LIKE 'river_%'`, 0)

	queue := newRiverTestQueue(t, pool, river.Config{})
	t.Run("transaction rollback and commit", func(t *testing.T) {
		testRiverTransaction(t, pool, queue)
	})
	t.Run("unique scheduled insertion", func(t *testing.T) {
		testRiverUniqueScheduled(t, pool, queue)
	})
	t.Run("recover after worker exits", func(t *testing.T) {
		testRiverCrashRecovery(t, pool, queue, socket)
	})
}

func testRiverTransaction(t *testing.T, pool *pgxpool.Pool, queue *pgops.RiverQueue) {
	ctx := t.Context()
	desktest.MustExec(t, ctx, pool, `CREATE TABLE ctx_next.river_test_record (id integer PRIMARY KEY)`)
	for _, commit := range []bool{false, true} {
		tx := beginRiverTestTx(t, ctx, pool)
		if _, err := tx.Exec(ctx, `INSERT INTO ctx_next.river_test_record VALUES (1)`); err != nil {
			t.Fatal(err)
		}
		if _, err := queue.InsertTx(ctx, tx, riverTestArgs{RecordID: 1}, nil); err != nil {
			t.Fatal(err)
		}
		desktest.AssertRowInt(t, ctx, pool, `SELECT count(*) FROM ctx_next.river_job`, 0)
		desktest.AssertRowInt(t, ctx, pool, `SELECT count(*) FROM ctx_next.river_test_record`, 0)
		if commit {
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		} else if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
	}
	desktest.AssertRowInt(t, ctx, pool, `SELECT count(*) FROM ctx_next.river_job`, 1)
	desktest.AssertRowInt(t, ctx, pool, `SELECT count(*) FROM ctx_next.river_test_record`, 1)
}

func testRiverUniqueScheduled(t *testing.T, pool *pgxpool.Pool, queue *pgops.RiverQueue) {
	ctx := t.Context()
	due := time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)
	opts := &river.InsertOpts{
		Queue: "scheduled_test", ScheduledAt: due,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByQueue: true},
	}
	first := insertRiverTestJob(t, ctx, pool, queue, 2, opts)
	duplicate := insertRiverTestJob(t, ctx, pool, queue, 2, opts)
	other := insertRiverTestJob(t, ctx, pool, queue, 3, opts)
	if first.UniqueSkippedAsDuplicate || !duplicate.UniqueSkippedAsDuplicate || first.Job.ID != duplicate.Job.ID || other.Job.ID == first.Job.ID {
		t.Fatalf("unexpected uniqueness results: first=%+v duplicate=%+v other=%+v", first, duplicate, other)
	}
	var state string
	var scheduledAt time.Time
	if err := pool.QueryRow(ctx, `SELECT state::text, scheduled_at FROM ctx_next.river_job WHERE id = $1`, first.Job.ID).Scan(&state, &scheduledAt); err != nil {
		t.Fatal(err)
	}
	if state != string(rivertype.JobStateScheduled) || !scheduledAt.Equal(due) {
		t.Fatalf("job state=%q scheduled_at=%s, want scheduled at %s", state, scheduledAt, due)
	}
}

func testRiverCrashRecovery(t *testing.T, pool *pgxpool.Pool, queue *pgops.RiverQueue, socket string) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	desktest.MustExec(t, ctx, pool, `CREATE TABLE ctx_next.river_test_effect (record_id integer PRIMARY KEY)`)
	due := time.Now().UTC().Add(2 * time.Second).Truncate(time.Microsecond)
	job := insertRiverTestJob(t, ctx, pool, queue, 4, &river.InsertOpts{
		Queue: riverCrashQueue, MaxAttempts: 2, ScheduledAt: due,
	}).Job

	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRiverPG17Queue$")
	cmd.Env = append(os.Environ(), riverCrashSocket+"="+socket)
	output, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != riverCrashExit {
		t.Fatalf("worker did not exit after claiming the job: %v\n%s", err, output)
	}
	var state string
	var attempt int
	var attemptedAt time.Time
	if err := pool.QueryRow(ctx, `SELECT state::text, attempt, attempted_at FROM ctx_next.river_job WHERE id = $1`, job.ID).Scan(&state, &attempt, &attemptedAt); err != nil {
		t.Fatal(err)
	}
	if state != string(rivertype.JobStateRunning) || attempt != 1 || attemptedAt.Before(due) {
		t.Fatalf("abandoned job state=%s attempt=%d attempted_at=%s, want running attempt 1 after %s", state, attempt, attemptedAt, due)
	}
	desktest.AssertRowInt(t, ctx, pool, `SELECT count(*) FROM ctx_next.river_test_effect WHERE record_id = 4`, 1)

	// Advance the persisted timestamps past River's recovery and election cutoffs.
	desktest.MustExec(t, ctx, pool, `UPDATE ctx_next.river_job SET attempted_at = now() - interval '1 day' WHERE id = $1`, job.ID)
	desktest.MustExec(t, ctx, pool, `UPDATE ctx_next.river_leader SET expires_at = now() - interval '1 day'`)

	replacement := newRiverTestQueue(t, pool, riverCrashConfig(pool, false))
	if err := replacement.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := replacement.Stop(stopCtx); err != nil {
			t.Error(err)
		}
	})
	waitForRiverRecovery(t, ctx, pool, job.ID)
	desktest.AssertRowInt(t, ctx, pool, `SELECT count(*) FROM ctx_next.river_test_effect WHERE record_id = 4`, 1)
}

func runRiverCrashWorker(t *testing.T, socket string) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool, err := desktest.OpenPool(ctx, socket, "postgres")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	worker := newRiverTestQueue(t, pool, riverCrashConfig(pool, true))
	if err := worker.Start(ctx); err != nil {
		t.Fatal(err)
	}
	<-ctx.Done()
	t.Fatal("worker never reached the simulated crash")
}

func riverCrashConfig(pool *pgxpool.Pool, crash bool) river.Config {
	workers := river.NewWorkers()
	river.AddWorker(workers, river.WorkFunc(func(ctx context.Context, job *river.Job[riverTestArgs]) error {
		if _, err := pool.Exec(ctx, `INSERT INTO ctx_next.river_test_effect VALUES ($1) ON CONFLICT DO NOTHING`, job.Args.RecordID); err != nil {
			return err
		}
		if crash {
			os.Exit(riverCrashExit)
		}
		return nil
	}))
	return river.Config{
		Workers: workers, Queues: map[string]river.QueueConfig{riverCrashQueue: {MaxWorkers: 1}},
		JobTimeout: 5 * time.Second, RescueStuckJobsAfter: 6 * time.Second, TestOnly: true,
	}
}

func waitForRiverRecovery(t *testing.T, ctx context.Context, pool *pgxpool.Pool, jobID int64) {
	t.Helper()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		var state string
		var attempt, recordedErrors int
		if err := pool.QueryRow(ctx, `SELECT state::text, attempt, COALESCE(cardinality(errors), 0)
			FROM ctx_next.river_job WHERE id = $1`, jobID).Scan(&state, &attempt, &recordedErrors); err != nil {
			t.Fatal(err)
		}
		if state == string(rivertype.JobStateCompleted) {
			if attempt != 2 || recordedErrors != 1 {
				t.Fatalf("recovered job has %d attempts and %d errors, want 2 attempts and 1 error", attempt, recordedErrors)
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("job %d did not recover: state=%s attempt=%d: %v", jobID, state, attempt, ctx.Err())
		case <-ticker.C:
		}
	}
}

func newRiverTestQueue(t *testing.T, pool *pgxpool.Pool, config river.Config) *pgops.RiverQueue {
	t.Helper()
	queue, err := pgops.NewRiverQueue(pool, config)
	if err != nil {
		t.Fatal(err)
	}
	return queue
}

func beginRiverTestTx(t *testing.T, ctx context.Context, pool *pgxpool.Pool) pgx.Tx {
	t.Helper()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx
}

func insertRiverTestJob(t *testing.T, ctx context.Context, pool *pgxpool.Pool, queue *pgops.RiverQueue, recordID int, opts *river.InsertOpts) *rivertype.JobInsertResult {
	t.Helper()
	tx := beginRiverTestTx(t, ctx, pool)
	result, err := queue.InsertTx(ctx, tx, riverTestArgs{RecordID: recordID}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return result
}
