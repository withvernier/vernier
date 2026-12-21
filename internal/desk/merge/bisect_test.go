package merge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"vernier/internal/gitcheck"
)

func TestBisectBatchSingleCulpritOfEight(t *testing.T) {
	candidates := []string{"c0", "c1", "c2", "c3", "c4", "c5", "c6", "c7"}

	for culpritIdx, culprit := range candidates {
		t.Run(fmt.Sprintf("culprit_%d_default", culpritIdx), func(t *testing.T) {
			probe := func(_ context.Context, subset []string) (bool, error) {
				return !slices.Contains(subset, culprit), nil
			}
			res, err := BisectBatch(context.Background(), candidates, probe, BisectOptions{})
			if err != nil {
				t.Fatalf("BisectBatch failed: %v", err)
			}
			if res.InteractionConflict {
				t.Fatalf("unexpected interaction conflict")
			}
			if len(res.Sequential) != 0 {
				t.Fatalf("unexpected sequential groups: %v", res.Sequential)
			}
			if !slices.Equal(res.Culprits, []string{culprit}) {
				t.Fatalf("culprits = %v, want [%s]", res.Culprits, culprit)
			}
			wantPassed := slices.Concat(candidates[:culpritIdx], candidates[culpritIdx+1:])
			if !slices.Equal(res.Passed, wantPassed) {
				t.Fatalf("passed = %v, want %v", res.Passed, wantPassed)
			}
			if res.ProbeCount > 8 {
				t.Fatalf("ProbeCount = %d, want <= 8 (O(log N) + final verification)", res.ProbeCount)
			}
		})

		t.Run(fmt.Sprintf("culprit_%d_initial_failed", culpritIdx), func(t *testing.T) {
			probe := func(_ context.Context, subset []string) (bool, error) {
				return !slices.Contains(subset, culprit), nil
			}
			res, err := BisectBatch(context.Background(), candidates, probe, BisectOptions{InitialFailed: true})
			if err != nil {
				t.Fatalf("BisectBatch failed: %v", err)
			}
			if !slices.Equal(res.Culprits, []string{culprit}) {
				t.Fatalf("culprits = %v, want [%s]", res.Culprits, culprit)
			}
			wantPassed := slices.Concat(candidates[:culpritIdx], candidates[culpritIdx+1:])
			if !slices.Equal(res.Passed, wantPassed) {
				t.Fatalf("passed = %v, want %v", res.Passed, wantPassed)
			}
			if res.ProbeCount > 7 {
				t.Fatalf("ProbeCount = %d, want <= 7 with InitialFailed + final verification", res.ProbeCount)
			}
		})
	}
}

func TestBisectBatchLogarithmicScalingSixteen(t *testing.T) {
	candidates := make([]int, 16)
	for i := range candidates {
		candidates[i] = i
	}
	probe := func(_ context.Context, subset []int) (bool, error) {
		return !slices.Contains(subset, 11), nil
	}
	res, err := BisectBatch(context.Background(), candidates, probe, BisectOptions{})
	if err != nil {
		t.Fatalf("BisectBatch failed: %v", err)
	}
	if !slices.Equal(res.Culprits, []int{11}) {
		t.Fatalf("culprits = %v, want [11]", res.Culprits)
	}
	if len(res.Passed) != 15 {
		t.Fatalf("len(Passed) = %d, want 15", len(res.Passed))
	}
	// 1 full-batch probe + 2 * log2(16) + 1 final combined verification = 10 probes, strictly less than linear 16.
	if res.ProbeCount > 10 {
		t.Fatalf("ProbeCount = %d, want <= 10", res.ProbeCount)
	}
}

func TestBisectBatchTwoCulpritsInDifferentHalves(t *testing.T) {
	candidates := []string{"c0", "c1", "c2", "c3", "c4", "c5", "c6", "c7"}
	bad := map[string]bool{"c1": true, "c6": true}
	probe := func(_ context.Context, subset []string) (bool, error) {
		for _, item := range subset {
			if bad[item] {
				return false, nil
			}
		}
		return true, nil
	}

	res, err := BisectBatch(context.Background(), candidates, probe, BisectOptions{})
	if err != nil {
		t.Fatalf("BisectBatch failed: %v", err)
	}
	if res.InteractionConflict {
		t.Fatalf("unexpected interaction conflict")
	}
	wantCulprits := []string{"c1", "c6"}
	wantPassed := []string{"c0", "c2", "c3", "c4", "c5", "c7"}
	if !slices.Equal(res.Culprits, wantCulprits) {
		t.Fatalf("culprits = %v, want %v", res.Culprits, wantCulprits)
	}
	if !slices.Equal(res.Passed, wantPassed) {
		t.Fatalf("passed = %v, want %v", res.Passed, wantPassed)
	}
	if res.ProbeCount != 12 {
		t.Fatalf("ProbeCount = %d, want 12", res.ProbeCount)
	}
}

func TestBisectBatchAllGreen(t *testing.T) {
	candidates := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	probe := func(_ context.Context, _ []string) (bool, error) {
		return true, nil
	}
	res, err := BisectBatch(context.Background(), candidates, probe, BisectOptions{})
	if err != nil {
		t.Fatalf("BisectBatch failed: %v", err)
	}
	if len(res.Culprits) != 0 {
		t.Fatalf("culprits = %v, want empty", res.Culprits)
	}
	if !slices.Equal(res.Passed, candidates) {
		t.Fatalf("passed = %v, want %v", res.Passed, candidates)
	}
	if res.InteractionConflict {
		t.Fatalf("unexpected interaction conflict")
	}
	if res.ProbeCount != 1 {
		t.Fatalf("ProbeCount = %d, want 1", res.ProbeCount)
	}
}

func TestBisectBatchAllFailing(t *testing.T) {
	candidates := []string{"a", "b", "c", "d"}
	probe := func(_ context.Context, _ []string) (bool, error) {
		return false, nil
	}
	res, err := BisectBatch(context.Background(), candidates, probe, BisectOptions{})
	if err != nil {
		t.Fatalf("BisectBatch failed: %v", err)
	}
	if len(res.Passed) != 0 {
		t.Fatalf("passed = %v, want empty", res.Passed)
	}
	if !slices.Equal(res.Culprits, candidates) {
		t.Fatalf("culprits = %v, want %v", res.Culprits, candidates)
	}
	if res.InteractionConflict {
		t.Fatalf("unexpected interaction conflict")
	}
}

func TestBisectBatchInteractionConflict(t *testing.T) {
	t.Run("pair_conflict", func(t *testing.T) {
		candidates := []string{"A", "B"}
		probe := func(_ context.Context, subset []string) (bool, error) {
			if slices.Contains(subset, "A") && slices.Contains(subset, "B") {
				return false, nil
			}
			return true, nil
		}
		res, err := BisectBatch(context.Background(), candidates, probe, BisectOptions{})
		if err != nil {
			t.Fatalf("BisectBatch failed: %v", err)
		}
		if !res.InteractionConflict {
			t.Fatalf("InteractionConflict = false, want true")
		}
		if len(res.Culprits) != 0 {
			t.Fatalf("culprits = %v, want empty (neither fails alone)", res.Culprits)
		}
		if len(res.Passed) != 0 {
			t.Fatalf("passed = %v, want empty (pair cannot merge together)", res.Passed)
		}
		if len(res.Sequential) != 2 || !slices.Equal(res.Sequential[0], []string{"A"}) || !slices.Equal(res.Sequential[1], []string{"B"}) {
			t.Fatalf("sequential = %v, want [[A] [B]]", res.Sequential)
		}
		if res.ProbeCount != 3 {
			t.Fatalf("ProbeCount = %d, want 3", res.ProbeCount)
		}
	})

	t.Run("healthy_left_and_conflicting_right_no_loss", func(t *testing.T) {
		candidates := []string{"A", "B", "C", "D"}
		probe := func(_ context.Context, subset []string) (bool, error) {
			if slices.Contains(subset, "C") && slices.Contains(subset, "D") {
				return false, nil
			}
			return true, nil
		}
		res, err := BisectBatch(context.Background(), candidates, probe, BisectOptions{})
		if err != nil {
			t.Fatalf("BisectBatch failed: %v", err)
		}
		if !res.InteractionConflict {
			t.Fatalf("InteractionConflict = false, want true")
		}
		if !slices.Equal(res.Passed, []string{"A", "B"}) {
			t.Fatalf("passed = %v, want [A B]", res.Passed)
		}
		if len(res.Culprits) != 0 {
			t.Fatalf("culprits = %v, want empty", res.Culprits)
		}
		if len(res.Sequential) != 2 || !slices.Equal(res.Sequential[0], []string{"C"}) || !slices.Equal(res.Sequential[1], []string{"D"}) {
			t.Fatalf("sequential = %v, want [[C] [D]]", res.Sequential)
		}
		accounted := len(res.Passed) + len(res.Culprits)
		for _, seq := range res.Sequential {
			accounted += len(seq)
		}
		if accounted != len(candidates) {
			t.Fatalf("accounted = %d, want %d (candidate lost)", accounted, len(candidates))
		}
	})
}

func TestBisectBatchContextCancellationAndLimits(t *testing.T) {
	candidates := []string{"c0", "c1", "c2", "c3", "c4", "c5", "c6", "c7"}

	t.Run("pre_canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		calls := 0
		res, err := BisectBatch(ctx, candidates, func(_ context.Context, _ []string) (bool, error) {
			calls++
			return true, nil
		}, BisectOptions{})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if calls != 0 || res.ProbeCount != 0 {
			t.Fatalf("calls=%d ProbeCount=%d, want 0", calls, res.ProbeCount)
		}
	})

	t.Run("canceled_mid_bisection", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		calls := 0
		res, err := BisectBatch(ctx, candidates, func(_ context.Context, _ []string) (bool, error) {
			calls++
			if calls == 2 {
				cancel()
			}
			return false, nil
		}, BisectOptions{})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if calls != 2 || res.ProbeCount != 2 {
			t.Fatalf("calls=%d ProbeCount=%d, want 2", calls, res.ProbeCount)
		}
	})

	t.Run("probe_error_aborts", func(t *testing.T) {
		boom := errors.New("ci runner unavailable")
		res, err := BisectBatch(context.Background(), candidates, func(_ context.Context, subset []string) (bool, error) {
			if len(subset) == len(candidates) {
				return false, nil
			}
			return false, boom
		}, BisectOptions{})
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want %v", err, boom)
		}
		if res.ProbeCount != 2 {
			t.Fatalf("ProbeCount = %d, want 2", res.ProbeCount)
		}
	})

	t.Run("max_probes_enforced", func(t *testing.T) {
		res, err := BisectBatch(context.Background(), candidates, func(_ context.Context, _ []string) (bool, error) {
			return false, nil
		}, BisectOptions{MaxProbes: 3})
		if !errors.Is(err, ErrBisectProbeLimit) {
			t.Fatalf("err = %v, want ErrBisectProbeLimit", err)
		}
		if res.ProbeCount != 3 {
			t.Fatalf("ProbeCount = %d, want 3", res.ProbeCount)
		}
	})
}

func TestBisectBatchEdgeCasesAndIntegrationType(t *testing.T) {
	emptyRes, err := BisectBatch[gitcheck.Integration](context.Background(), nil, nil, BisectOptions{})
	if err != nil || emptyRes.ProbeCount != 0 || len(emptyRes.Passed) != 0 || len(emptyRes.Culprits) != 0 {
		t.Fatalf("empty bisect = %+v %v", emptyRes, err)
	}

	plans := []gitcheck.Integration{{Source: "feat/a", SHA: "aaa"}}
	if _, err := BisectBatch(context.Background(), plans, nil, BisectOptions{}); !errors.Is(err, ErrNilBisectProbe) {
		t.Fatalf("nil probe err = %v, want ErrNilBisectProbe", err)
	}

	singleFail, err := BisectBatch(context.Background(), plans, func(_ context.Context, _ []gitcheck.Integration) (bool, error) {
		return false, nil
	}, BisectOptions{InitialFailed: true})
	if err != nil || singleFail.ProbeCount != 0 || len(singleFail.Culprits) != 1 || singleFail.Culprits[0].Source != "feat/a" {
		t.Fatalf("single InitialFailed = %+v %v", singleFail, err)
	}
}

func TestEvaluateBatchRiskBLRD(t *testing.T) {
	cfg := DefaultBatchRiskConfig()

	empty := EvaluateBatchRisk(nil, cfg)
	if empty.RiskScore != 0 || empty.RiskLevel != RiskLevelLow || empty.TotalFiles != 0 || empty.DistinctPackages != 0 {
		t.Fatalf("empty profile = %+v", empty)
	}

	lowPlans := []BatchPlan{
		{Plan: gitcheck.Integration{Source: "feat/a"}, Files: []string{"internal/desk/merge/batch.go", "internal/desk/merge/batch_test.go"}},
		{Plan: gitcheck.Integration{Source: "feat/b"}, Files: []string{"internal/desk/evaluate/helper.go", "my_security/notes.md"}},
	}
	low := EvaluateBatchRisk(lowPlans, cfg)
	if low.TotalFiles != 4 || low.DistinctPackages != 3 || low.HighRiskFiles != 0 || low.OverlapFiles != 0 {
		t.Fatalf("low counts = %+v", low)
	}
	if low.RiskLevel != RiskLevelLow || low.RiskScore <= 0 || low.RiskScore >= cfg.ElevatedThreshold {
		t.Fatalf("low risk = %+v", low)
	}

	highPlans := []BatchPlan{
		{
			Plan: gitcheck.Integration{Source: "feat/mig"},
			Files: []string{
				"openspec/changes/vrn-811.md",
				"docs/adr/0042-bisect.md",
				"internal/desk/sql/migrations/042_bisect.sql",
				"internal/desk/sql/migrations/042_bisect.sql", // duplicate inside same plan must not count as overlap
			},
		},
		{
			Plan: gitcheck.Integration{Source: "feat/core"},
			Files: []string{
				"internal/security/policy.go",
				"internal/eval/runner.go",
				"internal/desk/transaction/decisions.go",
				"internal/testguard/guard.go",
				"openspec/changes/vrn-811.md", // cross-plan overlap
			},
		},
		{
			Plan: gitcheck.Integration{Source: "feat/extra"},
			Files: []string{
				"pkg/a/1.go", "pkg/b/2.go", "pkg/c/3.go", "pkg/d/4.go",
				"pkg/e/5.go", "pkg/f/6.go", "pkg/g/7.go", "pkg/h/8.go",
			},
		},
	}
	high := EvaluateBatchRisk(highPlans, cfg)
	if high.TotalFiles != 15 {
		t.Fatalf("TotalFiles = %d, want 15", high.TotalFiles)
	}
	if high.HighRiskFiles != 7 {
		t.Fatalf("HighRiskFiles = %d, want 7 (all default high-risk zones matched); paths=%v", high.HighRiskFiles, high.HighRiskPaths)
	}
	if high.OverlapFiles != 1 {
		t.Fatalf("OverlapFiles = %d, want 1", high.OverlapFiles)
	}
	if high.DistinctPackages != 15 {
		t.Fatalf("DistinctPackages = %d, want 15", high.DistinctPackages)
	}
	if high.RiskLevel != RiskLevelHigh || high.RiskScore < cfg.HighThreshold || high.RiskScore > 1 {
		t.Fatalf("high risk = %+v", high)
	}
}

func TestPartitionSafeBatches(t *testing.T) {
	cfg := BatchRiskConfig{
		MaxBatchRisk:  0.45,
		MaxBatchFiles: 6,
		MaxBatchSize:  3,
	}

	if got := PartitionSafeBatches(nil, cfg); len(got) != 0 {
		t.Fatalf("empty partition = %+v, want empty", got)
	}

	t.Run("low_risk_stays_single_batch", func(t *testing.T) {
		plans := []BatchPlan{
			{Plan: gitcheck.Integration{Source: "feat/1"}, Files: []string{"pkg/a/1.go"}},
			{Plan: gitcheck.Integration{Source: "feat/2"}, Files: []string{"pkg/a/2.go"}},
			{Plan: gitcheck.Integration{Source: "feat/3"}, Files: []string{"pkg/a/3.go"}},
		}
		subs := PartitionSafeBatches(plans, cfg)
		if len(subs) != 1 {
			t.Fatalf("len(subs) = %d, want 1", len(subs))
		}
		if subs[0].ExceedsLimit || len(subs[0].Plans) != 3 {
			t.Fatalf("sub[0] = %+v", subs[0])
		}
	})

	t.Run("high_risk_and_size_split_deterministically_preserving_order", func(t *testing.T) {
		plans := []BatchPlan{
			{Plan: gitcheck.Integration{Source: "p1"}, Files: []string{"pkg/a/1.go", "pkg/a/2.go", "internal/security/a.go"}},
			{Plan: gitcheck.Integration{Source: "p2"}, Files: []string{"pkg/b/1.go", "pkg/b/2.go", "internal/eval/b.go"}},
			{Plan: gitcheck.Integration{Source: "p3"}, Files: []string{"pkg/c/1.go", "pkg/c/2.go", "internal/testguard/c.go"}},
			{Plan: gitcheck.Integration{Source: "p4"}, Files: []string{"pkg/d/1.go", "pkg/d/2.go"}},
			{Plan: gitcheck.Integration{Source: "p5"}, Files: []string{"pkg/e/1.go", "pkg/e/2.go"}},
		}
		subs1 := PartitionSafeBatches(plans, cfg)
		subs2 := PartitionSafeBatches(plans, cfg)
		if len(subs1) < 2 {
			t.Fatalf("expected split into >= 2 sub-batches, got %d", len(subs1))
		}
		if len(subs1) != len(subs2) {
			t.Fatalf("non-deterministic partition count: %d vs %d", len(subs1), len(subs2))
		}
		var order []string
		for i, sub := range subs1 {
			if sub.Index != i {
				t.Fatalf("sub[%d].Index = %d", i, sub.Index)
			}
			if sub.ExceedsLimit {
				t.Fatalf("sub[%d] unexpectedly exceeds limit: %+v", i, sub.Risk)
			}
			if len(sub.Plans) > cfg.MaxBatchSize || sub.Risk.TotalFiles > cfg.MaxBatchFiles || sub.Risk.RiskScore > cfg.MaxBatchRisk {
				t.Fatalf("sub[%d] violated limits: size=%d risk=%+v", i, len(sub.Plans), sub.Risk)
			}
			if len(sub.Plans) != len(subs2[i].Plans) {
				t.Fatalf("non-deterministic sub-batch %d size", i)
			}
			for _, p := range sub.Plans {
				order = append(order, p.Plan.Source)
			}
		}
		wantOrder := []string{"p1", "p2", "p3", "p4", "p5"}
		if !slices.Equal(order, wantOrder) {
			t.Fatalf("preserved order = %v, want %v", order, wantOrder)
		}
	})

	t.Run("oversized_single_candidate_is_never_split", func(t *testing.T) {
		bigFiles := make([]string, 10)
		for i := range bigFiles {
			bigFiles[i] = fmt.Sprintf("pkg/big/file_%d.go", i)
		}
		plans := []BatchPlan{
			{Plan: gitcheck.Integration{Source: "small-before"}, Files: []string{"pkg/a/1.go"}},
			{Plan: gitcheck.Integration{Source: "huge-single"}, Files: bigFiles},
			{Plan: gitcheck.Integration{Source: "small-after"}, Files: []string{"pkg/b/1.go"}},
		}
		subs := PartitionSafeBatches(plans, cfg)
		if len(subs) != 3 {
			t.Fatalf("len(subs) = %d, want 3", len(subs))
		}
		if subs[0].Plans[0].Plan.Source != "small-before" || subs[0].ExceedsLimit {
			t.Fatalf("sub[0] = %+v", subs[0])
		}
		if len(subs[1].Plans) != 1 || subs[1].Plans[0].Plan.Source != "huge-single" || !subs[1].ExceedsLimit || len(subs[1].Plans[0].Files) != 10 {
			t.Fatalf("sub[1] = %+v", subs[1])
		}
		if subs[2].Plans[0].Plan.Source != "small-after" || subs[2].ExceedsLimit {
			t.Fatalf("sub[2] = %+v", subs[2])
		}
	})
}

func assertSequentialProven(t *testing.T, probe BisectProbe[string], seq [][]string, wantFlat []string) {
	t.Helper()
	var gotFlat []string
	for i, group := range seq {
		ok, err := probe(context.Background(), group)
		if err != nil || !ok {
			t.Fatalf("Sequential[%d] = %v failed re-probe: ok=%v err=%v", i, group, ok, err)
		}
		gotFlat = append(gotFlat, group...)
	}
	if !slices.Equal(gotFlat, wantFlat) {
		t.Fatalf("flattened Sequential = %v, want %v", gotFlat, wantFlat)
	}
}

func TestBisectBatchCombinedPassedVerification(t *testing.T) {
	t.Run("audit_three_candidates_cross_branch_conflict", func(t *testing.T) {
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
		res, err := BisectBatch(context.Background(), candidates, probe, BisectOptions{})
		if err != nil {
			t.Fatalf("BisectBatch failed: %v", err)
		}
		if res.Passed != nil {
			t.Fatalf("Passed = %v, want nil", res.Passed)
		}
		if !slices.Equal(res.Culprits, []string{"C"}) {
			t.Fatalf("Culprits = %v, want [C]", res.Culprits)
		}
		if !res.InteractionConflict {
			t.Fatalf("InteractionConflict = false, want true")
		}
		if len(res.Sequential) != 2 || !slices.Equal(res.Sequential[0], []string{"A"}) || !slices.Equal(res.Sequential[1], []string{"B"}) {
			t.Fatalf("Sequential = %v, want [[A] [B]]", res.Sequential)
		}
		assertSequentialProven(t, probe, res.Sequential, []string{"A", "B"})
	})

	t.Run("four_candidates_cross_branch_conflict", func(t *testing.T) {
		candidates := []string{"A", "B", "C", "D"}
		probe := func(_ context.Context, subset []string) (bool, error) {
			if slices.Contains(subset, "C") {
				return false, nil
			}
			if slices.Contains(subset, "A") && slices.Contains(subset, "D") {
				return false, nil
			}
			return true, nil
		}
		res, err := BisectBatch(context.Background(), candidates, probe, BisectOptions{})
		if err != nil {
			t.Fatalf("BisectBatch failed: %v", err)
		}
		if res.Passed != nil {
			t.Fatalf("Passed = %v, want nil", res.Passed)
		}
		if !slices.Equal(res.Culprits, []string{"C"}) {
			t.Fatalf("Culprits = %v, want [C]", res.Culprits)
		}
		if !res.InteractionConflict {
			t.Fatalf("InteractionConflict = false, want true")
		}
		assertSequentialProven(t, probe, res.Sequential, []string{"A", "B", "D"})
	})

	t.Run("four_candidates_combined_passed_verified", func(t *testing.T) {
		candidates := []string{"A", "B", "C", "D"}
		var verifiedCombined bool
		probe := func(_ context.Context, subset []string) (bool, error) {
			if slices.Equal(subset, []string{"A", "C", "D"}) {
				verifiedCombined = true
			}
			return !slices.Contains(subset, "B"), nil
		}
		res, err := BisectBatch(context.Background(), candidates, probe, BisectOptions{})
		if err != nil {
			t.Fatalf("BisectBatch failed: %v", err)
		}
		if !verifiedCombined {
			t.Fatalf("expected final verification probe on [A C D]")
		}
		if !slices.Equal(res.Passed, []string{"A", "C", "D"}) {
			t.Fatalf("Passed = %v, want [A C D]", res.Passed)
		}
		if !slices.Equal(res.Culprits, []string{"B"}) {
			t.Fatalf("Culprits = %v, want [B]", res.Culprits)
		}
		if res.InteractionConflict || len(res.Sequential) != 0 {
			t.Fatalf("unexpected conflict=%v sequential=%v", res.InteractionConflict, res.Sequential)
		}
	})
}
