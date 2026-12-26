package desk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"vernier/internal/coordinator"
	"vernier/internal/desk/auth"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/knowledge"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/pgops"
)

func TestRiverRuntimeLiveWiring(t *testing.T) {
	requireDeskPostgres(t)
	t.Setenv("VRN_COORDINATOR_CONFIG_DIR", t.TempDir())
	app := openSharedProjectApp(t, newTempDeskDir(t, "river-runtime-"), initTestGitRepo(t), "main")
	if _, err := pgops.VerifyPGMajorVersion(t.Context(), app.db, 17); err != nil {
		t.Fatal(err)
	}
	t.Run("HTTP propagation and graceful shutdown", func(t *testing.T) {
		testRiverRuntimeSignal(t, app)
	})
	t.Run("Task Attention worker registration", testRiverRuntimeAttention)
	t.Run("Coordinator Intake worker registration, drain, and rollback", testRiverRuntimeIntake)
	t.Run("Autonomy A4 Veto worker registration, deadline, and rollback", testRiverRuntimeA4Veto)
}

func testRiverRuntimeSignal(t *testing.T, app *App) {
	t.Helper()
	key := knowledge.SignalV1ItemKey{Project: projectIDForIdentity(app), Connection: "tracker", Item: "milestones/launch"}
	pipeline := signalPipelineFixture{key: key}
	pipeline.attach(app.db)
	if err := pipeline.signals.PutConnection(t.Context(), knowledge.Connection{
		Project: key.Project, ID: key.Connection, State: knowledge.ConnectionEnabled, Mode: knowledge.ConnectionWatch,
	}); err != nil {
		t.Fatal(err)
	}
	ConfigureServer(app, ServerConfig{Mode: ModeRemote, PublicOrigin: signalsTestOrigin})
	ingress := signalsHTTPFixture{
		handler: app.Handler("desk.example.test"), identity: credentials(app).IdentityStore(), project: key.Project,
	}
	token := ingress.mint(t, auth.TokenPrefixConnector, []string{key.Project}, signalConnectionScope+key.Connection).Token
	first := signalHTTPEnvelope(t, key.Item, "before-start", "")
	ingress.deliver(t, token, first, 200, knowledge.SignalV1Accepted, "before-start")
	pipeline.assertOutbox(t, "before-start", "pending", 0, false)

	app.StartCoordinator()
	app.StartCoordinator()
	waitRiverRuntimeSchema(t, app.db)
	waitSignalRiverJob(t, &pipeline, "before-start", "completed")
	pipeline.assertOutbox(t, "before-start", "processed", 1, false)
	ingress.deliver(t, token, first, 200, knowledge.SignalV1Duplicate, "before-start")
	pipeline.retainSummary(t, "before-start")
	pipeline.assertRecall(t, 1)

	assertRiverRuntimeDrains(t, app, &pipeline, func() {
		second := signalHTTPEnvelope(t, key.Item, "live", "before-start")
		ingress.deliver(t, token, second, 200, knowledge.SignalV1Accepted, "live")
	})
}

func assertRiverRuntimeDrains(t *testing.T, app *App, pipeline *signalPipelineFixture, deliver func()) {
	t.Helper()
	ctx := t.Context()
	observer, err := pgxpool.NewWithConfig(ctx, app.db.Config())
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close()
	blocker, err := observer.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocker.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := blocker.Exec(ctx, `SELECT 1 FROM shared_context_entry
		WHERE project_id = $1 AND source_uri = 'urn:summary:launch' FOR UPDATE`, pipeline.key.Project); err != nil {
		t.Fatal(err)
	}
	deliver()
	waitSignalRiverJob(t, pipeline, "live", "running")

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		app.Close()
	}()
	select {
	case <-app.warmupCtx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Desk did not initiate background shutdown")
	}
	select {
	case <-closed:
		t.Fatal("Desk closed while the signal job was blocked")
	case <-time.After(100 * time.Millisecond):
	}
	if err := blocker.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-time.After(15 * time.Second):
		t.Fatal("Desk did not close after the signal job drained")
	}

	pipeline.attach(observer)
	waitSignalRiverJob(t, pipeline, "live", "completed")
	pipeline.assertOutbox(t, "live", "processed", 1, false)
	pipeline.assertRecall(t, 0)
	if app.riverState.Load() != nil {
		t.Fatal("closed Desk retained its dispatcher wake channel")
	}
	if app.AttentionRiverActive() {
		t.Fatal("closed Desk reported River as active")
	}
}

func testRiverRuntimeAttention(t *testing.T) {
	f := newProjectFixture(t)
	task := f.post(t, Command{Action: "create", Title: "River attention"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Review the update"}}}, 200)
	f.post(t, Command{Action: "receive", Task: task, Part: "R1", Title: "Update", Body: "Check the latest requirement."}, 200)

	project := projectIDForIdentity(f.app)
	rows, err := dbgen.New(f.app.db).ListTaskAttention(t.Context(), dbgen.ListTaskAttentionParams{ProjectID: project, TaskID: task})
	if err != nil || len(rows) != 1 || rows[0].Status != "pending" {
		t.Fatalf("want one pending attention obligation, got %+v, error %v", rows, err)
	}
	var jobID int64
	if err := f.app.db.QueryRow(t.Context(), `SELECT id FROM ctx_next.river_job
		WHERE queue = $1 AND kind = 'task_attention_delivery'
			AND args->>'project_id' = $2 AND (args->>'attention_id')::bigint = $3`,
		coordination.AttentionRiverQueue, project, rows[0].ID).Scan(&jobID); err != nil || jobID <= 0 {
		t.Fatalf("want transactionally enqueued attention River job, got id=%d err=%v", jobID, err)
	}
	if dupID := insertLiveAttentionJob(t, f.app.db, coordination.AttentionJobArgs{ProjectID: project, AttentionID: rows[0].ID}); dupID != jobID {
		t.Fatalf("duplicate attention River enqueue = %d, want existing job %d", dupID, jobID)
	}

	f.app.StartCoordinator()
	waitRiverRuntimeActive(t, f.app)
	waitSignalRiverCondition(t, "River attention escalation", func(ctx context.Context) (bool, error) {
		var routed bool
		err := f.app.db.QueryRow(ctx, `SELECT j.state = 'completed' AND a.status = 'escalated' AND a.outcome_ref IS NOT NULL
			FROM ctx_next.river_job j CROSS JOIN task_attention a WHERE j.id = $1 AND a.id = $2`, jobID, rows[0].ID).Scan(&routed)
		return routed, err
	})
}

func waitRiverRuntimeSchema(t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	waitSignalRiverCondition(t, "River bootstrap", func(ctx context.Context) (bool, error) {
		var ready bool
		err := db.QueryRow(ctx, "SELECT to_regclass('ctx_next.river_job') IS NOT NULL").Scan(&ready)
		return ready, err
	})
}

func waitRiverRuntimeActive(t *testing.T, app *App) {
	t.Helper()
	waitRiverRuntimeSchema(t, app.db)
	waitSignalRiverCondition(t, "River runtime active", func(context.Context) (bool, error) {
		return app.AttentionRiverActive(), nil
	})
}

type stubRuntimeIntakeExec struct {
	fn func(ctx context.Context, prof coordinator.RunnerProfile, prompt string) (string, error)
}

func (s stubRuntimeIntakeExec) Execute(ctx context.Context, prof coordinator.RunnerProfile, prompt string) (string, error) {
	return s.fn(ctx, prof, prompt)
}

func testRiverRuntimeIntake(t *testing.T) {
	f := newProjectFixture(t)
	t.Setenv("VRN_COORDINATOR_CONFIG_DIR", t.TempDir())
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	f.app.coordination().SetCoordinatorIntakeExecutor(stubRuntimeIntakeExec{fn: func(ctx context.Context, prof coordinator.RunnerProfile, prompt string) (string, error) {
		if err := coordinator.ValidateZeroToolProfile(prof); err != nil {
			return "", err
		}
		if strings.Contains(prompt, "DRAIN_BLOCKED_JOB") {
			select {
			case entered <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		raw, _ := json.Marshal(coordinator.ChunkExtract{
			ChunkIndex: 0, SuggestedTaskKey: "VRN-1167", Intent: "status_update",
			Claims: []coordinator.IntakeClaim{{Statement: "Живая обработка через River", QuoteSpan: coordinator.QuoteSpan{Start: 0, End: 10}, Polarity: "asserts"}},
		})
		return string(raw), nil
	}})

	f.app.StartCoordinator()
	waitRiverRuntimeActive(t, f.app)

	job1, err := f.app.coordination().EnqueueCoordinatorIntake(t.Context(), coordination.CoordinatorIntakeEnqueueRequest{
		SourceKind: "eml", SourceRef: "eml:river-live-1", Body: "Быстрое письмо через River.", Confidentiality: "public",
	})
	if err != nil {
		t.Fatalf("EnqueueCoordinatorIntake(1): %v", err)
	}
	waitSignalRiverCondition(t, "intake job 1 completed via River", func(ctx context.Context) (bool, error) {
		var ok bool
		err := f.app.db.QueryRow(ctx, `SELECT j.state = 'completed' AND i.status = 'completed' AND i.claim_token IS NULL
			FROM ctx_next.river_job j CROSS JOIN coordinator_intake_job i
			WHERE j.queue = $1 AND j.kind = 'coordinator_intake_process'
				AND (j.args->>'intake_job_id')::bigint = $2 AND i.id = $2`,
			coordination.IntakeRiverQueue, job1.ID).Scan(&ok)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return ok, err
	})

	observer, err := pgxpool.NewWithConfig(t.Context(), f.app.db.Config())
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close()

	job2, err := f.app.coordination().EnqueueCoordinatorIntake(t.Context(), coordination.CoordinatorIntakeEnqueueRequest{
		SourceKind: "jira", SourceRef: "jira:river-drain-2", Body: "DRAIN_BLOCKED_JOB письмо для проверки дренирования.", Confidentiality: "public",
	})
	if err != nil {
		t.Fatalf("EnqueueCoordinatorIntake(2): %v", err)
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("intake River worker did not start drain test job")
	}

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		f.app.Close()
	}()
	select {
	case <-f.app.warmupCtx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Desk did not initiate shutdown for intake drain")
	}
	select {
	case <-closed:
		t.Fatal("Desk closed while intake River job was still running")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	select {
	case <-closed:
	case <-time.After(15 * time.Second):
		t.Fatal("Desk did not close after intake River job drained")
	}

	waitSignalRiverCondition(t, "intake job 2 drained to completed", func(ctx context.Context) (bool, error) {
		var ok bool
		err := observer.QueryRow(ctx, `SELECT j.state = 'completed' AND i.status = 'completed' AND i.claim_token IS NULL
			FROM ctx_next.river_job j CROSS JOIN coordinator_intake_job i
			WHERE j.queue = $1 AND j.kind = 'coordinator_intake_process'
				AND (j.args->>'intake_job_id')::bigint = $2 AND i.id = $2`,
			coordination.IntakeRiverQueue, job2.ID).Scan(&ok)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return ok, err
	})

	testRiverRuntimeIntakeRollback(t)
}

func testRiverRuntimeIntakeRollback(t *testing.T) {
	t.Helper()
	f := newProjectFixture(t)
	t.Setenv("VRN_COORDINATOR_CONFIG_DIR", t.TempDir())
	f.app.coordination().SetCoordinatorIntakeExecutor(stubRuntimeIntakeExec{fn: func(_ context.Context, _ coordinator.RunnerProfile, _ string) (string, error) {
		raw, _ := json.Marshal(coordinator.ChunkExtract{
			ChunkIndex: 0, SuggestedTaskKey: "VRN-1167", Intent: "status_update",
			Claims: []coordinator.IntakeClaim{{Statement: "Откат intake", QuoteSpan: coordinator.QuoteSpan{Start: 0, End: 10}, Polarity: "asserts"}},
		})
		return string(raw), nil
	}})
	job, err := f.app.coordination().EnqueueCoordinatorIntake(t.Context(), coordination.CoordinatorIntakeEnqueueRequest{
		SourceKind: "eml", SourceRef: "eml:river-rollback", Body: "Письмо для отката без River.", Confidentiality: "public",
	})
	if err != nil {
		t.Fatalf("EnqueueCoordinatorIntake(rollback): %v", err)
	}
	if _, err := f.app.db.Exec(t.Context(), `UPDATE coordinator_intake_job
		SET status = 'mapping', claim_token = gen_random_uuid(), claim_until = now() - interval '1 second'
		WHERE id = $1`, job.ID); err != nil {
		t.Fatal(err)
	}
	released, err := f.app.coordination().IntakeEngine().ReleaseExpiredIntakeClaims(t.Context())
	if err != nil || released != 1 {
		t.Fatalf("ReleaseExpiredIntakeClaims = (%d, %v), want (1, nil)", released, err)
	}
	done, err := f.app.coordination().ProcessCoordinatorIntakeJob(t.Context(), job.ID)
	if err != nil || done.Status != coordinator.IntakeStatusCompleted || done.InputDigest != job.InputDigest {
		t.Fatalf("ProcessCoordinatorIntakeJob after rollback = (%+v, %v)", done, err)
	}
}

func testRiverRuntimeA4Veto(t *testing.T) {
	t.Setenv("VRN_MERGE_CHECKS", `{"*":{"command":"true","accept_verified_scenarios":true}}`)
	f := newMergeFixture(t)
	f.app.StartCoordinator()
	waitRiverRuntimeActive(t, f.app)
	repo := f.app.repos[f.app.project]

	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		AutonomyMode: strPtr(coordination.AutonomyModeGreenAutopilot), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(1),
	})
	tid := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "River A4 live merge"}, 200)
	p := postActionRes(t, f, Command{Action: "plan", Task: tid, Rows: []Criteria{{Text: "A4 doc", Paths: []string{"docs/river-a4.md"}, RequiredChecks: []string{"unit"}}}})
	assertDecisionActor(t, f, p.Request, coordination.AutonomyActorSystem)
	subReq, sha := submitGreenPart(t, f, tid, "feat/river-a4", "docs/river-a4.md", "# River A4\n")
	assertDecisionActor(t, f, subReq, coordination.AutonomyActorSystem)

	waitSignalRiverCondition(t, "A4 veto merged via Desk River runtime", func(ctx context.Context) (bool, error) {
		var ok bool
		err := f.app.db.QueryRow(ctx, `SELECT j.state = 'completed' AND a.status = 'merged' AND a.claim_token IS NULL
			FROM ctx_next.river_job j CROSS JOIN autonomy_audit_log a
			WHERE j.queue = $1 AND j.kind = 'autonomy_veto_execute'
				AND (j.args->>'audit_id')::bigint = a.id AND a.request_id = $2 AND a.stage = 'A4'`,
			coordination.AutonomyVetoRiverQueue, subReq).Scan(&ok)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return ok, err
	})
	if head := f.git("rev-parse", "main"); head != sha {
		t.Fatalf("main HEAD=%s want %s", head, sha)
	}

	testRiverRuntimeA4VetoRollback(t)
}

func testRiverRuntimeA4VetoRollback(t *testing.T) {
	t.Helper()
	f := newMergeFixture(t)
	repo := f.app.repos[f.app.project]
	putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
		AutonomyMode: strPtr(coordination.AutonomyModeGreenAutopilot), AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(30),
	})
	tid := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "River A4 rollback"}, 200)
	p := postActionRes(t, f, Command{Action: "plan", Task: tid, Rows: []Criteria{{Text: "Rollback doc", Paths: []string{"docs/river-a4-rb.md"}, RequiredChecks: []string{"unit"}}}})
	assertDecisionActor(t, f, p.Request, coordination.AutonomyActorSystem)
	mainBefore := f.git("rev-parse", "main")
	subReq, _ := submitGreenPart(t, f, tid, "feat/river-a4-rb", "docs/river-a4-rb.md", "# Rollback\n")
	assertDecisionActor(t, f, subReq, coordination.AutonomyActorSystem)

	waitRiverRuntimeSchema(t, f.app.db)
	var auditID int64
	waitSignalRiverCondition(t, "A4 veto_pending queued in River tx", func(ctx context.Context) (bool, error) {
		err := f.app.db.QueryRow(ctx, `SELECT a.id FROM autonomy_audit_log a
			JOIN ctx_next.river_job j ON j.queue = $1 AND j.kind = 'autonomy_veto_execute' AND (j.args->>'audit_id')::bigint = a.id
			WHERE a.request_id = $2 AND a.status = 'veto_pending'`,
			coordination.AutonomyVetoRiverQueue, subReq).Scan(&auditID)
		if err == pgx.ErrNoRows {
			return false, nil
		}
		return auditID > 0, err
	})
	if _, err := f.app.db.Exec(t.Context(), `UPDATE autonomy_audit_log
		SET claim_token = gen_random_uuid(), claim_until = now() - interval '1 second'
		WHERE id = $1`, auditID); err != nil {
		t.Fatal(err)
	}
	rolledBack, err := f.app.coordination().AutonomyEngine().RollbackA4VetoRiver(t.Context())
	if err != nil || rolledBack != 1 {
		t.Fatalf("RollbackA4VetoRiver = (%d, %v), want (1, nil)", rolledBack, err)
	}
	row, err := dbgen.New(f.app.db).AutonomyGetAuditByID(t.Context(), auditID)
	if err != nil || row.Status != "vetoed" || row.ClaimToken != nil {
		t.Fatalf("rollback must fail-closed to vetoed with cleared claim: row=%+v err=%v", row, err)
	}
	if head := f.git("rev-parse", "main"); head != mainBefore {
		t.Fatalf("rollback must not merge main: got %s want %s", head, mainBefore)
	}
}

func insertLiveAttentionJob(t *testing.T, db *pgxpool.Pool, args coordination.AttentionJobArgs) int64 {
	t.Helper()
	queue, err := pgops.NewRiverQueue(db, river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	var jobID int64
	ctx := t.Context()
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		result, err := coordination.EnqueueTaskAttentionTx(ctx, tx, queue, args)
		if err == nil {
			jobID = result.Job.ID
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return jobID
}

func TestRiverRuntimeState(t *testing.T) {
	var nilApp *App
	if nilApp.AttentionRiverActive() {
		t.Fatal("nil App reported River as active")
	}
	wakeSignalRiver(nilApp)

	var app, other App
	if app.AttentionRiverActive() {
		t.Fatal("idle App reported River as active")
	}
	wakeSignalRiver(&app)

	state := &riverRuntimeState{wake: make(chan struct{}, 1)}
	if !app.riverState.CompareAndSwap(nil, state) {
		t.Fatal("failed to register initial River state")
	}
	if app.riverState.CompareAndSwap(nil, &riverRuntimeState{wake: make(chan struct{}, 1)}) {
		t.Fatal("duplicate River state registration succeeded")
	}
	if app.AttentionRiverActive() || other.AttentionRiverActive() {
		t.Fatal("unstarted River reported active")
	}

	wakeSignalRiver(&app)
	wakeSignalRiver(&app) // Must coalesce without blocking.
	select {
	case <-state.wake:
	default:
		t.Fatal("expected wake signal")
	}

	state.active.Store(true)
	if !app.AttentionRiverActive() {
		t.Fatal("started River reported inactive")
	}
	if other.AttentionRiverActive() {
		t.Fatal("unrelated App observed River as active")
	}

	if !app.riverState.CompareAndSwap(state, nil) {
		t.Fatal("failed to clear River state")
	}
	if app.AttentionRiverActive() {
		t.Fatal("cleared River reported active")
	}
}
