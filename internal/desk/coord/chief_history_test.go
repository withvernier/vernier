package coord

import (
	"encoding/json"
	"testing"
	"vernier/internal/desk/dbgen"
)

func TestChiefViewsPreserveRowsAndEmptyLists(t *testing.T) {
	session := MapCoordinatorSessionRow(dbgen.CoordinatorSession{ID: 5, ProjectKey: "private-project", TurnCount: 3})
	if session.ID != 5 || session.ProjectKey != "private-project" || session.TurnCount != 3 {
		t.Fatalf("session %+v", session)
	}
	turn := MapCoordinatorTurnRow(dbgen.CoordinatorTurn{ID: 7, TriggerKinds: []byte("invalid")})
	if turn.ID != 7 || turn.TriggerKinds == nil || len(turn.TriggerKinds) != 0 {
		t.Fatalf("turn %+v", turn)
	}
	seen := false
	card := MapCoordinatorCardRow(dbgen.CoordinatorActionCard{ID: 9, Kind: "plan", Confidentiality: "private"}, func(kind string, action json.RawMessage) bool {
		seen = true
		return kind == "plan" && string(action) == "{}"
	})
	if !seen || !card.Executable || card.Confidentiality != "private" || card.Rationale == nil || string(card.ProposedAction) != "{}" {
		t.Fatalf("card %+v", card)
	}
}
