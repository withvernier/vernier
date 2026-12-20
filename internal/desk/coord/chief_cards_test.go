package coord

import (
	"errors"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
)

type panicCardVerificationRuntime struct {
	t *testing.T
}

func (r panicCardVerificationRuntime) BreakerOpen() bool {
	r.t.Fatal("checked breaker for stale digest")
	return true
}

func (r panicCardVerificationRuntime) PublishEvent(deskkit.StreamEvent) {
	r.t.Fatal("published expired event")
}

func TestCardVerifierRejectsUnexpectedDigestBeforeExpiry(t *testing.T) {
	verifier := CardVerifier{Runtime: panicCardVerificationRuntime{t: t}}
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
