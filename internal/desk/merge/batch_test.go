package merge

import (
	"slices"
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

func TestAssessBatchRisk(t *testing.T) {
	low := AssessBatchRisk([]BatchPlan{
		{Plan: gitcheck.Integration{Source: "feat/ui"}, Files: []string{"web/src/view.ts", "web/src/view.test.ts"}},
	})
	if low.RiskLevel != RiskLevelLow || low.TotalFiles != 2 || low.DistinctPackages != 1 || low.HighRiskFiles != 0 {
		t.Fatalf("low profile = %+v", low)
	}

	high := AssessBatchRisk([]BatchPlan{
		{
			Plan: gitcheck.Integration{Source: "feat/sec"},
			Files: []string{
				"internal/security/auth.go",
				"internal/eval/run.go",
				"internal/desk/transaction/tx.go",
				"internal/desk/sql/migrations/099.sql",
			},
		},
		{
			Plan: gitcheck.Integration{Source: "feat/docs"},
			Files: []string{
				"openspec/changes/x.md",
				"docs/adr/001.md",
				"internal/testguard/rule.go",
				"pkg/a/a.go", "pkg/b/b.go", "pkg/c/c.go",
			},
		},
	})
	if high.RiskLevel != RiskLevelHigh || high.HighRiskFiles != 7 || high.TotalFiles != 10 || high.DistinctPackages != 10 {
		t.Fatalf("high profile = %+v", high)
	}
}

func TestSelectSafeBatches(t *testing.T) {
	input := BatchInput{Target: "main", TargetHead: "head", UpdateCheckout: true}
	livePlans := []gitcheck.Integration{
		{Target: "main", TargetHead: "head", Source: "feat/a", SHA: "sha-a", CanMerge: true, UpdateCheckout: true},
		{Target: "main", TargetHead: "head", Source: "feat/b", SHA: "sha-b", CanMerge: true, UpdateCheckout: true},
		{Target: "main", TargetHead: "head", Source: "feat/c", SHA: "sha-c", CanMerge: true, UpdateCheckout: true},
		{Target: "main", TargetHead: "head", Source: "feat/d", SHA: "sha-d", CanMerge: true, UpdateCheckout: true},
	}
	items := []BatchItem{
		{Source: "feat/d"},
		{Source: "feat/b", SHA: "sha-b"},
		{Source: "feat/a"},
		{Source: "feat/c"},
	}

	t.Run("low_risk_batch_stays_together_in_requested_order", func(t *testing.T) {
		files := map[string][]string{
			"feat/a": {"pkg/a/1.go"},
			"sha-b":  {"pkg/b/1.go"}, // verifies SHA fallback lookup
			"feat/c": {"pkg/c/1.go"},
			"feat/d": {"pkg/d/1.go"},
		}
		subs, err := SelectSafeBatches(livePlans, input, items, files, DefaultBatchRiskConfig())
		if err != nil {
			t.Fatalf("SelectSafeBatches failed: %v", err)
		}
		if len(subs) != 1 {
			t.Fatalf("len(subs) = %d, want 1", len(subs))
		}
		gotOrder := []string{
			subs[0].Plans[0].Plan.Source,
			subs[0].Plans[1].Plan.Source,
			subs[0].Plans[2].Plan.Source,
			subs[0].Plans[3].Plan.Source,
		}
		wantOrder := []string{"feat/d", "feat/b", "feat/a", "feat/c"}
		if !slices.Equal(gotOrder, wantOrder) {
			t.Fatalf("order = %v, want %v", gotOrder, wantOrder)
		}
		if subs[0].Risk.TotalFiles != 4 || subs[0].Risk.RiskLevel != RiskLevelLow {
			t.Fatalf("risk = %+v", subs[0].Risk)
		}
	})

	t.Run("high_risk_batch_splits_safely_preserving_order", func(t *testing.T) {
		files := map[string][]string{
			"feat/d": {"internal/security/d.go", "internal/eval/d.go", "pkg/d/1.go"},
			"feat/b": {"internal/desk/transaction/b.go", "internal/testguard/b.go", "pkg/b/1.go"},
			"feat/a": {"openspec/changes/a.md", "docs/adr/a.md", "pkg/a/1.go"},
			"feat/c": {"internal/desk/sql/migrations/c.sql", "pkg/c/1.go", "pkg/c/2.go"},
		}
		cfg := BatchRiskConfig{MaxBatchRisk: 0.45, MaxBatchFiles: 6, MaxBatchSize: 2}
		subs, err := SelectSafeBatches(livePlans, input, items, files, cfg)
		if err != nil {
			t.Fatalf("SelectSafeBatches failed: %v", err)
		}
		if len(subs) < 2 {
			t.Fatalf("expected split into >= 2 safe sub-batches, got %d", len(subs))
		}
		var flattened []string
		for i, sub := range subs {
			if sub.Risk.RiskScore > cfg.MaxBatchRisk || sub.Risk.TotalFiles > cfg.MaxBatchFiles || len(sub.Plans) > cfg.MaxBatchSize {
				t.Fatalf("sub[%d] exceeds limits: size=%d risk=%+v", i, len(sub.Plans), sub.Risk)
			}
			for _, p := range sub.Plans {
				flattened = append(flattened, p.Plan.Source)
			}
		}
		wantOrder := []string{"feat/d", "feat/b", "feat/a", "feat/c"}
		if !slices.Equal(flattened, wantOrder) {
			t.Fatalf("flattened order = %v, want %v", flattened, wantOrder)
		}
	})

	t.Run("propagates_select_batch_plans_validation_errors", func(t *testing.T) {
		if _, err := SelectSafeBatches(livePlans, input, []BatchItem{{Source: "missing"}}, nil, DefaultBatchRiskConfig()); err == nil {
			t.Fatalf("expected error for missing branch")
		}
	})
}
