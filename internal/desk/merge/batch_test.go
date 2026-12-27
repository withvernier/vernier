package merge

import (
	"context"
	"errors"
	"slices"
	"testing"
	"vernier/internal/desk/deskkit"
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

func TestSelectBatchPlansWithTargetAdvance(t *testing.T) {
	input := BatchInput{Target: "main", TargetHead: "head-1", UpdateCheckout: true}
	items := []BatchItem{
		{Source: "a", SHA: "sha-a", SyncHead: "sync-a"},
		{Source: "b", SHA: "sha-b"},
		{Source: "c", SHA: "sha-c", SyncHead: "sync-c"},
	}

	t.Run("no_target_advance_delegates_strictly", func(t *testing.T) {
		plans := []gitcheck.Integration{
			{Target: "main", TargetHead: "head-1", Source: "a", SHA: "sha-a", SyncHead: "sync-a", CanMerge: true, UpdateCheckout: true},
			{Target: "main", TargetHead: "head-1", Source: "b", SHA: "sha-b", CanMerge: true, UpdateCheckout: true},
		}
		callbackCalled := false
		res, err := SelectBatchPlansWithTargetAdvance(plans, input, items[:2], "head-1", func(BatchItem, string) bool {
			callbackCalled = true
			return true
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.TargetAdvanced || res.TargetHead != "head-1" || len(res.SkippedMerged) != 0 || len(res.Plans) != 2 || callbackCalled {
			t.Fatalf("unexpected result: %+v callbackCalled=%v", res, callbackCalled)
		}
		if _, err := SelectBatchPlansWithTargetAdvance(plans, input, items, "head-1", func(BatchItem, string) bool {
			return true
		}); err == nil {
			t.Fatalf("expected error for missing branch without target advance")
		}
	})

	t.Run("skips_already_merged_and_keeps_remaining_on_new_target_head", func(t *testing.T) {
		plans := []gitcheck.Integration{
			{Target: "main", TargetHead: "head-2", Source: "c", SHA: "sha-c", SyncHead: "sync-c", CanMerge: true, UpdateCheckout: true},
			{Target: "main", TargetHead: "head-2", Source: "b", SHA: "sha-b", CanMerge: true, UpdateCheckout: true},
		}
		var checked []string
		res, err := SelectBatchPlansWithTargetAdvance(plans, input, items, "head-2", func(it BatchItem, head string) bool {
			checked = append(checked, it.Source+"@"+head)
			return it.Source == "a" && it.SHA == "sha-a" && head == "head-2"
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.TargetAdvanced || res.TargetHead != "head-2" {
			t.Fatalf("target advance mismatch: %+v", res)
		}
		if len(res.SkippedMerged) != 1 || res.SkippedMerged[0].Source != "a" {
			t.Fatalf("SkippedMerged = %+v, want [a]", res.SkippedMerged)
		}
		if len(res.Plans) != 2 || res.Plans[0].Source != "b" || res.Plans[1].Source != "c" || res.Plans[0].TargetHead != "head-2" {
			t.Fatalf("Plans = %+v, want [b c] on head-2", res.Plans)
		}
		if !slices.Equal(checked, []string{"a@head-2"}) {
			t.Fatalf("checked = %v, want [a@head-2]", checked)
		}
	})

	t.Run("infers_new_target_head_and_handles_unrelated_advance", func(t *testing.T) {
		plans := []gitcheck.Integration{
			{Target: "other", TargetHead: "other-head", Source: "x", SHA: "sha-x", CanMerge: true, UpdateCheckout: true},
			{Target: "main", TargetHead: "head-2", Source: "b", SHA: "sha-b", CanMerge: true, UpdateCheckout: true},
			{Target: "main", TargetHead: "head-2", Source: "c", SHA: "sha-c", SyncHead: "sync-c", CanMerge: true, UpdateCheckout: true},
		}
		res, err := SelectBatchPlansWithTargetAdvance(plans, input, items[1:], "", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.TargetAdvanced || res.TargetHead != "head-2" || len(res.SkippedMerged) != 0 || len(res.Plans) != 2 {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("all_items_already_merged_into_new_target_head", func(t *testing.T) {
		res, err := SelectBatchPlansWithTargetAdvance(nil, input, items[:2], "head-2", func(_ BatchItem, head string) bool {
			return head == "head-2"
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.TargetAdvanced || res.TargetHead != "head-2" || len(res.Plans) != 0 || len(res.SkippedMerged) != 2 {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("rejects_missing_unmerged_changed_sha_and_invalid_plans", func(t *testing.T) {
		assertTargetAdvanceRejections(t, input, items)
	})
}

func assertTargetAdvanceRejections(t *testing.T, input BatchInput, items []BatchItem) {
	t.Helper()
	basePlans := []gitcheck.Integration{
		{Target: "main", TargetHead: "head-2", Source: "b", SHA: "sha-b", CanMerge: true, UpdateCheckout: true},
	}
	if _, err := SelectBatchPlansWithTargetAdvance(basePlans, input, items[:2], "head-2", func(BatchItem, string) bool {
		return false
	}); err == nil {
		t.Fatalf("expected error when missing branch is not merged")
	}
	if _, err := SelectBatchPlansWithTargetAdvance(basePlans, input, items[:2], "head-2", nil); err == nil {
		t.Fatalf("expected error when callback is nil and branch is missing")
	}

	changedSHA := []gitcheck.Integration{
		{Target: "main", TargetHead: "head-2", Source: "a", SHA: "sha-a-new", SyncHead: "sync-a", CanMerge: true, UpdateCheckout: true},
		basePlans[0],
	}
	if _, err := SelectBatchPlansWithTargetAdvance(changedSHA, input, items[:2], "head-2", func(BatchItem, string) bool {
		return true
	}); err == nil {
		t.Fatalf("expected error when branch SHA changed even if callback returns true")
	}

	inconsistent := []gitcheck.Integration{
		{Target: "main", TargetHead: "head-2", Source: "a", SHA: "sha-a", SyncHead: "sync-a", CanMerge: true, UpdateCheckout: true},
		{Target: "main", TargetHead: "head-3", Source: "b", SHA: "sha-b", CanMerge: true, UpdateCheckout: true},
	}
	if _, err := SelectBatchPlansWithTargetAdvance(inconsistent, input, items[:2], "", nil); err == nil {
		t.Fatalf("expected error for inconsistent live TargetHead values")
	}

	for _, tc := range []struct {
		name   string
		mutate func(*gitcheck.Integration)
		stale  bool
	}{
		{name: "cannot_merge", mutate: func(p *gitcheck.Integration) { p.CanMerge = false }, stale: true},
		{name: "update_checkout", mutate: func(p *gitcheck.Integration) { p.UpdateCheckout = false }},
		{name: "merge_blocked", mutate: func(p *gitcheck.Integration) { p.MergeBlocked = "blocked" }},
		{name: "warnings", mutate: func(p *gitcheck.Integration) { p.Warnings = []string{"warn"} }},
		{name: "conflicts", mutate: func(p *gitcheck.Integration) { p.Conflicts = []string{"file.go"} }},
	} {
		p := basePlans[0]
		tc.mutate(&p)
		_, err := SelectBatchPlansWithTargetAdvance([]gitcheck.Integration{p}, input, []BatchItem{items[1]}, "head-2", nil)
		if err == nil {
			t.Fatalf("%s: expected error for invalid plan on new TargetHead", tc.name)
		}
		if tc.stale && !errors.Is(err, deskkit.Stale) {
			t.Fatalf("%s: err = %v, want deskkit.Stale", tc.name, err)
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
		assertHighRiskBatchSplitsSafely(t, livePlans, input, items)
	})

	t.Run("propagates_select_batch_plans_validation_errors", func(t *testing.T) {
		if _, err := SelectSafeBatches(livePlans, input, []BatchItem{{Source: "missing"}}, nil, DefaultBatchRiskConfig()); err == nil {
			t.Fatalf("expected error for missing branch")
		}
	})
}

func assertHighRiskBatchSplitsSafely(t *testing.T, livePlans []gitcheck.Integration, input BatchInput, items []BatchItem) {
	t.Helper()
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
}

func TestBisectBatchMultiChunkConflictDecomposition(t *testing.T) {
	t.Run("four_chunks_both_halves_pass", func(t *testing.T) {
		assertBisectFourChunksBothHalvesPass(t)
	})

	t.Run("three_chunks_nested_right_conflict", func(t *testing.T) {
		assertBisectThreeChunksNestedRightConflict(t)
	})

	t.Run("four_chunks_left_fails_right_passes_and_both_fail", func(t *testing.T) {
		candidates := []string{"A", "B", "C", "D", "E", "F"}
		for _, tc := range []struct {
			name     string
			conflict func([]string) bool
			wantSeq  [][]string
		}{
			{
				name: "left_only",
				conflict: func(s []string) bool {
					return slices.Contains(s, "A") && slices.Contains(s, "C")
				},
				wantSeq: [][]string{{"A"}, {"C"}, {"D", "F"}},
			},
			{
				name: "both_halves",
				conflict: func(s []string) bool {
					return (slices.Contains(s, "A") && slices.Contains(s, "C")) ||
						(slices.Contains(s, "D") && slices.Contains(s, "F"))
				},
				wantSeq: [][]string{{"A"}, {"C"}, {"D"}, {"F"}},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				assertBisectFourChunksHalfConflictCase(t, candidates, tc.conflict, tc.wantSeq)
			})
		}
	})
}

func assertBisectFourChunksBothHalvesPass(t *testing.T) {
	t.Helper()
	candidates := []string{"A", "B", "C", "D", "E", "F"}
	probe := func(_ context.Context, subset []string) (bool, error) {
		if slices.Contains(subset, "B") || slices.Contains(subset, "E") {
			return false, nil
		}
		if slices.Contains(subset, "A") && slices.Contains(subset, "F") {
			return false, nil
		}
		return true, nil
	}
	res, err := BisectBatch(context.Background(), candidates, probe, BisectOptions{})
	if err != nil {
		t.Fatalf("BisectBatch failed: %v", err)
	}
	if res.Passed != nil || !res.InteractionConflict {
		t.Fatalf("Passed=%v InteractionConflict=%v, want nil and true", res.Passed, res.InteractionConflict)
	}
	if !slices.Equal(res.Culprits, []string{"B", "E"}) {
		t.Fatalf("Culprits = %v, want [B E]", res.Culprits)
	}
	if len(res.Sequential) != 2 || !slices.Equal(res.Sequential[0], []string{"A", "C"}) || !slices.Equal(res.Sequential[1], []string{"D", "F"}) {
		t.Fatalf("Sequential = %v, want [[A C] [D F]]", res.Sequential)
	}
	assertSequentialProven(t, probe, res.Sequential, []string{"A", "C", "D", "F"})
}

func assertBisectThreeChunksNestedRightConflict(t *testing.T) {
	t.Helper()
	candidates := []string{"A", "B", "C", "D", "E"}
	probe := func(_ context.Context, subset []string) (bool, error) {
		if slices.Contains(subset, "B") || slices.Contains(subset, "D") {
			return false, nil
		}
		if slices.Contains(subset, "C") && slices.Contains(subset, "E") {
			return false, nil
		}
		return true, nil
	}
	res, err := BisectBatch(context.Background(), candidates, probe, BisectOptions{})
	if err != nil {
		t.Fatalf("BisectBatch failed: %v", err)
	}
	if res.Passed != nil || !res.InteractionConflict {
		t.Fatalf("Passed=%v InteractionConflict=%v, want nil and true", res.Passed, res.InteractionConflict)
	}
	if !slices.Equal(res.Culprits, []string{"B", "D"}) {
		t.Fatalf("Culprits = %v, want [B D]", res.Culprits)
	}
	assertSequentialProven(t, probe, res.Sequential, []string{"A", "C", "E"})
}

func assertBisectFourChunksHalfConflictCase(t *testing.T, candidates []string, conflict func([]string) bool, wantSeq [][]string) {
	t.Helper()
	probe := func(_ context.Context, subset []string) (bool, error) {
		if slices.Contains(subset, "B") || slices.Contains(subset, "E") || conflict(subset) {
			return false, nil
		}
		return true, nil
	}
	res, err := BisectBatch(context.Background(), candidates, probe, BisectOptions{})
	if err != nil {
		t.Fatalf("BisectBatch failed: %v", err)
	}
	if res.Passed != nil || !res.InteractionConflict || !slices.Equal(res.Culprits, []string{"B", "E"}) {
		t.Fatalf("unexpected res = %+v", res)
	}
	if len(res.Sequential) != len(wantSeq) {
		t.Fatalf("Sequential = %v, want %v", res.Sequential, wantSeq)
	}
	for i := range wantSeq {
		if !slices.Equal(res.Sequential[i], wantSeq[i]) {
			t.Fatalf("Sequential[%d] = %v, want %v", i, res.Sequential[i], wantSeq[i])
		}
	}
	assertSequentialProven(t, probe, res.Sequential, []string{"A", "C", "D", "F"})
}

func TestBisectBatchFinalVerificationErrors(t *testing.T) {
	candidates := []string{"A", "B", "C"}
	probe := func(_ context.Context, subset []string) (bool, error) {
		if slices.Contains(subset, "C") {
			return false, nil
		}
		if slices.Contains(subset, "A") && slices.Contains(subset, "B") {
			return false, nil
		}
		return true, nil
	}

	t.Run("max_probes_exhausted_on_final_verify", func(t *testing.T) {
		res, err := BisectBatch(context.Background(), candidates, probe, BisectOptions{
			InitialFailed: true,
			MaxProbes:     4,
		})
		if !errors.Is(err, ErrBisectProbeLimit) {
			t.Fatalf("err = %v, want ErrBisectProbeLimit", err)
		}
		if res.ProbeCount != 4 || len(res.Passed) != 0 {
			t.Fatalf("ProbeCount=%d Passed=%v, want 4 and empty", res.ProbeCount, res.Passed)
		}
	})

	t.Run("ctx_canceled_on_final_verify", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		res, err := BisectBatch(ctx, candidates, func(_ context.Context, subset []string) (bool, error) {
			if slices.Equal(subset, []string{"A", "B"}) {
				cancel()
				return true, nil
			}
			return !slices.Contains(subset, "C"), nil
		}, BisectOptions{InitialFailed: true})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if len(res.Passed) != 0 {
			t.Fatalf("Passed = %v, want empty on canceled final verification", res.Passed)
		}
	})
}

func TestSelectBatchFilterReadyPlansAndDeferred(t *testing.T) {
	plans := []gitcheck.Integration{
		{Target: "main", TargetHead: "h1", Source: "feat/ready-1", SHA: "sha-1", CanMerge: true, UpdateCheckout: true},
		{Target: "main", TargetHead: "h1", Source: "feat/blocked", SHA: "sha-2", CanMerge: false, MergeBlocked: "ожидает R2", UpdateCheckout: true},
		{Target: "main", TargetHead: "h1", Source: "feat/not-ready", SHA: "sha-3", CanMerge: false, UpdateCheckout: true},
		{Target: "main", TargetHead: "h1", Source: "feat/conflict", SHA: "sha-4", CanMerge: true, Conflicts: []string{"a.go"}, UpdateCheckout: true},
		{Target: "main", TargetHead: "h1", Source: "feat/warn", SHA: "sha-5", CanMerge: true, Warnings: []string{"stale sync"}, UpdateCheckout: true},
		{Target: "main", TargetHead: "h1", Source: "feat/ready-2", SHA: "sha-6", CanMerge: true, UpdateCheckout: true},
	}

	ready, deferred := FilterReadyBatchPlans(plans)
	if len(ready) != 2 || ready[0].Source != "feat/ready-1" || ready[1].Source != "feat/ready-2" {
		t.Fatalf("ready = %+v, want [feat/ready-1 feat/ready-2]", ready)
	}
	if len(deferred) != 4 {
		t.Fatalf("len(deferred) = %d, want 4: %+v", len(deferred), deferred)
	}
	if deferred[0].Source != "feat/blocked" || deferred[0].SHA != "sha-2" || deferred[0].Reason != "ожидает R2" {
		t.Fatalf("deferred[0] = %+v, want feat/blocked with MergeBlocked reason", deferred[0])
	}
	if deferred[1].Source != "feat/not-ready" || deferred[1].SHA != "sha-3" || deferred[1].Reason == "" {
		t.Fatalf("deferred[1] = %+v, want feat/not-ready with non-empty reason", deferred[1])
	}
	if deferred[2].Source != "feat/conflict" || deferred[3].Source != "feat/warn" || deferred[3].Reason != "stale sync" {
		t.Fatalf("deferred[2..3] = %+v", deferred[2:])
	}
}

func TestSelectBatchReadyPlansWithTargetAdvance(t *testing.T) {
	input := BatchInput{Target: "main", TargetHead: "head-1", UpdateCheckout: true}
	items := []BatchItem{
		{Source: "feat/merged", SHA: "sha-m"},
		{Source: "feat/ready-1", SHA: "sha-1"},
		{Source: "feat/blocked", SHA: "sha-2"},
		{Source: "feat/ready-2", SHA: "sha-3"},
	}

	t.Run("defers_blocked_without_target_advance_and_keeps_ready_order", func(t *testing.T) {
		plans := []gitcheck.Integration{
			{Target: "main", TargetHead: "head-1", Source: "feat/ready-1", SHA: "sha-1", CanMerge: true, UpdateCheckout: true},
			{Target: "main", TargetHead: "head-1", Source: "feat/blocked", SHA: "sha-2", CanMerge: false, MergeBlocked: "ждёт часть R2", UpdateCheckout: true},
			{Target: "main", TargetHead: "head-1", Source: "feat/ready-2", SHA: "sha-3", CanMerge: true, UpdateCheckout: true},
		}
		sel, err := SelectReadyBatchPlansWithTargetAdvance(plans, input, items[1:], "head-1", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if sel.TargetAdvanced || sel.TargetHead != "head-1" {
			t.Fatalf("unexpected target metadata: %+v", sel)
		}
		if len(sel.Plans) != 2 || sel.Plans[0].Source != "feat/ready-1" || sel.Plans[1].Source != "feat/ready-2" {
			t.Fatalf("Plans = %+v, want [feat/ready-1 feat/ready-2]", sel.Plans)
		}
		if len(sel.DeferredBlocked) != 1 || sel.DeferredBlocked[0].Source != "feat/blocked" || sel.DeferredBlocked[0].Reason != "ждёт часть R2" {
			t.Fatalf("DeferredBlocked = %+v", sel.DeferredBlocked)
		}
	})

	t.Run("defers_blocked_and_skips_already_merged_on_target_advance", func(t *testing.T) {
		plans := []gitcheck.Integration{
			{Target: "main", TargetHead: "head-2", Source: "feat/ready-1", SHA: "sha-1", CanMerge: true, UpdateCheckout: true},
			{Target: "main", TargetHead: "head-2", Source: "feat/blocked", SHA: "sha-2", CanMerge: false, MergeBlocked: "заблокировано", UpdateCheckout: true},
			{Target: "main", TargetHead: "head-2", Source: "feat/ready-2", SHA: "sha-3", CanMerge: true, UpdateCheckout: true},
		}
		sel, err := SelectReadyBatchPlansWithTargetAdvance(plans, input, items, "head-2", func(it BatchItem, head string) bool {
			return it.Source == "feat/merged" && head == "head-2"
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !sel.TargetAdvanced || sel.TargetHead != "head-2" {
			t.Fatalf("unexpected target advance: %+v", sel)
		}
		if len(sel.SkippedMerged) != 1 || sel.SkippedMerged[0].Source != "feat/merged" {
			t.Fatalf("SkippedMerged = %+v", sel.SkippedMerged)
		}
		if len(sel.Plans) != 2 || sel.Plans[0].Source != "feat/ready-1" || sel.Plans[1].Source != "feat/ready-2" {
			t.Fatalf("Plans = %+v", sel.Plans)
		}
		if len(sel.DeferredBlocked) != 1 || sel.DeferredBlocked[0].Source != "feat/blocked" {
			t.Fatalf("DeferredBlocked = %+v", sel.DeferredBlocked)
		}
	})

	t.Run("rejects_update_checkout_mismatch_and_changed_sha", func(t *testing.T) {
		badMode := []gitcheck.Integration{
			{Target: "main", TargetHead: "head-1", Source: "feat/ready-1", SHA: "sha-1", CanMerge: true, UpdateCheckout: false},
		}
		if _, err := SelectReadyBatchPlansWithTargetAdvance(badMode, input, []BatchItem{{Source: "feat/ready-1", SHA: "sha-1"}}, "head-1", nil); err == nil {
			t.Fatalf("expected error on UpdateCheckout mismatch")
		}
		badSHA := []gitcheck.Integration{
			{Target: "main", TargetHead: "head-1", Source: "feat/ready-1", SHA: "sha-other", CanMerge: true, UpdateCheckout: true},
		}
		if _, err := SelectReadyBatchPlansWithTargetAdvance(badSHA, input, []BatchItem{{Source: "feat/ready-1", SHA: "sha-1"}}, "head-1", nil); err == nil {
			t.Fatalf("expected error on changed SHA")
		}
	})
}
