package desk

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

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
	f.app.StartCoordinator()
	// Give River exclusive responsibility for this obligation in the test.
	f.app.coordination().StopCoordinator()
	waitRiverRuntimeSchema(t, f.app.db)
	task := f.post(t, Command{Action: "create", Title: "River attention"}, 200)
	f.post(t, Command{Action: "plan", Task: task, Rows: []Criteria{{Text: "Review the update"}}}, 200)
	f.post(t, Command{Action: "receive", Task: task, Part: "R1", Title: "Update", Body: "Check the latest requirement."}, 200)

	project := projectIDForIdentity(f.app)
	rows, err := dbgen.New(f.app.db).ListTaskAttention(t.Context(), dbgen.ListTaskAttentionParams{ProjectID: project, TaskID: task})
	if err != nil || len(rows) != 1 || rows[0].Status != "pending" {
		t.Fatalf("want one pending attention obligation, got %+v, error %v", rows, err)
	}
	jobID := insertLiveAttentionJob(t, f.app.db, coordination.AttentionJobArgs{ProjectID: project, AttentionID: rows[0].ID})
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
	nilApp.wakeSignalRiver()

	var app, other App
	if app.AttentionRiverActive() {
		t.Fatal("idle App reported River as active")
	}
	app.wakeSignalRiver()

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

	app.wakeSignalRiver()
	app.wakeSignalRiver() // Must coalesce without blocking.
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
