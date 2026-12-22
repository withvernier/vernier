package hook

import "testing"

func TestPreToolOperatorDemoLoginLogoutDenied(t *testing.T) {
	denied := []string{
		`vrn demo`,
		`vrn demo --port 8791`,
		`vrn agent demo`,
		`vrn-agent demo`,
		`./bin/vrn demo`,
		`vrn login`,
		`vrn login --server https://desk.example.com`,
		`vrn --server https://desk.example.com login`,
		`vrn --server=https://desk.example.com login`,
		`vrn agent login`,
		`vrn-agent login`,
		`vrn logout`,
		`vrn --remote-profile prod logout`,
		`vrn --remote-profile=prod logout`,
		`vrn agent logout`,
		`vrn-agent logout`,
		`vrn agent --server https://desk.example.com setup`,
		`vrn --port 8793 demo`,
	}

	for _, phase := range []Phase{PhaseSpec, PhaseReview, PhaseImplement} {
		for _, cmd := range denied {
			dec := EvaluatePreToolPolicy(PolicyInput{
				Phase:        phase,
				Command:      cmd,
				WorkDir:      "/repo",
				AllowedPaths: []string{"."},
			})
			if dec.Allowed {
				t.Fatalf("phase=%s cmd=%q: expected denied, got allowed (%+v)", phase, cmd, dec)
			}
			if dec.Rule != RuleHarnessPerimeterDenied {
				t.Fatalf("phase=%s cmd=%q: expected rule %q, got %q (%s)", phase, cmd, RuleHarnessPerimeterDenied, dec.Rule, dec.Reason)
			}
		}
	}
}

func TestPreToolAgentCommandsRemainAllowed(t *testing.T) {
	allowed := []string{
		`vrn agent brief`,
		`vrn agent show VRN-1`,
		`vrn agent --server https://desk.example.com brief`,
		`vrn agent --remote-profile prod search demo`,
		`vrn agent --port 8793 brief`,
		`vrn agent --server=https://desk.example.com show VRN-1`,
		`vrn-agent brief`,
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
				t.Fatalf("phase=%s cmd=%q: expected allowed, got denied (%+v)", phase, cmd, dec)
			}
		}
	}
}
