package coordination_test

import (
	"context"
	"testing"
	"time"

	"github.com/tmaxmax/go-sse"
	"vernier/internal/coordinator"
	"vernier/internal/desk/orchestration/coordination"
)

// No replay on subscribe: the approval happened while the worker was down.
type quietFleetStream struct{}

func (quietFleetStream) Publish(coordination.StreamEvent) {}
func (quietFleetStream) Subscribe(ctx context.Context, _ sse.Subscription) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestFleetReconcileArmedAfterRestartWithoutEvents(t *testing.T) {
	f := newCoordinatorFixture(t)
	services := f.app.coordination()
	maxParallel, budget := 1, 1
	_, err := services.CoordinatorEngine().UpdateMode(t.Context(), coordination.CoordinatorModeRequest{
		Mode: coordinator.ModeArmed, MaxParallel: &maxParallel, WaveBudget: &budget,
	})
	if err != nil {
		t.Fatal(err)
	}
	services.StopCoordinator()
	f.createApprovedTask(t, "pending at startup A", []string{"pkg/a.go"})
	f.createApprovedTask(t, "pending at startup B", []string{"pkg/b.go"})

	restarted := &coordination.Services{Workspace: services.Workspace, Actions: services.Actions, Host: services.Host}
	restarted.EventStream = quietFleetStream{}
	restarted.SetCoordinatorConfigDir(f.cfgDir)
	restarted.SetCoordinatorLookPath(func(name string) (string, error) { return "/usr/local/bin/" + name, nil })
	restarted.SetCoordinatorSupervisor(f.sup)
	t.Cleanup(restarted.StopCoordinator)
	engine := restarted.CoordinatorEngine()
	engine.Start()
	deadline := time.Now().Add(6 * time.Second)
	for f.sup.startedCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := f.sup.startedCount(); n != 1 {
		t.Fatalf("expected exactly one startup dispatch without a mode change, got %d", n)
	}
	state, err := engine.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Mode != coordinator.ModeArmed || state.WaveUsed != 1 || state.ActiveCount != 1 {
		t.Fatalf("mode=%s wave_used=%d active=%d", state.Mode, state.WaveUsed, state.ActiveCount)
	}
}
