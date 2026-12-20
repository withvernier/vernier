package mail

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/gitcheck"
)

type testStateSource struct{}

func (testStateSource) ReadRawState(context.Context) (json.RawMessage, error) {
	return json.RawMessage(`"private"`), nil
}
func (testStateSource) Metadata(context.Context) StateSnapshot { return StateSnapshot{} }
func (testStateSource) Integrations(context.Context, json.RawMessage) []gitcheck.Integration {
	return nil
}
func (testStateSource) RiskPolicy() reviewpolicy.RiskPolicy { return reviewpolicy.RiskPolicy{} }

type testStateEnricher struct {
	priorities func(json.RawMessage) (json.RawMessage, error)
	warnings   func(json.RawMessage, map[string]gitcheck.Repository) (json.RawMessage, error)
}

func (testStateEnricher) FilterAgent(json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`"shared"`), nil
}
func (e *testStateEnricher) AnnotatePriorities(raw json.RawMessage) (json.RawMessage, error) {
	return e.priorities(raw)
}
func (e *testStateEnricher) AnnotateMergeWarnings(raw json.RawMessage, repos map[string]gitcheck.Repository) (json.RawMessage, error) {
	return e.warnings(raw, repos)
}

func TestSnapshotFiltersBeforeEnrichment(t *testing.T) {
	stopped := errors.New("stop after enrichment")
	enricher := &testStateEnricher{}
	state := State{
		Source:   testStateSource{},
		Enricher: enricher,
	}
	for _, test := range []struct {
		p    deskkit.Principal
		want string
	}{
		{deskkit.Principal{Role: deskkit.RoleAgent}, `"shared"`},
		{deskkit.Principal{}, `"shared"`},
		{deskkit.Principal{Role: deskkit.RoleOperator}, `"private"`},
	} {
		enricher.priorities = func(raw json.RawMessage) (json.RawMessage, error) {
			if string(raw) != test.want {
				t.Fatalf("priorities with role %q received %s", test.p.Role, raw)
			}
			return raw, nil
		}
		enricher.warnings = func(raw json.RawMessage, _ map[string]gitcheck.Repository) (json.RawMessage, error) {
			if string(raw) != test.want {
				t.Fatalf("warnings with role %q received %s", test.p.Role, raw)
			}
			return nil, stopped
		}
		if _, err := state.Snapshot(deskkit.WithPrincipal(t.Context(), test.p)); !errors.Is(err, stopped) {
			t.Fatalf("snapshot: %v", err)
		}
	}
}
