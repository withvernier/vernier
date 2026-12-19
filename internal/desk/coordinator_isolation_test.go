package desk

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"vernier/internal/coordinator"
)

func TestCoordinatorIsolationLaunch(t *testing.T) {
	f, s, _ := newSupervisorFixture(t)
	f.createApprovedTask(t, "isolated", []string{"pkg/a.go"})
	if err := os.WriteFile(filepath.Join(f.cfgDir, "isolation.yaml"), []byte(fmt.Sprintf("projects:\n  %q:\n    sandbox: {image: test, cpus: 1, memory_mib: 128, network: none, workspace: ro}\n", f.app.project)), 0600); err != nil {
		t.Fatal(err)
	}
	f.app.SetCoordinatorLookPath(func(name string) (string, error) {
		if name != "docker" {
			t.Errorf("host runner used: %s", name)
		}
		return "/test/docker", nil
	})
	d := CoordinatorDispatch{ProfileID: "sandbox", TaskID: "11111111-1111-4111-8111-111111111111", Repo: f.app.project}
	launch, err := s.prepareDispatchLaunch(t.Context(), d, coordinator.RunnerProfile{Binary: "test-agent"})
	if err != nil || launch.spec.isolation == nil || launch.spec.binPath != "/test/docker" {
		t.Fatalf("isolation not applied: %v", err)
	}
	d.ProfileID = "fallback"
	if _, err := s.prepareDispatchLaunch(t.Context(), d, coordinator.RunnerProfile{Binary: "test-agent"}); err == nil {
		t.Fatal("missing policy allowed")
	}
}
