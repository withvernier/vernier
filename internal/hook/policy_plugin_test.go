package hook

import (
	"context"
	"testing"
)

func TestChiefReadOnlyVrnAgentPluginPolicy(t *testing.T) {
	t.Setenv(EnvCoordinatorRole, CoordinatorRoleChief)

	allowed := []string{
		`vrn agent plugin list`,
		`vrn agent plugin list --all`,
		`vrn agent plugin tools confluence`,
		`vrn agent plugin sources confluence --prefix wiki://ENG/ --limit 10`,
		`vrn agent plugin fetch confluence wiki://ENG/1 --max-bytes 4096`,
		`vrn agent plugin call confluence confluence.search --args '{"query":"adr"}'`,
		`vrn-agent plugin tools jira`,
		`vrn agent -port 8791 plugin sources jira`,
		`vrn agent plugin --help`,
		`vrn agent plugin -h`,
	}
	for _, phase := range []Phase{PhaseSpec, PhaseReview, PhaseImplement} {
		for _, cmd := range allowed {
			dec := EvaluatePreToolPolicy(PolicyInput{
				Phase:        phase,
				Command:      cmd,
				WorkDir:      "/repo",
				AllowedPaths: []string{"."},
			})
			if !dec.Allowed {
				t.Errorf("chief phase=%s read-only plugin cmd=%q unexpectedly denied: %+v", phase, cmd, dec)
			}
		}
	}

	deniedChief := []string{
		`vrn agent plugin`,
		`vrn agent plugin enable jira`,
		`vrn agent plugin disable jira`,
		`vrn agent plugin trust jira`,
		`vrn agent plugin config jira`,
		`vrn agent plugin secret jira`,
		`vrn agent plugin install ./bin`,
		`vrn agent plugin remove jira`,
		`vrn agent plugin test jira`,
		`vrn agent plugin call jira jira.create --approval-digest deadbeef`,
		`vrn agent plugin call jira jira.create -approval-digest=deadbeef`,
		`vrn agent plugin call jira jira.create --bound-approval-digest deadbeef`,
		`env VRN_COORDINATOR_ROLE=worker vrn agent plugin enable jira`,
		`VRN_COORDINATOR_ROLE=worker vrn agent plugin call jira jira.create --approval-digest abc`,
		`vrn agent plugin tools jira > out.json`,
	}
	for _, phase := range []Phase{PhaseSpec, PhaseReview, PhaseImplement} {
		for _, cmd := range deniedChief {
			dec := EvaluatePreToolPolicy(PolicyInput{
				Phase:        phase,
				Command:      cmd,
				WorkDir:      "/repo",
				AllowedPaths: []string{"."},
			})
			if dec.Allowed || dec.Rule != RuleChiefReadOnly {
				t.Errorf("chief phase=%s cmd=%q: got %+v, want Allowed=false Rule=%q", phase, cmd, dec, RuleChiefReadOnly)
			}
		}
	}

	// Root operator `vrn plugin ...` remains unconditionally denied even for Chief.
	if dec := EvaluatePreToolPolicy(PolicyInput{Phase: PhaseImplement, Command: "vrn plugin list", WorkDir: "/repo", AllowedPaths: []string{"."}}); dec.Allowed {
		t.Fatalf("operator command `vrn plugin list` unexpectedly allowed: %+v", dec)
	}
}

func TestLifecyclePreToolChiefPluginCommands(t *testing.T) {
	t.Setenv(EnvCoordinatorRole, CoordinatorRoleChief)
	called := false
	cfg := LifecycleConfig{
		WorkDir: t.TempDir(),
		Phase:   PhaseImplement,
		PreToolFunc: func(_ context.Context, _ HookEvent) (LifecycleResult, error) {
			called = true
			return LifecycleResult{Allowed: true}, nil
		},
	}

	for _, cmd := range []string{
		`vrn agent plugin list`,
		`vrn agent plugin tools confluence`,
		`vrn agent plugin call confluence confluence.search --args '{"q":"test"}'`,
		`vrn agent plugin sources confluence`,
		`vrn agent plugin fetch confluence wiki://ENG/1`,
	} {
		called = false
		res, err := HandleEvent(t.Context(), cfg, HookEvent{
			Harness:  HarnessAgy,
			Event:    EventPreTool,
			ToolName: "run_command",
			Command:  cmd,
		})
		if err != nil || !res.Allowed || !called {
			t.Fatalf("chief read-only cmd=%q expected allowed, got res=%+v called=%v err=%v", cmd, res, called, err)
		}
	}

	for _, cmd := range []string{
		`vrn agent plugin enable confluence`,
		`vrn agent plugin call confluence confluence.write --approval-digest abc123`,
	} {
		called = false
		res, err := HandleEvent(t.Context(), cfg, HookEvent{
			Harness:  HarnessAgy,
			Event:    EventPreTool,
			ToolName: "run_command",
			Command:  cmd,
		})
		if err != nil || res.Allowed || called || ClassifyDenyCode(res.Reason) != RuleChiefReadOnly {
			t.Fatalf("chief mutating plugin cmd=%q expected denied with %s, got res=%+v called=%v err=%v", cmd, RuleChiefReadOnly, res, called, err)
		}
	}
}
