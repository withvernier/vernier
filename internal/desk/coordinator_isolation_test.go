package desk

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"vernier/internal/coordinator"
)

func TestCoordinatorIsolationLaunch(t *testing.T) {
	// Registering the HTTP handler starts background runner discovery, which
	// uses the same lookup hook as prepareDispatchLaunch.
	t.Setenv("VRN_OV_HUB_REPO", "")
	app := featureProject(t, "")
	cfgDir := t.TempDir()
	app.SetCoordinatorConfigDir(cfgDir)
	s := app.AttachCoordinatorSupervisor()
	if err := os.WriteFile(filepath.Join(cfgDir, "isolation.yaml"), []byte(fmt.Sprintf("projects:\n  %q:\n    sandbox: {image: test, cpus: 1, memory_mib: 128, network: none, workspace: ro}\n", app.project)), 0600); err != nil {
		t.Fatal(err)
	}
	app.SetCoordinatorLookPath(func(name string) (string, error) {
		if name != "docker" {
			t.Errorf("host runner used: %s", name)
			return "", os.ErrNotExist
		}
		return "/test/docker", nil
	})
	d := CoordinatorDispatch{ProfileID: "sandbox", TaskID: "11111111-1111-4111-8111-111111111111", Repo: app.project}
	launch, err := s.prepareDispatchLaunch(t.Context(), d, coordinator.RunnerProfile{Binary: "test-agent"})
	if err != nil || launch.spec.isolation == nil || launch.spec.binPath != "/test/docker" {
		t.Fatalf("isolation not applied: %v", err)
	}
	d.ProfileID = "fallback"
	app.SetCoordinatorLookPath(func(name string) (string, error) {
		t.Errorf("missing isolation policy must block lookup of %s", name)
		return "", os.ErrNotExist
	})
	if _, err := s.prepareDispatchLaunch(t.Context(), d, coordinator.RunnerProfile{Binary: "test-agent"}); err == nil {
		t.Fatal("missing policy allowed")
	}
}
