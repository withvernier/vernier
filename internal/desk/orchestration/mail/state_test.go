package mail

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck"
)

func TestSnapshotFiltersBeforeEnrichment(t *testing.T) {
	stopped := errors.New("stop after enrichment")
	state := State{
		Read:        func(context.Context) (json.RawMessage, error) { return json.RawMessage(`"private"`), nil },
		FilterAgent: func(json.RawMessage) (json.RawMessage, error) { return json.RawMessage(`"shared"`), nil },
		Metadata:    func(context.Context) StateSnapshot { return StateSnapshot{} },
	}
	for _, test := range []struct {
		p    deskkit.Principal
		want string
	}{
		{deskkit.Principal{Role: deskkit.RoleAgent}, `"shared"`},
		{deskkit.Principal{}, `"shared"`},
		{deskkit.Principal{Role: deskkit.RoleOperator}, `"private"`},
	} {
		state.Priorities = func(raw json.RawMessage) (json.RawMessage, error) {
			if string(raw) != test.want {
				t.Fatalf("priorities with role %q received %s", test.p.Role, raw)
			}
			return raw, nil
		}
		state.MergeWarnings = func(raw json.RawMessage, _ map[string]gitcheck.Repository) (json.RawMessage, error) {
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
