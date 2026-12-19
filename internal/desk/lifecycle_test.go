package desk

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"vernier/internal/gitcheck"
	"vernier/internal/research"
)

func TestAppConcurrentCloseStopsOnce(t *testing.T) {
	var stops atomic.Int32
	app := &App{warmupCancel: func() { stops.Add(1) }}
	var group sync.WaitGroup
	for range 16 {
		group.Go(app.Close)
	}
	group.Wait()
	if stops.Load() != 1 {
		t.Fatalf("warmup cancellation count = %d", stops.Load())
	}
}

func TestAppLocalOverridesAndAutonomy(t *testing.T) {
	a, b := &App{}, &App{}
	defer a.Close()
	defer b.Close()
	client := &research.Client{}
	a.SetResearchClient(client)
	if got, err := researchClient(a); err != nil || got != client {
		t.Fatalf("override not returned: %v", err)
	}
	if b.researchOverride.Load() != nil {
		t.Fatal("research override shared with second project")
	}
	a.SetResearchClient(nil)
	if a.researchOverride.Load() != nil {
		t.Fatal("override still held")
	}
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() {
			engine := a.coordination().AutonomyEngine()
			if !engine.BelongsTo(a.coordination()) || engine != a.coordination().AutonomyEngine() || engine == b.coordination().AutonomyEngine() {
				t.Error("autonomy engine ownership mismatch")
			}
		})
	}
	group.Wait()
}

func TestPortRegistryReusePreservesNewRegistration(t *testing.T) {
	repo := initPortRegistryTestRepo(t)
	dir := t.TempDir()
	app := &App{project: "p", repos: map[string]gitcheck.Repository{"p": {Path: repo}}}
	path := filepath.Join(dir, RepoRootHash(CanonicalRepoRoot(repo))[:16]+".json")
	old := app.RegisterRuntimePortInDir(dir, 8795)
	current := app.RegisterRuntimePortInDir(dir, 8795)
	old()
	if _, err := os.Stat(path); err != nil || app.ListenPort() != "8795" {
		t.Fatalf("old cleanup removed current registration: %v", err)
	}
	current()
	if _, err := os.Stat(path); !os.IsNotExist(err) || app.ListenPort() != defaultListenPort {
		t.Fatalf("registration still present: %v", err)
	}
}

func TestAppClosePreventsCoordinatorRestart(t *testing.T) {
	app := &App{}
	first := app.coordination().CoordinatorEngine()
	app.Close()
	if !first.Stopped() || !app.coordination().CoordinatorEngine().Stopped() || !app.coordination().IntakeEngine().Stopped() || !app.coordination().ChiefEngine().Stopped() {
		t.Fatal("closed project permits a coordinator restart")
	}
}
