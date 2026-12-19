package review

import (
	"errors"
	"testing"

	"vernier/internal/desk/core/action"
	"vernier/internal/desk/deskkit"
)

func TestPrepareBatchRejectsReplaysAndExternalActions(t *testing.T) {
	approve := action.PartDecision{ID: 1, Verdict: "approve"}
	for _, cmd := range []action.Command{
		{Decisions: []action.PartDecision{approve, approve}},
		{Decisions: []action.PartDecision{approve}, Publish: true},
		{Decisions: []action.PartDecision{approve}, SHA: "abc"},
		{Decisions: []action.PartDecision{{ID: 1, Verdict: "return"}}},
	} {
		if _, err := PrepareBatch(cmd); err == nil {
			t.Errorf("accepted invalid request: %+v", cmd)
		}
	}
}

func TestBatchTargetRequiresCurrentOwnerAndNoCriticalSibling(t *testing.T) {
	const base = `{"tasks":[{"id":"task","repo":"project","history":[{"id":42,"key":"R1"}],"parts":[{"key":"R1","state":"review","request":42}`
	const end = `]}]}`
	batch, err := ParseBatch([]byte(base + end))
	if err != nil {
		t.Fatal(err)
	}
	d := action.PartDecision{ID: 42, Verdict: "approve"}
	if got, err := batch.Target(d); err != nil || got != (Target{TaskID: "task", Part: "R1", Repo: "project"}) {
		t.Fatalf("target %v: %v", got, err)
	}
	if _, err := batch.Target(action.PartDecision{ID: 42, Task: "other"}); !errors.Is(err, deskkit.Stale) {
		t.Fatalf("wrong owner: %v", err)
	}
	blocked, err := ParseBatch([]byte(base + `,{"key":"R2","critical":{"status":"pending"}}` + end))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := blocked.Target(d); err == nil {
		t.Fatal("accepted review despite critical sibling")
	}
}
