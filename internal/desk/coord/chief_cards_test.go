package coord

import (
	"errors"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

func TestCardVerifierRejectsUnexpectedDigestBeforeExpiry(t *testing.T) {
	verifier := CardVerifier{BreakerOpen: func() bool { t.Fatal("checked breaker for stale digest"); return true }, Publish: func(deskkit.StreamEvent) { t.Fatal("published expired event") }}
	card := dbgen.CoordinatorActionCard{StateDigest: "current"}
	for _, decision := range []string{"accept", "edit", "reject"} {
		if err := verifier.VerifyFreshness(t.Context(), nil, card, ChiefStateSnapshot{}, decision, "old"); !errors.Is(err, ErrChiefCardConflict) {
			t.Errorf("%s returned %v", decision, err)
		}
	}
	if err := verifier.VerifyFreshness(t.Context(), nil, card, ChiefStateSnapshot{}, "reject", ""); err != nil {
		t.Fatal(err)
	}
}

func TestEditedCardRequiresObject(t *testing.T) {
	for _, payload := range []string{"", "null", "[]", "false", "{"} {
		if _, _, _, err := ValidateCardDecisionRequest(CoordinatorCardDecideRequest{Decision: "edit", OverridePayload: []byte(payload)}); err == nil {
			t.Errorf("accepted %q", payload)
		}
	}
	decision, _, override, err := ValidateCardDecisionRequest(CoordinatorCardDecideRequest{Decision: " Edit ", OverridePayload: []byte("{}")})
	if err != nil || decision != "edit" || !override {
		t.Fatalf("decision = %q, override = %v, error = %v", decision, override, err)
	}
}
