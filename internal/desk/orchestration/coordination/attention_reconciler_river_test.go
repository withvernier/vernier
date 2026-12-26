package coordination_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/pgops"
)

type attentionRiverHost struct {
	coordination.RuntimeHost
	managed atomic.Bool
}

func (h *attentionRiverHost) AttentionRiverManaged() bool { return h.managed.Load() }

func TestAttentionReconcilerRiverMode(t *testing.T) {
	f := newCoordinatorFixture(t)
	fixtureSvc := f.app.coordination()
	fixtureSvc.StopCoordinator()
	svc := &coordination.Services{
		Workspace: fixtureSvc.Workspace, Actions: fixtureSvc.Actions,
		MergeService: fixtureSvc.MergeService, Host: fixtureSvc.Host,
	}
	host := &attentionRiverHost{RuntimeHost: svc.RuntimeHost}
	host.managed.Store(true)
	svc.Host.RuntimeHost = host
	svc.SetCoordinatorConfigDir(f.cfgDir)
	svc.SetCoordinatorSupervisor(f.sup)
	t.Cleanup(svc.StopCoordinator)

	backlogTask := f.createApprovedTask(t, "Attention waiting for River", []string{"pkg/b.go"})
	liveTask := f.createApprovedTask(t, "Attention after River start", []string{"pkg/c.go"})
	sendAttentionMessage(t, f, backlogTask)
	execAttentionSQL(t, f, `UPDATE task_attention SET available_at = now(), created_at = now() - interval '3 seconds' WHERE task_id = $1`, backlogTask)

	engine := svc.CoordinatorEngine()
	engine.Start()

	// Without a legacy 250ms poller, starting Engine under a River-managed host
	// must leave the ready obligation untouched until River runs.
	time.Sleep(600 * time.Millisecond)
	rows := readAttentionRows(t, f, backlogTask)
	if len(rows) != 1 || rows[0].Status != "pending" || rows[0].AttemptCount != 0 {
		t.Fatalf("expected unclaimed obligation before River started: %+v", rows)
	}

	entered, release := make(chan struct{}, 1), make(chan struct{})
	startAttentionReconcileRiver(t, engine, f, entered, release)
	select {
	case <-entered:
	case <-time.After(8 * time.Second):
		t.Fatal("River did not start a reconciliation job")
	}
	rows = readAttentionRows(t, f, backlogTask)
	if len(rows) != 1 || rows[0].Status != "pending" || rows[0].AttemptCount != 0 {
		t.Fatalf("expected one unclaimed obligation while River was blocked: %+v", rows)
	}
	close(release)
	awaitAttentionRows(t, f, backlogTask, attentionEscalatedOnce)

	sendAttentionMessage(t, f, liveTask)
	row := awaitAttentionRows(t, f, liveTask, attentionEscalatedOnce)[0]
	if row.CompletedAt == nil || row.CompletedAt.Sub(row.CreatedAt) < 2*time.Second {
		t.Fatalf("River reconciled before the quiet window elapsed: %+v", row)
	}
}

func attentionEscalatedOnce(rows []dbgen.TaskAttention) bool {
	return len(rows) == 1 && rows[0].Status == "escalated" && rows[0].AttemptCount == 1
}

func startAttentionReconcileRiver(t *testing.T, engine *coordination.Engine, f *coordTestFixture, entered chan<- struct{}, release <-chan struct{}) {
	t.Helper()
	gate := river.WorkerMiddlewareFunc(func(ctx context.Context, _ *rivertype.JobRow, work func(context.Context) error) error {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
			return work(ctx)
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	workers := river.NewWorkers()
	runtime, err := pgops.BootstrapRiver(t.Context(), f.app.db, river.Config{
		Workers:      workers,
		Queues:       map[string]river.QueueConfig{coordination.AttentionRiverQueue: {MaxWorkers: 2}},
		PeriodicJobs: []*river.PeriodicJob{engine.RegisterAttentionReconciler(workers)},
		Middleware:   []rivertype.Middleware{gate},
		TestOnly:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := runtime.Stop(ctx); err != nil {
			t.Error(err)
		}
	})
}
