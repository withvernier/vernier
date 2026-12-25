package coordination_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/pgops"
)

func newIntakeRiverFixture(t *testing.T) (*coordTestFixture, *pgops.RiverQueue, string) {
	t.Helper()
	f := newCoordinatorFixture(t)
	f.app.StopTestRiver()
	f.app.coordination().StopCoordinatorIntake()
	f.app.coordination().StopCoordinator()
	desktest.AssertRowInt(t, t.Context(), f.app.db, `SELECT current_setting('server_version_num')::int / 10000`, 17)
	if err := pgops.MigrateRiverQueue(t.Context(), f.app.db); err != nil {
		t.Fatal(err)
	}
	queue, err := pgops.NewRiverQueue(f.app.db, river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	project, err := dbgen.New(f.app.db).GetProjectIdentity(t.Context(), f.app.project)
	if err != nil {
		t.Fatalf("GetProjectIdentity: %v", err)
	}
	return f, queue, project.ProjectID
}

func TestIntakeRiverInsertTx(t *testing.T) {
	f, queue, projectID := newIntakeRiverFixture(t)
	blobSHA := insertIntakeTestBlob(t, f, "Карантинное письмо для проверки транзакционной постановки.")
	digest := coordinator.CanonicalIntakeDigest("eml", "eml:tx-test", blobSHA, coordinator.IntakeConfidentialityPublic)

	if _, err := coordination.EnqueueIntakeJobTx(t.Context(), nil, nil, coordination.IntakeJobArgs{}); err == nil {
		t.Fatal("expected error for nil queue")
	}

	for _, commit := range []bool{false, true} {
		ctx := t.Context()
		tx, err := f.app.db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()

		row, err := dbgen.New(tx).CoordinatorIntakeInsertJob(ctx, dbgen.CoordinatorIntakeInsertJobParams{
			SourceKind:       "eml",
			SourceRef:        "eml:tx-test",
			SourceBlobSha256: blobSHA,
			InputDigest:      digest,
			Confidentiality:  coordinator.IntakeConfidentialityPublic,
		})
		if err != nil {
			t.Fatal(err)
		}
		args := coordination.IntakeJobArgs{ProjectID: projectID, IntakeJobID: row.ID, InputDigest: row.InputDigest}
		first, err := coordination.EnqueueIntakeJobTx(ctx, tx, queue, args)
		if err != nil {
			t.Fatal(err)
		}
		duplicate, err := coordination.EnqueueIntakeJobTx(ctx, tx, queue, args)
		if err != nil {
			t.Fatal(err)
		}
		if first.UniqueSkippedAsDuplicate || !duplicate.UniqueSkippedAsDuplicate ||
			duplicate.Job.ID != first.Job.ID || first.Job.Queue != coordination.IntakeRiverQueue {
			t.Fatalf("unexpected insert results: first=%+v duplicate=%+v", first, duplicate)
		}
		desktest.AssertRowInt(t, ctx, f.app.db, "SELECT count(*) FROM coordinator_intake_job", 0)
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
	desktest.AssertRowInt(t, t.Context(), f.app.db, "SELECT count(*) FROM coordinator_intake_job", 1)
	desktest.AssertRowInt(t, t.Context(), f.app.db, "SELECT count(*) FROM ctx_next.river_job", 1)
}

func TestIntakeRiverScopingAndRedelivery(t *testing.T) {
	f, queue, projectID := newIntakeRiverFixture(t)
	var execCalls atomic.Int32
	f.app.coordination().SetCoordinatorIntakeExecutor(newDeterministicIntakeExecutor("Итог единичного эффекта.", &execCalls, nil, nil))

	row := insertIntakeTestRow(t, f, "jira", "jira:VRN-1167", "Публичное сообщение для проверки повторной доставки.")
	startIntakeRiverWorker(t, f.app.coordination(), false)

	// 1. Foreign ProjectID must be ignored without touching the row.
	foreign := enqueueIntakeRiverJob(t, f, queue, coordination.IntakeJobArgs{
		ProjectID:   "9d9faa2d-3c33-4aeb-8e21-5ad90ae2ee9c",
		IntakeJobID: row.ID,
		InputDigest: row.InputDigest,
	})
	awaitIntakeRiverJob(t, f, foreign.Job.ID, rivertype.JobStateCompleted)

	// 2. Mismatched input_digest must be ignored without touching the row.
	wrongDigest := enqueueIntakeRiverJob(t, f, queue, coordination.IntakeJobArgs{
		ProjectID:   projectID,
		IntakeJobID: row.ID,
		InputDigest: "0000000000000000000000000000000000000000000000000000000000000000",
	})
	awaitIntakeRiverJob(t, f, wrongDigest.Job.ID, rivertype.JobStateCompleted)

	cur, err := dbgen.New(f.app.db).CoordinatorIntakeGetJobByID(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.Status != coordinator.IntakeStatusQueued || cur.ClaimToken != nil || execCalls.Load() != 0 {
		t.Fatalf("scoped/mismatched job modified intake row: row=%+v calls=%d", cur, execCalls.Load())
	}

	// 3. Valid job runs once and commits completed state.
	validArgs := coordination.IntakeJobArgs{ProjectID: projectID, IntakeJobID: row.ID, InputDigest: row.InputDigest}
	first := enqueueIntakeRiverJob(t, f, queue, validArgs)
	awaitIntakeRiverJob(t, f, first.Job.ID, rivertype.JobStateCompleted)
	before, err := dbgen.New(f.app.db).CoordinatorIntakeGetJobByID(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	callsAfterFirst := execCalls.Load()
	if before.Status != coordinator.IntakeStatusCompleted || before.ClaimToken != nil || before.CompletedAt == nil || callsAfterFirst == 0 {
		t.Fatalf("expected completed intake job: row=%+v calls=%d", before, callsAfterFirst)
	}

	// 4. Redelivery after completion must be a single-effect no-op.
	replay := enqueueIntakeRiverJob(t, f, queue, validArgs)
	if replay.UniqueSkippedAsDuplicate {
		t.Fatal("completed job must allow re-enqueueing to test redelivery idempotency")
	}
	awaitIntakeRiverJob(t, f, replay.Job.ID, rivertype.JobStateCompleted)
	after, err := dbgen.New(f.app.db).CoordinatorIntakeGetJobByID(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if execCalls.Load() != callsAfterFirst || !after.CompletedAt.Equal(*before.CompletedAt) || string(after.IntakeBrief) != string(before.IntakeBrief) {
		t.Fatalf("redelivery produced a second effect: beforeCalls=%d afterCalls=%d", callsAfterFirst, execCalls.Load())
	}
}

func TestIntakeRiverStaleClaimToken(t *testing.T) {
	f, _, _ := newIntakeRiverFixture(t)
	q := dbgen.New(f.app.db)
	row := insertIntakeTestRow(t, f, "eml", "eml:stale-token", "Проверка отказа устаревшему claim_token.")

	firstClaim, err := q.CoordinatorIntakeClaimJob(t.Context(), dbgen.CoordinatorIntakeClaimJobParams{
		ID: row.ID, InputDigest: row.InputDigest, LeaseSeconds: 30,
	})
	if err != nil || firstClaim.ClaimToken == nil {
		t.Fatalf("first claim failed: row=%+v err=%v", firstClaim, err)
	}
	staleToken := *firstClaim.ClaimToken

	// Expire lease and claim with a fresh generation.
	if _, err := f.app.db.Exec(t.Context(), `UPDATE coordinator_intake_job SET claim_until = now() - interval '1 second' WHERE id = $1`, row.ID); err != nil {
		t.Fatal(err)
	}
	secondClaim, err := q.CoordinatorIntakeClaimJob(t.Context(), dbgen.CoordinatorIntakeClaimJobParams{
		ID: row.ID, InputDigest: row.InputDigest, LeaseSeconds: 30,
	})
	if err != nil || secondClaim.ClaimToken == nil || *secondClaim.ClaimToken == staleToken {
		t.Fatalf("expected new claim_token generation: first=%q second=%+v err=%v", staleToken, secondClaim, err)
	}

	// All claimed mutations with staleToken must be rejected with pgx.ErrNoRows.
	if _, err := q.CoordinatorIntakeRenewClaim(t.Context(), dbgen.CoordinatorIntakeRenewClaimParams{
		ID: row.ID, ClaimToken: staleToken, LeaseSeconds: 30,
	}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected ErrNoRows on stale renew, got %v", err)
	}
	if _, err := q.CoordinatorIntakeUpdateProgressClaimed(t.Context(), dbgen.CoordinatorIntakeUpdateProgressClaimedParams{
		ID: row.ID, Status: coordinator.IntakeStatusMapping, ChunkCount: 1, ClaimToken: staleToken,
	}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected ErrNoRows on stale progress, got %v", err)
	}
	if _, err := q.CoordinatorIntakeFailJobClaimed(t.Context(), dbgen.CoordinatorIntakeFailJobClaimedParams{
		ID: row.ID, Status: coordinator.IntakeStatusFailed, ValidationError: "stale", ClaimToken: staleToken,
	}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected ErrNoRows on stale fail, got %v", err)
	}
	if _, err := q.CoordinatorIntakeCompleteJobClaimed(t.Context(), dbgen.CoordinatorIntakeCompleteJobClaimedParams{
		ID: row.ID, ChunkCount: 1, IntakeBrief: json.RawMessage(`{"summary":"stale"}`), ClaimToken: staleToken,
	}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected ErrNoRows on stale complete, got %v", err)
	}

	// Current owner completes cleanly.
	completed, err := q.CoordinatorIntakeCompleteJobClaimed(t.Context(), dbgen.CoordinatorIntakeCompleteJobClaimedParams{
		ID: row.ID, ChunkCount: 1, IntakeBrief: json.RawMessage(`{"summary":"owner"}`), ClaimToken: *secondClaim.ClaimToken,
	})
	if err != nil || completed.Status != coordinator.IntakeStatusCompleted || completed.ClaimToken != nil {
		t.Fatalf("current owner completion failed: row=%+v err=%v", completed, err)
	}
}

func TestIntakeRiverTwoWorkersTakeover(t *testing.T) {
	f, queue, projectID := newIntakeRiverFixture(t)
	row := insertIntakeTestRow(t, f, "eml", "eml:two-workers", "Сообщение для проверки перехвата просроченной лизы.")

	worker1Entered := make(chan struct{}, 1)
	worker1Release := make(chan struct{})
	var worker1Calls, worker2Calls atomic.Int32

	svc1 := cloneIntakeServices(t, f)
	svc1.SetCoordinatorIntakeExecutor(newDeterministicIntakeExecutor("Устаревший результат воркера 1.", &worker1Calls, worker1Entered, worker1Release))
	svc2 := cloneIntakeServices(t, f)
	svc2.SetCoordinatorIntakeExecutor(newDeterministicIntakeExecutor("Актуальный результат воркера 2.", &worker2Calls, nil, nil))

	// Start worker 1 first so it deterministically claims the initial job.
	// Both workers register the reconciler, matching multi-worker River topology
	// where only the elected leader schedules periodic jobs.
	startIntakeRiverWorker(t, svc1, true)
	enqueueIntakeRiverJob(t, f, queue, coordination.IntakeJobArgs{
		ProjectID: projectID, IntakeJobID: row.ID, InputDigest: row.InputDigest,
	})
	select {
	case <-worker1Entered:
	case <-time.After(10 * time.Second):
		t.Fatal("worker 1 did not claim and enter execution")
	}

	claimedBy1, err := dbgen.New(f.app.db).CoordinatorIntakeGetJobByID(t.Context(), row.ID)
	if err != nil || claimedBy1.ClaimToken == nil {
		t.Fatalf("expected active claim by worker 1: row=%+v err=%v", claimedBy1, err)
	}
	token1 := *claimedBy1.ClaimToken

	// Expire worker 1's lease and start worker 2 with the periodic reconciler.
	if _, err := f.app.db.Exec(t.Context(), `UPDATE coordinator_intake_job SET claim_until = now() - interval '1 second' WHERE id = $1`, row.ID); err != nil {
		t.Fatal(err)
	}
	startIntakeRiverWorker(t, svc2, true)

	// Wait until worker 2 takes over the expired lease and completes the row.
	completed := awaitIntakeRowStatus(t, f, row.ID, coordinator.IntakeStatusCompleted)
	if completed.ClaimToken != nil || !strings.Contains(string(completed.IntakeBrief), "Актуальный результат воркера 2.") {
		t.Fatalf("expected worker 2 to complete after takeover: brief=%s claim=%v", string(completed.IntakeBrief), completed.ClaimToken)
	}
	if worker2Calls.Load() == 0 {
		t.Fatal("expected worker 2 executor to run")
	}

	// Unblock stale worker 1; its stale claim_token must not overwrite worker 2's committed result.
	close(worker1Release)
	time.Sleep(300 * time.Millisecond)

	finalRow, err := dbgen.New(f.app.db).CoordinatorIntakeGetJobByID(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finalRow.Status != coordinator.IntakeStatusCompleted || !strings.Contains(string(finalRow.IntakeBrief), "Актуальный результат воркера 2.") {
		t.Fatalf("stale worker 1 (token=%s) overwrote completed brief: %s", token1, string(finalRow.IntakeBrief))
	}
}

func TestIntakeRiverReconcilerAndRollback(t *testing.T) {
	f, _, _ := newIntakeRiverFixture(t)
	var execCalls atomic.Int32
	svc := f.app.coordination()
	svc.SetCoordinatorIntakeExecutor(newDeterministicIntakeExecutor("Сводка после сверки и отката.", &execCalls, nil, nil))

	// 1. Pre-existing durable row is picked up by RegisterIntakeReconciler without manual River insert.
	riverRow := insertIntakeTestRow(t, f, "jira", "jira:reconcile-1", "Задача до включения River.")
	workers := river.NewWorkers()
	river.AddWorker(workers, coordination.NewIntakeRiverWorker(svc.IntakeEngine()))
	runtime, err := pgops.BootstrapRiver(t.Context(), f.app.db, river.Config{
		Workers:      workers,
		Queues:       map[string]river.QueueConfig{coordination.IntakeRiverQueue: {MaxWorkers: 2}},
		PeriodicJobs: []*river.PeriodicJob{svc.IntakeEngine().RegisterIntakeReconciler(workers)},
		TestOnly:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitIntakeRowStatus(t, f, riverRow.ID, coordinator.IntakeStatusCompleted)
	callsAfterRiver := execCalls.Load()

	// 2. Safe rollback: stop River, release an expired in-flight claim, and resume legacy IntakeEngine.
	stopCtx, stopCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer stopCancel()
	if err := runtime.Stop(stopCtx); err != nil {
		t.Fatalf("stop River for rollback: %v", err)
	}

	rollbackRow := insertIntakeTestRow(t, f, "eml", "eml:rollback-2", "Задача для безопасного отката на прежний drain.")
	if _, err := f.app.db.Exec(t.Context(), `
UPDATE coordinator_intake_job
SET status = 'mapping', claim_token = gen_random_uuid(), claim_until = now() - interval '1 second'
WHERE id = $1`, rollbackRow.ID); err != nil {
		t.Fatal(err)
	}
	released, err := svc.IntakeEngine().ReleaseExpiredIntakeClaims(t.Context())
	if err != nil || released != 1 {
		t.Fatalf("expected 1 released expired claim on rollback, got released=%d err=%v", released, err)
	}
	resetRow, err := dbgen.New(f.app.db).CoordinatorIntakeGetJobByID(t.Context(), rollbackRow.ID)
	if err != nil || resetRow.Status != coordinator.IntakeStatusQueued || resetRow.ClaimToken != nil || resetRow.InputDigest != rollbackRow.InputDigest {
		t.Fatalf("unexpected row after rollback release: row=%+v err=%v", resetRow, err)
	}

	completedRollback, err := svc.ProcessCoordinatorIntakeJob(t.Context(), rollbackRow.ID)
	if err != nil {
		t.Fatalf("ProcessCoordinatorIntakeJob after rollback: %v", err)
	}
	if completedRollback.Status != coordinator.IntakeStatusCompleted || completedRollback.InputDigest != rollbackRow.InputDigest {
		t.Fatalf("unexpected rollback completion: %+v", completedRollback)
	}
	finalRollback, err := dbgen.New(f.app.db).CoordinatorIntakeGetJobByID(t.Context(), rollbackRow.ID)
	if err != nil || finalRollback.ClaimToken != nil {
		t.Fatalf("rollback row must clear claim_token: row=%+v err=%v", finalRollback, err)
	}
	if execCalls.Load() <= callsAfterRiver {
		t.Fatalf("expected fallback executor to process rollback row: before=%d after=%d", callsAfterRiver, execCalls.Load())
	}
}

func cloneIntakeServices(t *testing.T, f *coordTestFixture) *coordination.Services {
	t.Helper()
	base := f.app.coordination()
	svc := &coordination.Services{
		Workspace:    base.Workspace,
		Actions:      base.Actions,
		MergeService: base.MergeService,
		Host:         base.Host,
	}
	svc.SetCoordinatorConfigDir(f.cfgDir)
	svc.SetCoordinatorSupervisor(f.sup)
	t.Cleanup(func() {
		svc.StopCoordinatorIntake()
		svc.StopCoordinator()
	})
	return svc
}

func startIntakeRiverWorker(t *testing.T, svc *coordination.Services, withReconciler bool) {
	t.Helper()
	workers := river.NewWorkers()
	river.AddWorker(workers, coordination.NewIntakeRiverWorker(svc.IntakeEngine()))
	cfg := river.Config{
		Workers:              workers,
		Queues:               map[string]river.QueueConfig{coordination.IntakeRiverQueue: {MaxWorkers: 1}},
		JobTimeout:           15 * time.Second,
		RescueStuckJobsAfter: 20 * time.Second,
		TestOnly:             true,
	}
	if withReconciler {
		cfg.PeriodicJobs = []*river.PeriodicJob{svc.IntakeEngine().RegisterIntakeReconciler(workers)}
	}
	queue, err := pgops.NewRiverQueue(svc.DB, cfg)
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

func newDeterministicIntakeExecutor(summary string, calls *atomic.Int32, entered chan<- struct{}, release <-chan struct{}) coordinator.IntakeExecutor {
	return stubDeskIntakeExec{fn: func(ctx context.Context, prof coordinator.RunnerProfile, prompt string) (string, error) {
		if err := coordinator.ValidateZeroToolProfile(prof); err != nil {
			return "", err
		}
		calls.Add(1)
		if entered != nil {
			select {
			case entered <- struct{}{}:
			default:
			}
		}
		if release != nil {
			select {
			case <-release:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		if strings.Contains(prompt, "Reduce phase") {
			raw, _ := json.Marshal(coordinator.ReducePayload{
				SuggestedTaskKey: "VRN-1167",
				Intent:           "status_update",
				Summary:          summary,
				Claims:           []coordinator.IntakeClaim{{Statement: "Проверка River intake", QuoteSpan: coordinator.QuoteSpan{Start: 0, End: 10}, Polarity: "asserts"}},
				RiskSignals:      []string{},
				Entities:         []string{"internal/desk/orchestration/coordination/intake_river_worker.go"},
			})
			return string(raw), nil
		}
		raw, _ := json.Marshal(coordinator.ChunkExtract{
			ChunkIndex:       0,
			SuggestedTaskKey: "VRN-1167",
			Intent:           "status_update",
			Claims:           []coordinator.IntakeClaim{{Statement: summary, QuoteSpan: coordinator.QuoteSpan{Start: 0, End: 10}, Polarity: "asserts"}},
			RiskSignals:      []string{},
			Entities:         []string{"internal/desk/orchestration/coordination/intake_river_worker.go"},
		})
		return string(raw), nil
	}}
}

func insertIntakeTestBlob(t *testing.T, f *coordTestFixture, body string) string {
	t.Helper()
	sha := coordinator.CanonicalIntakeDigest("blob", "raw", body, coordinator.IntakeConfidentialityPublic)
	if _, err := dbgen.New(f.app.db).ZoneInsertBlob(t.Context(), dbgen.ZoneInsertBlobParams{
		Sha256:    sha,
		MediaType: "text/plain; charset=utf-8",
		SizeBytes: int64(len(body)),
		Data:      []byte(body),
	}); err != nil {
		t.Fatalf("ZoneInsertBlob: %v", err)
	}
	return sha
}

func insertIntakeTestRow(t *testing.T, f *coordTestFixture, sourceKind, sourceRef, body string) dbgen.CoordinatorIntakeJob {
	t.Helper()
	sha := insertIntakeTestBlob(t, f, body)
	digest := coordinator.CanonicalIntakeDigest(sourceKind, sourceRef, sha, coordinator.IntakeConfidentialityPublic)
	row, err := dbgen.New(f.app.db).CoordinatorIntakeInsertJob(t.Context(), dbgen.CoordinatorIntakeInsertJobParams{
		SourceKind:       sourceKind,
		SourceRef:        sourceRef,
		SourceBlobSha256: sha,
		InputDigest:      digest,
		Confidentiality:  coordinator.IntakeConfidentialityPublic,
	})
	if err != nil {
		t.Fatalf("CoordinatorIntakeInsertJob: %v", err)
	}
	return row
}

func enqueueIntakeRiverJob(t *testing.T, f *coordTestFixture, queue *pgops.RiverQueue, args coordination.IntakeJobArgs) *rivertype.JobInsertResult {
	t.Helper()
	tx, err := f.app.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	res, err := coordination.EnqueueIntakeJobTx(t.Context(), tx, queue, args)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	return res
}

func awaitIntakeRiverJob(t *testing.T, f *coordTestFixture, id int64, want rivertype.JobState) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		var state rivertype.JobState
		if err := f.app.db.QueryRow(ctx, `SELECT state::text FROM ctx_next.river_job WHERE id = $1`, id).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("intake river job %d did not reach %s (last=%s)", id, want, state)
		case <-ticker.C:
		}
	}
}

func awaitIntakeRowStatus(t *testing.T, f *coordTestFixture, id int64, want string) dbgen.CoordinatorIntakeJob {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	q := dbgen.New(f.app.db)
	for {
		row, err := q.CoordinatorIntakeGetJobByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if row.Status == want {
			return row
		}
		select {
		case <-ctx.Done():
			t.Fatalf("intake row %d did not reach status %q (last=%q err=%q)", id, want, row.Status, row.ValidationError)
		case <-ticker.C:
		}
	}
}
