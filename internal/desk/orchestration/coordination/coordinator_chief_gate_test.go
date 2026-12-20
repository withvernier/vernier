package coordination_test

import (
	"testing"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/orchestration/coordination"
)

func TestChiefPendingControlLevels(t *testing.T) {
	raw := []byte(`{"letters":[{"id":1,"status":"pending"},{"id":2,"critical":{}}],"tasks":[{"history":[{"id":3}]}]}`)
	for _, tc := range []struct {
		level      string
		a1, a2, a3 bool
	}{
		{coordination.ControlLevelA0, false, false, false},
		{coordination.ControlLevelA1, true, false, false},
		{coordination.ControlLevelA2, true, true, false},
		{coordination.ControlLevelA3, true, true, true},
		{coordination.ControlLevelA4, true, true, true},
		{"unknown", false, false, false},
	} {
		got := coord.PendingDecisions(t.Context(), raw, tc.level, nil)
		if len(got) != 3 || got[0].Gate != "A3" || got[0].Delegable != tc.a3 ||
			got[1].Gate != "A1" || got[1].Delegable != tc.a1 ||
			got[2].Gate != "A2" || got[2].Delegable != tc.a2 {
			t.Errorf("control level %q: %+v", tc.level, got)
		}
	}
	for _, invalid := range []string{"", "{", `{"tasks":true}`} {
		if got := coord.PendingDecisions(t.Context(), []byte(invalid), coordination.ControlLevelA4, nil); got != nil {
			t.Errorf("malformed snapshot %q: %+v", invalid, got)
		}
	}
}
