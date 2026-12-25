package desk

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"vernier/internal/desk/desktest"
	"vernier/internal/desk/integrations"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/pgops"
)

func TestSignalRiverWorker(t *testing.T) {
	requireDeskPostgres(t)
	_, db := createSharedTestDB(t, testPGTemplateProj)
	f := newSignalPipelineFixture(t, db)
	ctx := t.Context()
	if err := pgops.MigrateRiverQueue(ctx, db); err != nil {
		t.Fatal(err)
	}

	f.deliver(t, knowledge.SignalV1Observe, "first", "", knowledge.SignalV1Accepted)
	f.assertOutbox(t, "first", "pending", 0, false)
	stop := startSignalRiverTestQueue(t, f)
	waitSignalRiverJob(t, f, "first", "completed")
	f.assertOutbox(t, "first", "processed", 1, false)
	taskID, initial := f.publishFirst(t)
	snapshot := f.changes(t, "")
	assertSignalChange(t, snapshot, integrations.ChangeOpUpsert, 1, integrations.AcceptanceAccepted)
	f.assertRecall(t, 1)

	// Fail publication after the real SharedContext transaction commits.
	desktest.MustExec(t, ctx, db, `ALTER TABLE published_result_revision ADD CONSTRAINT
		test_river_reject_followup CHECK (result_ref <> 'release-e2e' OR revision = 1)`)
	f.deliver(t, knowledge.SignalV1Observe, "second", "first", knowledge.SignalV1Accepted)
	f.deliver(t, knowledge.SignalV1Observe, "second", "first", knowledge.SignalV1Duplicate)
	f.deliver(t, knowledge.SignalV1Withdraw, "tombstone", "second", knowledge.SignalV1WithdrawalRecorded)
	waitSignalRiverJob(t, f, "second", "retryable")
	f.assertRecall(t, 0)
	assertSignalChange(t, f.changes(t, snapshot.NextCursor), "", 0, "")
	f.assertOutbox(t, "tombstone", "pending", 0, false)
	assertSignalRiverIndependentItem(t, f)
	stop()

	desktest.MustExec(t, ctx, db, "ALTER TABLE published_result_revision DROP CONSTRAINT test_river_reject_followup")
	startSignalRiverTestQueue(t, f)
	waitSignalRiverJob(t, f, "second", "completed")
	waitSignalRiverJob(t, f, "tombstone", "completed")
	f.assertOutbox(t, "tombstone", "processed", 1, false)
	f.assertBasis(t, "second", "stale_input", 1)
	delta := f.changes(t, snapshot.NextCursor)
	assertSignalChange(t, delta, integrations.ChangeOpWithdraw, 3, "")
	assertSignalChange(t, f.changes(t, delta.NextCursor), "", 0, "")
	var recheck integrations.PublishedResult
	if err := db.QueryRow(ctx, `SELECT projection FROM published_result_revision
		WHERE channel_id = $1 AND revision = 2`, f.channel).Scan(&recheck); err != nil {
		t.Fatalf("load replacement projection: %v", err)
	}
	if recheck.Acceptance != integrations.AcceptanceNeedsRecheck || recheck.Summary != initial.Summary ||
		recheck.AcceptanceOrigin != initial.AcceptanceOrigin || !reflect.DeepEqual(recheck.Basis, initial.Basis) {
		t.Fatalf("replacement projection changed accepted facts: %+v", recheck)
	}

	replaySignalRiverJob(t, f, "second")
	f.assertHistory(t, taskID, initial)
}

func startSignalRiverTestQueue(t *testing.T, f *signalPipelineFixture) func() {
	t.Helper()
	queue, err := NewSignalRiverQueue(f.db)
	if err != nil {
		t.Fatal(err)
	}
	if err := queue.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	stop := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := queue.Stop(ctx); err != nil {
			t.Errorf("stop Signal River queue: %v", err)
		}
	}
	t.Cleanup(stop)
	return stop
}

func assertSignalRiverIndependentItem(t *testing.T, f *signalPipelineFixture) {
	t.Helper()
	other := *f
	other.key.Project = "pipeline-other"
	if err := other.signals.PutConnection(t.Context(), knowledge.Connection{
		Project: other.key.Project, ID: other.key.Connection, State: knowledge.ConnectionEnabled,
		Mode: knowledge.ConnectionWatch, DefaultConfidentiality: "private",
	}); err != nil {
		t.Fatal(err)
	}
	other.deliver(t, knowledge.SignalV1Observe, "first", "", knowledge.SignalV1Accepted)
	waitSignalRiverJob(t, &other, "first", "completed")
	other.assertOutbox(t, "first", "processed", 1, false)
	f.assertOutbox(t, "tombstone", "pending", 0, false)
}

func waitSignalRiverJob(t *testing.T, f *signalPipelineFixture, revision, want string) {
	t.Helper()
	waitSignalRiverCondition(t, revision+" job in state "+want, func(ctx context.Context) (bool, error) {
		var found bool
		err := f.db.QueryRow(ctx, `SELECT EXISTS (
			SELECT FROM ctx_next.river_job j JOIN signal_propagation_outbox o
			  ON j.args @> jsonb_build_object('project_id', o.project_id, 'outbox_id', o.id)
			WHERE j.kind = $1 AND j.state = $2
			  AND (o.project_id, o.connection_id, o.external_object_id, o.revision) = ($3, $4, $5, $6)
		)`, (SignalPropagationArgs{}).Kind(), want, f.key.Project, f.key.Connection, f.key.Item, revision).Scan(&found)
		return found, err
	})
}

func replaySignalRiverJob(t *testing.T, f *signalPipelineFixture, revision string) {
	t.Helper()
	ctx := t.Context()
	args := SignalPropagationArgs{ProjectID: f.key.Project}
	if err := f.db.QueryRow(ctx, `SELECT id FROM signal_propagation_outbox
		WHERE (project_id, connection_id, external_object_id, revision) = ($1, $2, $3, $4)`,
		f.key.Project, f.key.Connection, f.key.Item, revision).Scan(&args.OutboxID); err != nil {
		t.Fatal(err)
	}
	queue, err := pgops.NewRiverQueue(f.db, river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	var jobID int64
	if err := pgx.BeginFunc(ctx, f.db, func(tx pgx.Tx) error {
		// Use a different uniqueness key to force River to deliver the event again.
		result, err := queue.InsertTx(ctx, tx, args, &river.InsertOpts{UniqueOpts: river.UniqueOpts{ByQueue: true}})
		if err == nil {
			jobID = result.Job.ID
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	waitSignalRiverCondition(t, "replay job completion", func(ctx context.Context) (bool, error) {
		var completed bool
		err := f.db.QueryRow(ctx, `SELECT state = 'completed' FROM ctx_next.river_job WHERE id = $1`, jobID).Scan(&completed)
		return completed, err
	})
}

func waitSignalRiverCondition(t *testing.T, description string, check func(context.Context) (bool, error)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		ready, err := check(ctx)
		if err != nil {
			t.Fatalf("wait for %s: %v", description, err)
		}
		if ready {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("wait for %s: %v", description, ctx.Err())
		case <-ticker.C:
		}
	}
}
