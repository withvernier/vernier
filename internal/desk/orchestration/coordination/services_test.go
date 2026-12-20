package coordination

import (
	"testing"

	"vernier/internal/desk/onboarding"
	"vernier/internal/gitcheck"
)

type stubRuntimeHost struct{ port *string }

func (h stubRuntimeHost) ListenPort() string     { return *h.port }
func (h stubRuntimeHost) OperatorToken() string  { return "" }
func (h stubRuntimeHost) ConnectorToken() string { return "" }

func TestOnboardingAndChiefShareProjectWithoutStartingWorkers(t *testing.T) {
	t.Setenv("VRN_COORDINATOR_CONFIG_DIR", "/config")
	port := " 8765 "
	s := &Services{
		Workspace: Workspace{Project: "example", AuthRoot: "/config", Repos: map[string]gitcheck.Repository{"example": {Path: "/repo"}}},
		Host:      Host{RuntimeHost: stubRuntimeHost{port: &port}},
	}
	ui := s.OnboardingService(onboarding.Probes{})
	if ui.Project != "example" || ui.Demo || ui.RepoPath != "/repo" || ui.Tasks != nil || ui.ControlLevel(t.Context()) != "A0" {
		t.Fatal("onboarding did not use the project and offline defaults")
	}
	if s.coordinatorServices.coordinator != nil || s.coordinatorServices.chief != nil || s.coordinatorServices.intake != nil || s.autonomy.Load() != nil {
		t.Fatal("constructing the onboarding adapter started a worker")
	}
	if got := ui.Runners.ConfigDir(); got != "/config" {
		t.Fatalf("config root = %q", got)
	}
	chief := s.ChiefEngine()
	if got := chief.ChiefListenPort(); got != "8765" {
		t.Fatalf("initial port = %q", got)
	}
	port = "9876"
	if got := chief.ChiefListenPort(); got != "9876" {
		t.Fatalf("updated port = %q", got)
	}
}

func TestBeginCloseBlocksFirstLookupAndRestart(t *testing.T) {
	s := &Services{}
	first := s.CoordinatorEngine()
	s.BeginClose()
	s.StopCoordinator()
	if !first.Stopped() {
		t.Fatal("existing coordinator still running")
	}
	if next := s.CoordinatorEngine(); next == first || !next.Stopped() {
		t.Fatal("coordinator restarted during shutdown")
	}
	if !s.IntakeEngine().Stopped() || !s.ChiefEngine().Stopped() {
		t.Fatal("first lookup allowed a new worker during shutdown")
	}
}
