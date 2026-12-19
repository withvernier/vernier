package knowledge

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestEvaluateClaimState(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	current := "current"
	resolve := func(context.Context, json.RawMessage) (string, bool, bool) { return current, false, true }
	support := ClaimEvidenceRecord{ID: "one", Kind: "observation", Relation: "supports", Integrity: "trusted", InputDigest: "current", RecordedAt: now}
	contradiction := ClaimEvidenceRecord{ID: "two", Kind: "observation", Relation: "contradicts", Integrity: "untrusted", RecordedAt: now}
	for _, tc := range []struct {
		name     string
		evidence []ClaimEvidenceRecord
		want     string
	}{
		{"empty", nil, ClaimStateUnverified},
		{"support", []ClaimEvidenceRecord{support}, ClaimStateVerified},
		{"contradiction", []ClaimEvidenceRecord{support, contradiction}, ClaimStateContradicted},
		{"draft", []ClaimEvidenceRecord{{Kind: "decision", Relation: "supports", Integrity: "trusted", SourceRef: json.RawMessage(`{"draft_target":"task"}`)}}, ClaimStateUnverified},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := EvaluateClaimState(ctx, tc.evidence, nil, nil, resolve)
			if got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
	current = "changed"
	got, rows := EvaluateClaimState(ctx, []ClaimEvidenceRecord{support}, nil, nil, resolve)
	if got != ClaimStateStaleInput || !rows[0].Stale {
		t.Fatalf("stale: %s %+v", got, rows)
	}
	before := now.Add(-time.Second)
	got, rows = EvaluateClaimState(ctx, []ClaimEvidenceRecord{support}, &before, nil, resolve)
	if got != ClaimStateUnverified || len(rows) != 0 {
		t.Fatalf("recorded-at filtering: %s %+v", got, rows)
	}
}
