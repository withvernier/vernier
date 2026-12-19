package merge

import (
	"testing"
	"vernier/internal/gitcheck"
)

func TestSelectBatchPlans(t *testing.T) {
	input := BatchInput{Target: "main", TargetHead: "head", UpdateCheckout: true}
	plans := []gitcheck.Integration{{Target: "main", TargetHead: "head", Source: "a", SHA: "one", SyncHead: "sync", CanMerge: true, UpdateCheckout: true}, {Target: "main", TargetHead: "head", Source: "b", SHA: "two", CanMerge: true, UpdateCheckout: true}}
	selected, err := SelectBatchPlans(plans, input, []BatchItem{{Source: "b"}, {Source: "a", SHA: "one", SyncHead: "sync"}})
	if err != nil || len(selected) != 2 || selected[0].Source != "b" || selected[1].Source != "a" {
		t.Fatalf("selection: %+v %v", selected, err)
	}
	for _, bad := range []BatchItem{{Source: "missing"}, {Source: "a", SHA: "old"}, {Source: "a", SyncHead: "wrong"}} {
		if _, err := SelectBatchPlans(plans, input, []BatchItem{bad}); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	for _, mutate := range []func(*gitcheck.Integration){
		func(p *gitcheck.Integration) { p.CanMerge = false },
		func(p *gitcheck.Integration) { p.UpdateCheckout = false },
		func(p *gitcheck.Integration) { p.MergeBlocked = "blocked" },
		func(p *gitcheck.Integration) { p.Warnings = []string{"warning"} },
		func(p *gitcheck.Integration) { p.Conflicts = []string{"conflict"} },
	} {
		p := plans[0]
		mutate(&p)
		if _, err := SelectBatchPlans([]gitcheck.Integration{p}, input, []BatchItem{{Source: "a"}}); err == nil {
			t.Fatalf("accepted %+v", p)
		}
	}
}
