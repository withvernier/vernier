package coordinator

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestChiefPendingSelectionAndOrder(t *testing.T) {
	raw := []byte(`{
   "tasks": [
     {"id":"t","number":42,"repo":"r","title":"Task","plan":2,"history":[
       {"id":22,"plan":2,"key":"R1","commits":{"r":" abc ","other":"xyz"},"result_risk":{"tier":" high "}},
       {"id":21,"plan":2},{"id":20,"plan":1},{"id":19,"plan":2,"decision":"approve"}
     ]},
     {"id":"closed","closed_status":"done","history":[{"id":18}]}
   ],
   "letters": [
     {"id":8,"task":"t","status":"pending"},
     {"id":7,"task":"t","options":["yes","no"],"recommended_option":"yes","recommend_reason":"safe"},
     {"id":6,"task":"t","critical":{"part":"R1"},"options":["later"]},
     {"id":5,"private":true,"critical":{"part":"R1"}},
     {"id":4,"obsolete":true,"status":"pending"},
     {"id":3,"options":["ok"],"answer":"ok"},
     {"id":2,"status":"pending","critical":{"verdict":"done"}},
     {"id":1,"imported":true,"status":"pending"},
     {"id":9,"provenance":{"integrity":"Untrusted"},"options":["a"],"recommended_option":"a","recommend_reason":"hidden"}
   ]
 }`)
	got, err := PendingDecisionsFromState(raw, PendingDelegation{A1: true, A2: true})
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, ChiefPendingDecision{Gate: "A4", SHA: "z"}, ChiefPendingDecision{Gate: "A4", SHA: "a"})
	SortPendingDecisions(got)
	want := []ChiefPendingDecision{
		{Gate: "A3", Kind: "critical", LetterID: 6, TaskKey: "VRN-42", PartKey: "R1", Integrity: "trusted"},
		{Gate: "A1", Kind: "proposal", LetterID: 1, Integrity: "untrusted"},
		{Gate: "A1", Kind: "ask", LetterID: 7, TaskKey: "VRN-42", Options: []string{"yes", "no"}, RecommendedOption: "yes", RecommendReason: "safe", Integrity: "trusted", Delegable: true},
		{Gate: "A1", Kind: "proposal", LetterID: 8, Integrity: "trusted", Delegable: true},
		{Gate: "A1", Kind: "ask", LetterID: 9, Options: []string{"a"}, RecommendedOption: "a", Integrity: "untrusted"},
		{Gate: "A2", Kind: "plan", RequestID: 21, TaskKey: "VRN-42", Title: "Task", Integrity: "trusted", Delegable: true},
		{Gate: "A2", Kind: "submit", RequestID: 22, TaskKey: "VRN-42", PartKey: "R1", Title: "Task", RiskTier: "high", SHA: "abc", Integrity: "trusted"},
		{Gate: "A4", SHA: "a"}, {Gate: "A4", SHA: "z"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("pending decisions (-want +got):\n%s", diff)
	}

	gotA3, err := PendingDecisionsFromState(raw, PendingDelegation{A1: true, A2: true, A3: true})
	if err != nil {
		t.Fatal(err)
	}
	SortPendingDecisions(gotA3)
	for _, d := range gotA3 {
		if !d.Delegable {
			t.Fatalf("expected all A1/A2/A3 pending decisions delegable under A3, got %+v", d)
		}
		if d.Integrity == IntakeIntegrityUntrusted && d.RecommendReason != "" {
			t.Fatalf("untrusted decision leaked RecommendReason under A3: %+v", d)
		}
	}
}

func TestChiefPendingRejectsMalformedSnapshot(t *testing.T) {
	for _, raw := range []string{"", "{", `{"letters":[{"id":1,"status":"pending"},{"id":"bad"}]}`} {
		if got, err := PendingDecisionsFromState([]byte(raw), PendingDelegation{}); err == nil || got != nil {
			t.Fatalf("snapshot %q produced %+v, %v", raw, got, err)
		}
	}
}
