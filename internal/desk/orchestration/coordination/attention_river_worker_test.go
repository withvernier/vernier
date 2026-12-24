package coordination_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/pgops"
)

const (
	attentionRiverCrashProject = "VRN_ATTENTION_RIVER_CRASH_PROJECT"
	attentionRiverCrashSocket  = "VRN_ATTENTION_RIVER_CRASH_SOCKET"
	attentionRiverCrashDB      = "VRN_ATTENTION_RIVER_CRASH_DB"
	attentionRiverCrashExit    = 39
)

func TestAttentionRiverWorker(t *testing.T) {
	if project := os.Getenv(attentionRiverCrashProject); project != "" {
		crashAttentionRiverWorker(t, project)
		return
	}
	t.Run("transactional enqueue and uniqueness", testAttentionRiverInsertTx)
	t.Run("scoped coalesced delivery", testAttentionRiverDelivery)
	t.Run("backoff and expired lease", testAttentionRiverBackoff)
	t.Run("crash after effect commit", testAttentionRiverCrash)
}

func newAttentionRiverFixture(t *testing.T) (*coordTestFixture, *pgops.RiverQueue) {
	t.Helper()
	f := newCoordinatorFixture(t)
	f.app.coordination().StopCoordinator()
	desktest.AssertRowInt(t, t.Context(), f.app.db, `SELECT current_setting('server_version_num')::int / 10000`, 17)
	if err := pgops.MigrateRiverQueue(t.Context(), f.app.db); err != nil {
		t.Fatal(err)
	}
	queue, err := pgops.NewRiverQueue(f.app.db, river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return f, queue
}

func testAttentionRiverInsertTx(t *testing.T) {
	f, queue := newAttentionRiverFixture(t)
	task := f.createApprovedTask(t, "Transactional attention", []string{"pkg/a.go"})
	sendRoutableAttention(t, f, task)
	source := readAttentionRows(t, f, task)[0]
	execAttentionSQL(t, f, "DELETE FROM task_attention WHERE id = $1", source.ID)

	for _, commit := range []bool{false, true} {
		ctx := t.Context()
		tx, err := f.app.db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		row, err := dbgen.New(tx).EnqueueTaskAttention(ctx, dbgen.EnqueueTaskAttentionParams{
			ProjectID: source.ProjectID, TaskID: task, SourceLetterID: source.SourceLetterID,
			SourceActorID: source.SourceActorID, SourceRole: source.SourceRole,
		})
		if err != nil {
			t.Fatal(err)
		}
		first := insertAttentionRiverJob(t, tx, queue, attentionRiverArgs(row))
		duplicate := insertAttentionRiverJob(t, tx, queue, attentionRiverArgs(row))
		if first.UniqueSkippedAsDuplicate || !duplicate.UniqueSkippedAsDuplicate ||
			duplicate.Job.ID != first.Job.ID || first.Job.Queue != coordination.AttentionRiverQueue {
			t.Fatalf("unexpected insert results: first=%+v duplicate=%+v", first, duplicate)
		}
		desktest.AssertRowInt(t, ctx, f.app.db, "SELECT count(*) FROM task_attention", 0)
		desktest.AssertRowInt(t, ctx, f.app.db, "SELECT count(*) FROM ctx_next.river_job", 0)
		if commit {
			err = tx.Commit(ctx)
		} else {
			err = tx.Rollback(ctx)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	desktest.AssertRowInt(t, t.Context(), f.app.db, "SELECT count(*) FROM task_attention", 1)
	desktest.AssertRowInt(t, t.Context(), f.app.db, "SELECT count(*) FROM ctx_next.river_job", 1)
}

func testAttentionRiverDelivery(t *testing.T) {
	f, queue := newAttentionRiverFixture(t)
	task := f.createApprovedTask(t, "Coalesced attention", []string{"pkg/a.go"})
	runID := insertAttentionRun(t, f, task, "R1")
	sendRoutableAttention(t, f, task)
	sendRoutableAttention(t, f, task)
	execAttentionSQL(t, f, "UPDATE task_attention SET created_at = statement_timestamp() WHERE task_id = $1", task)
	rows := readAttentionRows(t, f, task)
	wrong := attentionRiverArgs(rows[0])
	wrong.ProjectID = "9d9faa2d-3c33-4aeb-8e21-5ad90ae2ee9c"
	foreign := enqueueAttentionRiverJob(t, f, queue, wrong)
	startAttentionRiverWorker(t, f.app.coordination(), nil)
	awaitAttentionRiverJob(t, f, foreign.Job.ID, rivertype.JobStateCompleted, 0)
	for _, row := range readAttentionRows(t, f, task) {
		if row.Status != "pending" || row.AttemptCount != 0 {
			t.Fatalf("foreign project job changed attention: %+v", row)
		}
	}

	for _, row := range rows {
		enqueueAttentionRiverJob(t, f, queue, attentionRiverArgs(row))
	}
	rows = awaitAttentionRows(t, f, task, func(rows []dbgen.TaskAttention) bool {
		return rows[0].Status == "waiting_worker" && rows[1].Status == "waiting_worker"
	})
	for _, row := range rows {
		if row.AssignedRunID == nil || *row.AssignedRunID != runID || row.AttemptCount != 1 ||
			row.OutcomeRef == nil || *row.OutcomeRef != *rows[0].OutcomeRef {
			t.Fatalf("expected a single coalesced worker delivery: %+v", rows)
		}
	}
	assertAttentionRiverNotices(t, f, task, 1)
	var deliveredAfterQuiet bool
	if err := f.app.db.QueryRow(t.Context(), `
SELECT l.created_at >= (SELECT max(created_at) FROM task_attention WHERE task_id = $1) + interval '2 seconds'
FROM message m JOIN letter l ON l.id = m.id JOIN message_task mt ON mt.message_id = m.id
WHERE m.account = 'system' AND m.external_id LIKE 'task_attention:%' AND mt.task_id = $1`, task).Scan(&deliveredAfterQuiet); err != nil || !deliveredAfterQuiet {
		t.Fatalf("delivery must wait for the quiet window: deliveredAfterQuiet=%t err=%v", deliveredAfterQuiet, err)
	}
}

func testAttentionRiverBackoff(t *testing.T) {
	f, queue := newAttentionRiverFixture(t)
	task := f.createApprovedTask(t, "Retry attention", []string{"pkg/a.go"})
	insertAttentionRun(t, f, task, "R1")
	sendRoutableAttention(t, f, task)
	execAttentionSQL(t, f, "UPDATE task_attention SET created_at = now() - interval '3 seconds' WHERE task_id = $1", task)
	execAttentionSQL(t, f, `ALTER TABLE message ADD CONSTRAINT test_attention_river_unavailable
CHECK (account <> 'system' OR external_id NOT LIKE 'task_attention:%')`)
	inserted := enqueueAttentionRiverJob(t, f, queue, attentionRiverArgs(readAttentionRows(t, f, task)[0]))
	startAttentionRiverWorker(t, f.app.coordination(), nil)
	// River keeps retries shorter than its scheduler interval in available.
	retry := awaitAttentionRiverJob(t, f, inserted.Job.ID, rivertype.JobStateAvailable, 1)
	if retry.attempt != 1 || retry.scheduledAt.Sub(retry.attemptedAt) < time.Second {
		t.Fatalf("expected a recorded failure with a backoff, got %+v", retry)
	}
	claim := readAttentionRows(t, f, task)[0]
	if claim.Status != "claimed" || claim.ClaimToken == nil || claim.AttemptCount != 1 {
		t.Fatalf("failed routing must roll back and leave a recoverable claim: %+v", claim)
	}
	assertAttentionRiverNotices(t, f, task, 0)
	execAttentionSQL(t, f, "ALTER TABLE message DROP CONSTRAINT test_attention_river_unavailable")
	execAttentionSQL(t, f, "UPDATE task_attention SET claim_until = now() - interval '1 second' WHERE id = $1", claim.ID)

	awaitAttentionRiverJob(t, f, inserted.Job.ID, rivertype.JobStateCompleted, 1)
	row := readAttentionRows(t, f, task)[0]
	if row.Status != "waiting_worker" || row.AttemptCount != 2 || row.ClaimToken != nil {
		t.Fatalf("expected fresh claim and delivery: %+v", row)
	}
	_, err := dbgen.New(f.app.db).UpdateTaskAttentionStatus(t.Context(), dbgen.UpdateTaskAttentionStatusParams{
		ProjectID: claim.ProjectID, ID: claim.ID, ClaimToken: *claim.ClaimToken, ExpectedStatus: "claimed", NextStatus: "routing",
	})
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("old claim could still change attention: %v", err)
	}
	assertAttentionRiverNotices(t, f, task, 1)
}

func testAttentionRiverCrash(t *testing.T) {
	f, queue := newAttentionRiverFixture(t)
	task := f.createApprovedTask(t, "Recover attention", []string{"pkg/a.go"})
	insertAttentionRun(t, f, task, "R1")
	sendRoutableAttention(t, f, task)
	execAttentionSQL(t, f, "UPDATE task_attention SET created_at = now() - interval '3 seconds' WHERE task_id = $1", task)
	args := attentionRiverArgs(readAttentionRows(t, f, task)[0])
	inserted := enqueueAttentionRiverJob(t, f, queue, args)

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAttentionRiverWorker$")
	config := f.app.db.Config().ConnConfig
	cmd.Env = append(os.Environ(),
		attentionRiverCrashProject+"="+f.app.project,
		attentionRiverCrashSocket+"="+config.Host,
		attentionRiverCrashDB+"="+config.Database,
	)
	output, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != attentionRiverCrashExit {
		t.Fatalf("worker did not crash after routing: %v\n%s", err, output)
	}
	running := awaitAttentionRiverJob(t, f, inserted.Job.ID, rivertype.JobStateRunning, 0)
	before := readAttentionRows(t, f, task)[0]
	if running.attempt != 1 || before.Status != "waiting_worker" || before.OutcomeRef == nil {
		t.Fatalf("expected a committed effect and unacknowledged job: job=%+v row=%+v", running, before)
	}
	// Advance persisted timestamps past the rescuer's cutoff and leader lease.
	execAttentionSQL(t, f, "UPDATE ctx_next.river_job SET attempted_at = now() - interval '1 day' WHERE id = $1", inserted.Job.ID)
	execAttentionSQL(t, f, "UPDATE ctx_next.river_leader SET expires_at = now() - interval '1 day'")
	startAttentionRiverWorker(t, f.app.coordination(), nil)
	recovered := awaitAttentionRiverJob(t, f, inserted.Job.ID, rivertype.JobStateCompleted, 1)
	if recovered.attempt != 2 {
		t.Fatalf("expected a rescued job with one new attempt: %+v", recovered)
	}

	replay := enqueueAttentionRiverJob(t, f, queue, args)
	if replay.UniqueSkippedAsDuplicate {
		t.Fatal("completed jobs must allow re-enqueueing a durable obligation")
	}
	awaitAttentionRiverJob(t, f, replay.Job.ID, rivertype.JobStateCompleted, 0)
	after := readAttentionRows(t, f, task)[0]
	if after.OutcomeRef == nil || *after.OutcomeRef != *before.OutcomeRef || after.AttemptCount != before.AttemptCount {
		t.Fatalf("replayed delivery changed its domain effect: before=%+v after=%+v", before, after)
	}
	assertAttentionRiverNotices(t, f, task, 1)
}

func crashAttentionRiverWorker(t *testing.T, project string) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	pool, err := desktest.OpenPool(ctx, os.Getenv(attentionRiverCrashSocket), os.Getenv(attentionRiverCrashDB))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	svc := &coordination.Services{Workspace: coordination.Workspace{DB: pool, Project: project}}
	crash := river.WorkerMiddlewareFunc(func(ctx context.Context, _ *rivertype.JobRow, work func(context.Context) error) error {
		if err := work(ctx); err != nil {
			return err
		}
		os.Exit(attentionRiverCrashExit)
		return nil
	})
	startAttentionRiverWorker(t, svc, crash)
	<-ctx.Done()
	t.Fatal("worker never reached the post-commit crash")
}

func startAttentionRiverWorker(t *testing.T, svc *coordination.Services, middleware rivertype.WorkerMiddleware) {
	t.Helper()
	workers := river.NewWorkers()
	river.AddWorker(workers, coordination.NewAttentionRiverWorker(svc.CoordinatorEngine()))
	config := river.Config{
		Workers: workers, Queues: map[string]river.QueueConfig{coordination.AttentionRiverQueue: {MaxWorkers: 2}},
		JobTimeout: 10 * time.Second, RescueStuckJobsAfter: 12 * time.Second, TestOnly: true,
	}
	if middleware != nil {
		config.Middleware = []rivertype.Middleware{middleware}
	}
	queue, err := pgops.NewRiverQueue(svc.DB, config)
	if err != nil {
		t.Fatal(err)
	}
	if err := queue.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := queue.Stop(ctx); err != nil {
			t.Error(err)
		}
	})
}

func attentionRiverArgs(row dbgen.TaskAttention) coordination.AttentionJobArgs {
	return coordination.AttentionJobArgs{ProjectID: row.ProjectID, AttentionID: row.ID}
}

func enqueueAttentionRiverJob(t *testing.T, f *coordTestFixture, queue *pgops.RiverQueue, args coordination.AttentionJobArgs) *rivertype.JobInsertResult {
	t.Helper()
	tx, err := f.app.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	result := insertAttentionRiverJob(t, tx, queue, args)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	return result
}

func insertAttentionRiverJob(t *testing.T, tx pgx.Tx, queue *pgops.RiverQueue, args coordination.AttentionJobArgs) *rivertype.JobInsertResult {
	t.Helper()
	result, err := coordination.EnqueueTaskAttentionTx(t.Context(), tx, queue, args)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

type attentionRiverJobSnapshot struct {
	state       rivertype.JobState
	attempt     int
	errors      int
	attemptedAt time.Time
	scheduledAt time.Time
}

func awaitAttentionRiverJob(t *testing.T, f *coordTestFixture, id int64, want rivertype.JobState, errorCount int) attentionRiverJobSnapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		var job attentionRiverJobSnapshot
		err := f.app.db.QueryRow(ctx, `
SELECT state::text, attempt, COALESCE(cardinality(errors), 0), COALESCE(attempted_at, created_at), scheduled_at
FROM ctx_next.river_job WHERE id = $1`, id).Scan(&job.state, &job.attempt, &job.errors, &job.attemptedAt, &job.scheduledAt)
		if err != nil {
			t.Fatal(err)
		}
		if job.state == want && job.errors == errorCount {
			return job
		}
		select {
		case <-ctx.Done():
			t.Fatalf("job %d did not reach %s with %d errors: %+v", id, want, errorCount, job)
		case <-ticker.C:
		}
	}
}

func assertAttentionRiverNotices(t *testing.T, f *coordTestFixture, task string, count int) {
	t.Helper()
	var got int
	err := f.app.db.QueryRow(t.Context(), `
SELECT count(*) FROM message m JOIN message_task mt ON mt.message_id = m.id
WHERE m.account = 'system' AND m.external_id LIKE 'task_attention:%' AND mt.task_id = $1`, task).Scan(&got)
	if err != nil || got != count {
		t.Fatalf("expected %d notice(s), got %d: %v", count, got, err)
	}
}
