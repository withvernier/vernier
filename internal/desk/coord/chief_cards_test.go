package coord

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/schedule"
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

type stubCardVerificationRuntime struct {
	breakerOpen bool
	published   []deskkit.StreamEvent
}

func (r *stubCardVerificationRuntime) BreakerOpen() bool { return r.breakerOpen }
func (r *stubCardVerificationRuntime) PublishEvent(ev deskkit.StreamEvent) {
	r.published = append(r.published, ev)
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

func TestCardVerifierStateDigestAndDefaultTTLFailClosed(t *testing.T) {
	rt := &stubCardVerificationRuntime{}
	verifier := CardVerifier{Runtime: rt}

	// Empty card StateDigest must fail closed on accept/edit.
	if err := verifier.VerifyFreshness(t.Context(), nil, dbgen.CoordinatorActionCard{Kind: coordinator.CardKindPlanProposal}, ChiefStateSnapshot{StateDigest: "d1"}, "accept", "d1"); !errors.Is(err, ErrChiefCardConflict) {
		t.Fatalf("empty card state_digest returned %v, want ErrChiefCardConflict", err)
	}
	// Whitespace expected_state_digest must fail on accept/edit.
	if err := verifier.VerifyFreshness(t.Context(), nil, dbgen.CoordinatorActionCard{Kind: coordinator.CardKindPlanProposal, StateDigest: "d1"}, ChiefStateSnapshot{StateDigest: "d1"}, "accept", "   "); err == nil {
		t.Fatal("expected error for blank expected_state_digest")
	}

	// DefaultActionCardTTL elapsed with NULL ExpiresAt must expire fail-closed.
	oldDispatchCard := dbgen.CoordinatorActionCard{
		ID: 11, Kind: coordinator.CardKindDispatchBatch, StateDigest: "d1",
		CreatedAt: time.Now().UTC().Add(-(DefaultActionCardTTL(coordinator.CardKindDispatchBatch) + time.Minute)),
	}
	if err := verifier.VerifyFreshness(t.Context(), nil, oldDispatchCard, ChiefStateSnapshot{StateDigest: "d1"}, "accept", "d1"); !errors.Is(err, ErrChiefCardConflict) {
		t.Fatalf("expired default TTL card returned %v, want ErrChiefCardConflict", err)
	}
	if len(rt.published) != 1 || rt.published[0].Request != 11 {
		t.Fatalf("expected expiry event for card 11, got %+v", rt.published)
	}

	// StateDigest drift expires stale gate_decision and stale unblock_conflict(merge_result) cards.
	gateCard := dbgen.CoordinatorActionCard{
		ID: 12, Kind: coordinator.CardKindGateDecision, StateDigest: "digest-old", TaskKey: "VRN-1310",
		ProposedAction: json.RawMessage(`{"action":"approve_plan","request_id":99,"task_key":"VRN-1310"}`),
		CreatedAt:      time.Now().UTC(),
	}
	if err := verifier.VerifyFreshness(t.Context(), nil, gateCard, ChiefStateSnapshot{StateDigest: "digest-new"}, "accept", "digest-old"); !errors.Is(err, ErrChiefCardConflict) {
		t.Fatalf("stale gate_decision after digest drift returned %v, want ErrChiefCardConflict", err)
	}
	// Same gate_decision stays valid when pending decision is still live in snapshot.
	liveGateSnap := ChiefStateSnapshot{
		StateDigest:      "digest-new",
		PendingDecisions: []coordinator.ChiefPendingDecision{{RequestID: 99, TaskKey: "VRN-1310"}},
	}
	if err := verifier.VerifyFreshness(t.Context(), nil, gateCard, liveGateSnap, "accept", "digest-old"); err != nil {
		t.Fatalf("live gate_decision unexpectedly failed: %v", err)
	}

	unblockCard := dbgen.CoordinatorActionCard{
		ID: 13, Kind: coordinator.CardKindUnblockConflict, StateDigest: "digest-old", TaskKey: "VRN-1310",
		ProposedAction: json.RawMessage(`{"action":"merge_result","review_request_id":101,"task_key":"VRN-1310"}`),
		CreatedAt:      time.Now().UTC(),
	}
	if err := verifier.VerifyFreshness(t.Context(), nil, unblockCard, ChiefStateSnapshot{StateDigest: "digest-new"}, "accept", "digest-old"); !errors.Is(err, ErrChiefCardConflict) {
		t.Fatalf("stale unblock_conflict after digest drift returned %v, want ErrChiefCardConflict", err)
	}

	// dispatch_batch with malformed ProposedAction or incompatible TaskKey:PartKey fails closed.
	badBatch := dbgen.CoordinatorActionCard{
		ID: 14, Kind: coordinator.CardKindDispatchBatch, StateDigest: "d1",
		ProposedAction: json.RawMessage(`{invalid`), CreatedAt: time.Now().UTC(),
	}
	if err := verifier.VerifyFreshness(t.Context(), nil, badBatch, ChiefStateSnapshot{StateDigest: "d1"}, "accept", "d1"); !errors.Is(err, ErrChiefCardConflict) {
		t.Fatalf("malformed dispatch_batch returned %v, want ErrChiefCardConflict", err)
	}
	taskScopedBatch := dbgen.CoordinatorActionCard{
		ID: 15, Kind: coordinator.CardKindDispatchBatch, StateDigest: "d1",
		TaskKey: "VRN-1310", PartKey: "R1", CreatedAt: time.Now().UTC(),
	}
	if err := verifier.VerifyFreshness(t.Context(), nil, taskScopedBatch, ChiefStateSnapshot{StateDigest: "d1"}, "accept", "d1"); !errors.Is(err, ErrChiefCardConflict) {
		t.Fatalf("incompatible task-scoped dispatch_batch returned %v, want ErrChiefCardConflict", err)
	}
	compatSnap := ChiefStateSnapshot{
		StateDigest: "d1",
		Report:      schedule.Report{Compatible: []schedule.Part{{Task: "VRN-1310", Part: "R1"}}},
	}
	if err := verifier.VerifyFreshness(t.Context(), nil, taskScopedBatch, compatSnap, "accept", "d1"); err != nil {
		t.Fatalf("compatible task-scoped dispatch_batch failed: %v", err)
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
