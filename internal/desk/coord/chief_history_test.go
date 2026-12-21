package coord

import (
	"encoding/json"
	"strings"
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

func TestChiefTurnsLimitsAndFallbackDigest(t *testing.T) {
	if defaultChiefTurnsLimit != 30 || maxChiefTurnsLimit != 100 {
		t.Fatalf("unexpected chief turns limits: default=%d max=%d", defaultChiefTurnsLimit, maxChiefTurnsLimit)
	}
	turns := []CoordinatorTurnView{
		{ID: 1, InputDigest: "turn-digest-1"},
		{ID: 2, InputDigest: "turn-digest-2"},
	}
	cards := []CoordinatorActionCardView{
		{ID: 10, StateDigest: "card-digest-10"},
	}
	if got := resolveFallbackStateDigest("cached-digest", turns, cards); got != "cached-digest" {
		t.Fatalf("explicit digest = %q, want cached-digest", got)
	}
	if got := resolveFallbackStateDigest("", turns, cards); got != "card-digest-10" {
		t.Fatalf("card fallback digest = %q, want card-digest-10", got)
	}
	if got := resolveFallbackStateDigest("", turns, nil); got != "turn-digest-2" {
		t.Fatalf("turn fallback digest = %q, want turn-digest-2", got)
	}
	if got := resolveFallbackStateDigest("", nil, nil); got != "" {
		t.Fatalf("empty fallback digest = %q, want empty", got)
	}
}

func TestListChiefTurnsValidatesCursorParams(t *testing.T) {
	_, err := ListChiefTurns(t.Context(), nil, "proj", ChiefTurnsQuery{BeforeID: -1}, nil)
	if err == nil || !strings.Contains(err.Error(), "неотрицательными") {
		t.Fatalf("expected negative cursor error, got %v", err)
	}
	_, err = ListChiefTurns(t.Context(), nil, "proj", ChiefTurnsQuery{BeforeID: 10, AfterID: 5}, nil)
	if err == nil || !strings.Contains(err.Error(), "одновременно") {
		t.Fatalf("expected mutual exclusion error, got %v", err)
	}
}
