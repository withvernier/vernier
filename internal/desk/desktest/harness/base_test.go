package harness

import (
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"vernier/internal/desk/events"
	"vernier/internal/gitcheck"
	"vernier/internal/jira"
)

func TestBaseSyncConcurrentReads(t *testing.T) {
	var (
		b       Base
		hubA    events.Hub
		hubB    events.Hub
		jiraA   jira.Client
		jiraB   jira.Client
		poolA   = new(pgxpool.Pool)
		poolB   = new(pgxpool.Pool)
		reposA  = map[string]gitcheck.Repository{"alpha": {Key: "alpha", Branch: "main"}}
		reposB  = map[string]gitcheck.Repository{"beta": {Key: "beta", Branch: "dev"}}
	)

	b.Sync(poolA, "alpha", reposA, "/tmp/a", "SELECT 1", &jiraA, &hubA)

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := range 200 {
				if i%2 == 0 {
					b.Sync(poolA, "alpha", reposA, "/tmp/a", "SELECT 1", &jiraA, &hubA)
				} else {
					b.Sync(poolB, "beta", reposB, "/tmp/b", "SELECT 2", &jiraB, &hubB)
				}
			}
		}()
		go func() {
			defer wg.Done()
			for range 200 {
				if got := b.db(); got != poolA && got != poolB {
					t.Errorf("unexpected db pool %p", got)
				}
				if got := b.Commands().DB; got != poolA && got != poolB {
					t.Errorf("unexpected command store db %p", got)
				}
				if got := b.Hub(); got != &hubA && got != &hubB {
					t.Errorf("unexpected hub %p", got)
				}
				if _, ok := b.PrimaryRepo(); !ok {
					t.Error("expected primary repo")
				}
			}
		}()
	}
	wg.Wait()
}

func TestBaseSyncPreservesOptionalFieldsAndDetectsMapChange(t *testing.T) {
	var (
		b      Base
		hub    events.Hub
		jiraCl jira.Client
		repos1 = map[string]gitcheck.Repository{"a": {Key: "a", Branch: "main"}}
		repos2 = map[string]gitcheck.Repository{"b": {Key: "b", Branch: "dev"}}
	)

	b.Sync(nil, "a", repos1, "/root", "SELECT 1", &jiraCl, &hub)
	// Fast-path with identical values and omitted optional fields preserves existing values.
	b.Sync(nil, "a", repos1, "/root", "", nil, nil)

	snap := b.snapshot()
	if snap.stateQuery != "SELECT 1" || snap.jira != &jiraCl || snap.stream != &hub {
		t.Fatalf("optional fields overwritten: %+v", snap)
	}

	// Replacing repos map must bypass fast-path and update stored map.
	b.Sync(nil, "b", repos2, "/root", "", nil, nil)
	repo, ok := b.PrimaryRepo()
	if !ok || repo.Key != "b" || repo.Branch != "dev" {
		t.Fatalf("expected updated primary repo b/dev, got %+v ok=%v", repo, ok)
	}
}
