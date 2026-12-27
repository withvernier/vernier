package coordination_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/desktest"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/pgops"
	"vernier/internal/desk/reviewpolicy"
)

func newA4VetoRiverFixture(t *testing.T) (*mergeFixture, *pgops.RiverQueue, string) {
	t.Helper()
	f := newMergeFixture(t)
	ctx := t.Context()
	desktest.AssertRowInt(t, ctx, f.app.db, `SELECT current_setting('server_version_num')::int / 10000`, 17)
	if err := pgops.MigrateRiverQueue(ctx, f.app.db); err != nil {
		t.Fatal(err)
	}
	q := dbgen.New(f.app.db)
	if err := q.CoordinatorEnsureSettings(ctx); err != nil {
		t.Fatal(err)
	}
	// Keep chief_enabled=true so manual approval in setup does not trigger legacy SchedulePostCommitA4.
	setChiefEnabledForTest(t, f, true)
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		AutoStage:        strPtr(coord.AutoStageMerge),
		MaxAutoRisk:      strPtr(coord.AutoRiskStandard),
		AuditSamplePct:   intPtr(0),
		MergeVetoSeconds: intPtr(2),
	})
	project, err := q.GetProjectIdentity(ctx, f.app.project)
	if err != nil {
		t.Fatal(err)
	}
	queue, err := pgops.NewRiverQueue(f.app.db, river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return f, queue, project.ProjectID
}

func setupGreenA4VetoCandidate(
	t *testing.T, f *mergeFixture, title, branch, rel, body string, vetoUntil time.Time,
) (dbgen.AutonomyAuditLog, string, string) {
	t.Helper()
	ctx := t.Context()
	repo := f.app.repos[f.app.project]
	mainBefore := f.git("rev-parse", "main")
	tid := f.post(t, Command{Action: "create", Repo: repo.Key, Title: title}, 200)
	f.read(t)
	planRes := postActionRes(t, f, Command{
		Action: "plan",
		Task:   tid,
		Rows:   []Criteria{{Text: title, Paths: []string{rel}, RequiredChecks: []string{"unit"}}},
	})
	postActionRes(t, f, Command{Action: "approve", ID: planRes.Request, Body: "ok"})
	reqID, sha := submitGreenPartCoord(t, f, tid, branch, "main", rel, body)
	postActionRes(t, f, Command{Action: "approve", ID: reqID, Body: "ok"})

	yes := true
	snap := coord.AutonomyGateSnapshot{
		AutonomyGateInput: coord.AutonomyGateInput{
			Stage:             "A4",
			ItemKind:          "merge",
			TaskID:            tid,
			PartKey:           "R1",
			PlanVersion:       1,
			RequestID:         reqID,
			Risk:              reviewpolicy.RiskLow,
			Paths:             []string{rel},
			DiffLOC:           5,
			EvaluatorPassed:   &yes,
			TreeSHAMatched:    &yes,
			TestGuardPassed:   &yes,
			ReflexionPassed:   &yes,
			ErosionPassed:     &yes,
			MergeChecksPassed: &yes,
		},
		PlannedCommits:    []string{sha},
		PlannedHeadSHA:    sha,
		PlannedTargetHead: mainBefore,
	}
	snapJSON, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	vt := vetoUntil.UTC()
	row, err := dbgen.New(f.app.db).AutonomyInsertAuditLog(ctx, dbgen.AutonomyInsertAuditLogParams{
		TaskID:       tid,
		PartKey:      "R1",
		PlanVersion:  1,
		RequestID:    reqID,
		Stage:        "A4",
		Action:       "veto_queued",
		ActorID:      coordination.AutonomyActorSystem,
		AutonomyMode: coordination.AutonomyModeGreenAutopilot,
		RiskTier:     string(reviewpolicy.RiskLow),
		CommitSha:    sha,
		SourceBranch: branch,
		TargetBranch: "main",
		PreMergeSha:  mainBefore,
		Status:       "veto_pending",
		VetoUntil:    &vt,
		Reason:       "Окно вето River A4",
		GateSnapshot: snapJSON,
	})
	if err != nil {
		t.Fatal(err)
	}
	return row, sha, mainBefore
}

func startA4VetoRiverWorker(t *testing.T, f *mergeFixture, withReconciler bool) *pgops.RiverQueue {
	t.Helper()
	workers := river.NewWorkers()
	autonomy := f.app.coordination().AutonomyEngine()
	river.AddWorker(workers, coordination.NewA4VetoRiverWorker(autonomy))
	cfg := river.Config{
		Workers: workers,
		Queues: map[string]river.QueueConfig{
			coordination.AutonomyVetoRiverQueue: {MaxWorkers: 2},
		},
		JobTimeout:           10 * time.Second,
		RescueStuckJobsAfter: 12 * time.Second,
		TestOnly:             true,
	}
	if withReconciler {
		cfg.PeriodicJobs = []*river.PeriodicJob{autonomy.RegisterA4VetoReconciler(workers)}
	}
	queue, err := pgops.NewRiverQueue(f.app.db, cfg)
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
	return queue
}

func enqueueA4VetoJob(
	t *testing.T, f *mergeFixture, queue *pgops.RiverQueue, projectID string, auditID int64, vetoUntil *time.Time,
) *rivertype.JobInsertResult {
	t.Helper()
	ctx := t.Context()
	tx, err := f.app.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	res, err := coordination.EnqueueA4VetoJobTx(ctx, tx, queue, coordination.A4VetoJobArgs{
		ProjectID: projectID,
		AuditID:   auditID,
	}, vetoUntil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return res
}

func awaitA4VetoRiverJob(t *testing.T, f *mergeFixture, id int64, want rivertype.JobState) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(25 * time.Millisecond)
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
			t.Fatalf("river job %d did not reach %s (last=%s)", id, want, state)
		case <-ticker.C:
		}
	}
}

func awaitAuditStatus(t *testing.T, f *mergeFixture, id int64, want string) dbgen.AutonomyAuditLog {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		row, err := dbgen.New(f.app.db).AutonomyGetAuditByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if row.Status == want {
			return row
		}
		select {
		case <-ctx.Done():
			t.Fatalf("audit %d did not reach status %q: got %+v", id, want, row)
		case <-ticker.C:
		}
	}
}

func TestA4VetoRiverInsertTx(t *testing.T) {
	f, queue, projectID := newA4VetoRiverFixture(t)
	ctx := t.Context()
	mustExec(t, ctx, f.app.db, `DELETE FROM autonomy_audit_log`)
	vetoUntil := time.Now().UTC().Add(5 * time.Second).Truncate(time.Second)

	for _, commit := range []bool{false, true} {
		tx, err := f.app.db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		row, err := dbgen.New(tx).AutonomyInsertAuditLog(ctx, dbgen.AutonomyInsertAuditLogParams{
			Stage: "A4", Action: "veto_queued", ActorID: coordination.AutonomyActorSystem,
			AutonomyMode: coordination.AutonomyModeGreenAutopilot, RiskTier: string(reviewpolicy.RiskLow),
			CommitSha: "deadbeef", SourceBranch: "feat/tx", TargetBranch: "main",
			Status: "veto_pending", VetoUntil: &vetoUntil, Reason: "tx check", GateSnapshot: json.RawMessage(`{}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		args := coordination.A4VetoJobArgs{ProjectID: projectID, AuditID: row.ID}
		first, err := coordination.EnqueueA4VetoJobTx(ctx, tx, queue, args, &vetoUntil)
		if err != nil {
			t.Fatal(err)
		}
		dup, err := coordination.EnqueueA4VetoJobTx(ctx, tx, queue, args, &vetoUntil)
		if err != nil {
			t.Fatal(err)
		}
		if first.UniqueSkippedAsDuplicate || !dup.UniqueSkippedAsDuplicate || dup.Job.ID != first.Job.ID {
			t.Fatalf("unexpected dedupe results: first=%+v dup=%+v", first, dup)
		}
		if first.Job.Queue != coordination.AutonomyVetoRiverQueue || first.Job.State != rivertype.JobStateScheduled {
			t.Fatalf("expected scheduled job in %s, got queue=%s state=%s", coordination.AutonomyVetoRiverQueue, first.Job.Queue, first.Job.State)
		}
		if !first.Job.ScheduledAt.Equal(vetoUntil) {
			t.Fatalf("scheduled_at=%v want %v", first.Job.ScheduledAt, vetoUntil)
		}
		// Uncommitted rows must not be visible outside tx.
		desktest.AssertRowInt(t, ctx, f.app.db, `SELECT count(*) FROM autonomy_audit_log`, 0)
		desktest.AssertRowInt(t, ctx, f.app.db, `SELECT count(*) FROM ctx_next.river_job`, 0)
		if commit {
			err = tx.Commit(ctx)
		} else {
			err = tx.Rollback(ctx)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	desktest.AssertRowInt(t, ctx, f.app.db, `SELECT count(*) FROM autonomy_audit_log WHERE status = 'veto_pending'`, 1)
	desktest.AssertRowInt(t, ctx, f.app.db, `SELECT count(*) FROM ctx_next.river_job WHERE queue = 'autonomy_veto' AND state = 'scheduled'`, 1)
}

func TestA4VetoRiverDeadlineAndReplay(t *testing.T) {
	f, queue, projectID := newA4VetoRiverFixture(t)
	vetoUntil := time.Now().UTC().Add(1200 * time.Millisecond)
	row, sha, mainBefore := setupGreenA4VetoCandidate(t, f, "River deadline", "feat/veto-deadline", "docs/veto-deadline.md", "# deadline\n", vetoUntil)

	// Foreign project job must be ignored.
	foreign := enqueueA4VetoJob(t, f, queue, "9d9faa2d-3c33-4aeb-8e21-5ad90ae2ee9c", row.ID, nil)
	startA4VetoRiverWorker(t, f, false)
	awaitA4VetoRiverJob(t, f, foreign.Job.ID, rivertype.JobStateCompleted)
	if head := f.git("rev-parse", "main"); head != mainBefore {
		t.Fatalf("foreign project job merged main: got %s want %s", head, mainBefore)
	}

	// Enqueue with ScheduledAt=veto_until and verify merge waits until deadline.
	job := enqueueA4VetoJob(t, f, queue, projectID, row.ID, &vetoUntil)
	if time.Now().Before(vetoUntil.Add(-200 * time.Millisecond)) {
		if head := f.git("rev-parse", "main"); head != mainBefore {
			t.Fatalf("merged before veto_until deadline: got %s want %s", head, mainBefore)
		}
	}
	awaitA4VetoRiverJob(t, f, job.Job.ID, rivertype.JobStateCompleted)
	merged := awaitAuditStatus(t, f, row.ID, "merged")
	if merged.ClaimToken != nil || merged.ClaimUntil != nil {
		t.Fatalf("merged row must release claim lease: %+v", merged)
	}
	if merged.UpdatedAt.Before(vetoUntil.Add(-50 * time.Millisecond)) {
		t.Fatalf("merge completed before veto_until: updated_at=%v veto_until=%v", merged.UpdatedAt, vetoUntil)
	}
	if head := f.git("rev-parse", "main"); head != sha {
		t.Fatalf("main HEAD=%s want %s", head, sha)
	}

	// Replay / duplicate delivery after completion must not merge a second time.
	replay := enqueueA4VetoJob(t, f, queue, projectID, row.ID, nil)
	if replay.UniqueSkippedAsDuplicate {
		t.Fatal("completed job must allow re-enqueuing to test idempotent replay")
	}
	awaitA4VetoRiverJob(t, f, replay.Job.ID, rivertype.JobStateCompleted)
	after, err := dbgen.New(f.app.db).AutonomyGetAuditByID(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.MergedSha != merged.MergedSha || f.git("rev-parse", "main") != sha {
		t.Fatalf("replay altered merged state: before=%+v after=%+v", merged, after)
	}
	if cnt := f.git("rev-list", "--count", mainBefore+"..main"); cnt != "1" {
		t.Fatalf("expected exactly 1 merged commit, got %s", cnt)
	}
}

func TestA4VetoRiverOperatorCancel(t *testing.T) {
	f, queue, projectID := newA4VetoRiverFixture(t)
	vetoUntil := time.Now().UTC().Add(1500 * time.Millisecond)
	row, _, mainBefore := setupGreenA4VetoCandidate(t, f, "River cancel", "feat/veto-cancel", "docs/veto-cancel.md", "# cancel\n", vetoUntil)
	job := enqueueA4VetoJob(t, f, queue, projectID, row.ID, &vetoUntil)

	rec := callAutonomyAPI(t, f, false, http.MethodPost, "/api/coordinator/autonomy/veto", coordination.CoordinatorAutonomyActionRequest{
		ID:     row.ID,
		Reason: "Оператор отменил автослияние",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/coordinator/autonomy/veto HTTP %d: %s", rec.Code, rec.Body.String())
	}

	// Advance job to available immediately and run worker: operator veto must take priority.
	mustExec(t, t.Context(), f.app.db, `UPDATE ctx_next.river_job SET state = 'available', scheduled_at = now() WHERE id = $1`, job.Job.ID)
	startA4VetoRiverWorker(t, f, false)
	awaitA4VetoRiverJob(t, f, job.Job.ID, rivertype.JobStateCompleted)

	finalRow, err := dbgen.New(f.app.db).AutonomyGetAuditByID(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finalRow.Status != "vetoed" || finalRow.ClaimToken != nil {
		t.Fatalf("operator veto must remain vetoed with no claim: %+v", finalRow)
	}
	if head := f.git("rev-parse", "main"); head != mainBefore {
		t.Fatalf("cancelled veto must not merge main: got %s want %s", head, mainBefore)
	}
}

func TestA4VetoRiverTwoWorkersAndStaleClaim(t *testing.T) {
	f, _, _ := newA4VetoRiverFixture(t)
	ctx := t.Context()
	due := time.Now().UTC().Add(-time.Second)
	row, sha, mainBefore := setupGreenA4VetoCandidate(t, f, "River two workers", "feat/veto-race", "docs/veto-race.md", "# race\n", due)

	// Acquire a claim lease and expire it to verify stale claim_token rejection + reconciler recovery.
	q := dbgen.New(f.app.db)
	claimed, err := q.AutonomyClaimDueVeto(ctx, dbgen.AutonomyClaimDueVetoParams{LeaseSeconds: 30, ID: row.ID})
	if err != nil || claimed.ClaimToken == nil {
		t.Fatalf("AutonomyClaimDueVeto failed: err=%v row=%+v", err, claimed)
	}
	staleToken := *claimed.ClaimToken
	mustExec(t, ctx, f.app.db, `UPDATE autonomy_audit_log SET claim_until = now() - interval '1 second' WHERE id = $1`, row.ID)

	// Stale claim_token must be rejected before any side-effect.
	if _, err := q.AutonomyRenewVetoClaim(ctx, dbgen.AutonomyRenewVetoClaimParams{
		LeaseSeconds: 30, ID: row.ID, ClaimToken: staleToken,
	}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected expired claim_token renew to fail with ErrNoRows, got %v", err)
	}

	// Start two independent River workers (both capable of handling queue jobs) racing on PG17.
	startA4VetoRiverWorker(t, f, true)
	startA4VetoRiverWorker(t, f, true)

	merged := awaitAuditStatus(t, f, row.ID, "merged")
	if merged.ClaimToken != nil || merged.ClaimUntil != nil {
		t.Fatalf("merged row must clear claim columns: %+v", merged)
	}
	if head := f.git("rev-parse", "main"); head != sha {
		t.Fatalf("main HEAD=%s want %s", head, sha)
	}
	if cnt := f.git("rev-list", "--count", mainBefore+"..main"); cnt != "1" {
		t.Fatalf("two workers must produce exactly 1 merge, got %s", cnt)
	}
	if _, err := q.AutonomyMarkMergedClaimed(ctx, dbgen.AutonomyMarkMergedClaimedParams{
		ID: row.ID, ClaimToken: staleToken, PreMergeSha: mainBefore, MergedSha: sha,
		Reason: "stale", GateSnapshot: row.GateSnapshot,
	}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("stale claim_token must be rejected on AutonomyMarkMergedClaimed: got %v", err)
	}
	if _, err := q.AutonomyMarkVetoedClaimed(ctx, dbgen.AutonomyMarkVetoedClaimedParams{
		ID: row.ID, ClaimToken: staleToken, Reason: "stale",
	}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("stale claim_token must be rejected on AutonomyMarkVetoedClaimed: got %v", err)
	}
}

func TestA4VetoRiverCommitDrift(t *testing.T) {
	f, queue, projectID := newA4VetoRiverFixture(t)
	due := time.Now().UTC().Add(-time.Second)
	row, shaA, mainBefore := setupGreenA4VetoCandidate(t, f, "River drift A", "feat/veto-drift", "docs/veto-drift-a.md", "# A\n", due)

	// Stack commit B on the same branch during the veto window to introduce commit drift.
	repo := f.app.repos[f.app.project]
	tidB := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "River drift B"}, 200)
	f.read(t)
	planB := postActionRes(t, f, Command{
		Action: "plan",
		Task:   tidB,
		Rows:   []Criteria{{Text: "Drift B", Paths: []string{"docs/veto-drift-b.md"}, RequiredChecks: []string{"unit"}}},
	})
	postActionRes(t, f, Command{Action: "approve", ID: planB.Request, Body: "ok"})
	reqB, _ := submitGreenPartCoord(t, f, tidB, "feat/veto-drift", shaA, "docs/veto-drift-b.md", "# B\n")
	postActionRes(t, f, Command{Action: "approve", ID: reqB, Body: "ok"})

	job := enqueueA4VetoJob(t, f, queue, projectID, row.ID, nil)
	startA4VetoRiverWorker(t, f, false)
	awaitA4VetoRiverJob(t, f, job.Job.ID, rivertype.JobStateCompleted)

	finalRow := awaitAuditStatus(t, f, row.ID, "vetoed")
	if !strings.Contains(finalRow.Reason, "Состав коммитов изменился") || finalRow.ClaimToken != nil {
		t.Fatalf("expected drift veto with cleared claim, got %+v", finalRow)
	}
	if head := f.git("rev-parse", "main"); head != mainBefore {
		t.Fatalf("drifted branch must NOT be merged into main: got %s want %s", head, mainBefore)
	}
}

func TestA4VetoRiverFailClosedRollback(t *testing.T) {
	f, queue, projectID := newA4VetoRiverFixture(t)
	ctx := t.Context()
	vetoUntil := time.Now().UTC().Add(3 * time.Second)
	row, _, mainBefore := setupGreenA4VetoCandidate(t, f, "River rollback", "feat/veto-rollback", "docs/veto-rollback.md", "# rollback\n", vetoUntil)
	job := enqueueA4VetoJob(t, f, queue, projectID, row.ID, &vetoUntil)

	// Simulate an interrupted River worker that left an expired claim lease behind.
	mustExec(t, ctx, f.app.db,
		`UPDATE autonomy_audit_log SET claim_token = gen_random_uuid(), claim_until = now() - interval '1 second' WHERE id = $1`,
		row.ID,
	)

	rolledBack, err := f.app.coordination().AutonomyEngine().RollbackA4VetoRiver(ctx)
	if err != nil || rolledBack != 1 {
		t.Fatalf("RollbackA4VetoRiver() = (%d, %v), want (1, nil)", rolledBack, err)
	}
	afterRollback, err := dbgen.New(f.app.db).AutonomyGetAuditByID(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterRollback.Status != "vetoed" || afterRollback.ClaimToken != nil || afterRollback.ClaimUntil != nil {
		t.Fatalf("rollback must fail-closed to vetoed with cleared claim: %+v", afterRollback)
	}
	if head := f.git("rev-parse", "main"); head != mainBefore {
		t.Fatalf("rollback must not merge main: got %s want %s", head, mainBefore)
	}

	// Even if a queued River job runs after rollback, it must remain a safe no-op.
	mustExec(t, ctx, f.app.db, `UPDATE ctx_next.river_job SET state = 'available', scheduled_at = now() WHERE id = $1`, job.Job.ID)
	startA4VetoRiverWorker(t, f, false)
	awaitA4VetoRiverJob(t, f, job.Job.ID, rivertype.JobStateCompleted)
	if head := f.git("rev-parse", "main"); head != mainBefore {
		t.Fatalf("post-rollback job must not merge main: got %s want %s", head, mainBefore)
	}
}

func TestA4VetoRiverWorkerTimeoutExceedsLease(t *testing.T) {
	w := coordination.NewA4VetoRiverWorker(nil)
	got := w.Timeout(nil)
	if got < 6*time.Minute {
		t.Fatalf("A4VetoRiverWorker.Timeout() = %v, want >= 6m to avoid l4_interrupted on L4 verification", got)
	}
}
