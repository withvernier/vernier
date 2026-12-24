package mail

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"

	"vernier/internal/desk/deskkit"
)

func TestStateCoalesceOverlappingSnapshots(t *testing.T) {
	const followers = 4
	var snapshots [followers]StateSnapshot
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		source := &cachedTestSource{release: release}
		source.rev.Store(42)
		state := State{Source: source, Enricher: &passThroughEnricher{}, Cache: NewStateCache()}
		ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})
		opts := StateOptions{Mode: StateModeSummary, ClosedLimit: -1}
		leaderCtx, cancelLeader := context.WithCancel(ctx)
		defer cancelLeader()

		leaderErr := make(chan error, 1)
		go func() {
			_, err := state.SnapshotWithOptions(leaderCtx, opts)
			leaderErr <- err
		}()
		synctest.Wait()
		if got := source.summaryCalls.Load(); got != 1 {
			t.Errorf("summary reads after starting the leader: got %d, want 1", got)
		}

		var wg sync.WaitGroup
		for i := range snapshots {
			wg.Go(func() {
				// These options normalize to the same projection as the leader.
				snapshot, err := state.SnapshotWithOptions(ctx, StateOptions{Mode: " Summary ", ClosedLimit: -5})
				if err != nil {
					t.Errorf("snapshot %d: %v", i, err)
				}
				snapshots[i] = snapshot
			})
		}
		synctest.Wait()
		if got := source.summaryCalls.Load(); got != 1 {
			t.Errorf("summary reads while snapshots overlap: got %d, want 1", got)
		}

		cancelLeader()
		synctest.Wait()
		select {
		case err := <-leaderErr:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("canceled leader: got %v, want context.Canceled", err)
			}
		default:
			t.Error("canceled leader is still waiting for the shared read")
		}

		close(release)
		wg.Wait()
	})

	const want = `{"rev":42,"closed_limit":-1,"include_sources":false,"tasks":[],"letters":[],"sources":[]}`
	for i, snapshot := range snapshots {
		if got := string(snapshot.Data); got != want {
			t.Errorf("snapshot %d data: got %s, want %s", i, got, want)
		}
	}
}

func TestStateCoalesceSeparatesFlightKeys(t *testing.T) {
	for _, tt := range []struct {
		name        string
		rev         int64
		closedLimit int
		role        deskkit.PrincipalRole
	}{
		{name: "revision", rev: 43, role: deskkit.RoleOperator},
		{name: "options", rev: 42, closedLimit: 1, role: deskkit.RoleOperator},
		{name: "visibility", rev: 42, role: deskkit.RoleAgent},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var readsWhileOverlapping int32
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				source := &cachedTestSource{release: release}
				source.rev.Store(42)
				state := State{Source: source, Enricher: &passThroughEnricher{}, Cache: NewStateCache()}
				ctx := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: deskkit.RoleOperator})
				var wg sync.WaitGroup
				wg.Go(func() {
					if _, err := state.SnapshotWithOptions(ctx, StateOptions{Mode: StateModeSummary}); err != nil {
						t.Errorf("first snapshot: %v", err)
					}
				})
				synctest.Wait()

				source.rev.Store(tt.rev)
				ctx2 := deskkit.WithPrincipal(t.Context(), deskkit.Principal{Role: tt.role})
				wg.Go(func() {
					opts := StateOptions{Mode: StateModeSummary, ClosedLimit: tt.closedLimit}
					if _, err := state.SnapshotWithOptions(ctx2, opts); err != nil {
						t.Errorf("second snapshot: %v", err)
					}
				})
				synctest.Wait()
				readsWhileOverlapping = source.summaryCalls.Load()
				close(release)
				wg.Wait()
			})
			if readsWhileOverlapping != 2 {
				t.Errorf("summary reads while distinct keys overlap: got %d, want 2", readsWhileOverlapping)
			}
		})
	}
}
