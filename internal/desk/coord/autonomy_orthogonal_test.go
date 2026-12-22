package coord

import (
	"strings"
	"testing"
)

func TestCheckA4MergeTargetAndEvaluateByAxes(t *testing.T) {
	yes := true
	greenA4 := AutonomyGateInput{
		Stage: "A4", ItemKind: "merge", TaskID: "b4-target", PlanVersion: 1,
		Risk: RiskLow, Paths: []string{"docs/guide.md"}, DiffLOC: 20,
		EvaluatorPassed: &yes, TreeSHAMatched: &yes, TestGuardPassed: &yes,
		ReflexionPassed: &yes, ErosionPassed: &yes, MergeChecksPassed: &yes,
	}

	t.Run("shift_branch_blocks_base_branch_main", func(t *testing.T) {
		cfg := AutonomySettings{
			AutoStage:       AutoStageMerge,
			MaxAutoRisk:     AutoRiskStandard,
			MergeTargetMode: MergeTargetShiftBranch,
		}
		dec := EvaluateAutonomyGateByAxes(cfg, greenA4, "main", "main")
		if dec.Allowed {
			t.Fatalf("expected shift_branch to block A4 merge into main: %+v", dec)
		}
		if !strings.Contains(dec.Reason, MergeTargetShiftBranch) || !strings.Contains(dec.Reason, "main") {
			t.Fatalf("expected explicit shift_branch/main blocker in reason, got %q", dec.Reason)
		}
		if len(dec.Blockers) == 0 || len(dec.GateSnapshot.Blockers) == 0 {
			t.Fatalf("expected blocker recorded in decision and snapshot: %+v", dec)
		}
	})

	t.Run("shift_branch_allows_non_base_shift_branch", func(t *testing.T) {
		cfg := AutonomySettings{
			AutoStage:       AutoStageMerge,
			MaxAutoRisk:     AutoRiskStandard,
			MergeTargetMode: MergeTargetShiftBranch,
		}
		dec := EvaluateAutonomyGateByAxes(cfg, greenA4, "shift/2026-12-22", "main")
		if !dec.Allowed {
			t.Fatalf("expected shift_branch to allow merge into shift/2026-12-22: %+v", dec)
		}
	})

	t.Run("shift_branch_fails_closed_on_empty_target_or_base", func(t *testing.T) {
		if msg := CheckA4MergeTarget(MergeTargetShiftBranch, "", "main"); msg == "" {
			t.Fatalf("expected empty target branch to be blocked in shift_branch mode")
		}
		if msg := CheckA4MergeTarget(MergeTargetShiftBranch, "shift/1", ""); msg == "" {
			t.Fatalf("expected empty base branch to be blocked in shift_branch mode")
		}
		if msg := CheckA4MergeTarget("invalid_mode", "shift/1", "main"); msg == "" {
			t.Fatalf("expected invalid merge_target_mode to fail closed")
		}
	})

	t.Run("main_mode_allows_base_and_shift_branches", func(t *testing.T) {
		cfg := AutonomySettings{
			AutoStage:       AutoStageMerge,
			MaxAutoRisk:     AutoRiskStandard,
			MergeTargetMode: MergeTargetMain,
		}
		if dec := EvaluateAutonomyGateByAxes(cfg, greenA4, "main", "main"); !dec.Allowed {
			t.Fatalf("merge_target_mode=main must allow main: %+v", dec)
		}
		if dec := EvaluateAutonomyGateByAxes(cfg, greenA4, "shift/1", "main"); !dec.Allowed {
			t.Fatalf("merge_target_mode=main must allow shift branch: %+v", dec)
		}
	})

	t.Run("non_a4_stages_ignore_merge_target_mode_and_existing_blockers_preserved", func(t *testing.T) {
		cfg := AutonomySettings{
			AutoStage:       AutoStageMerge,
			MaxAutoRisk:     AutoRiskStandard,
			MergeTargetMode: MergeTargetShiftBranch,
		}
		a2In := greenA4
		a2In.Stage, a2In.ItemKind = "A2", "submit"
		if dec := EvaluateAutonomyGateByAxes(cfg, a2In, "main", "main"); !dec.Allowed {
			t.Fatalf("A2 submit must not be blocked by shift_branch merge_target_mode: %+v", dec)
		}

		dirtyA4 := greenA4
		dirtyA4.DirtyPaths = []string{"dirty.txt"}
		dec := EvaluateAutonomyGateByAxes(cfg, dirtyA4, "main", "main")
		if dec.Allowed || len(dec.Blockers) < 2 {
			t.Fatalf("expected both dirtyPaths and shift_branch blockers, got %+v", dec)
		}
		if !strings.Contains(dec.Reason, "dirty.txt") || !strings.Contains(dec.Reason, MergeTargetShiftBranch) {
			t.Fatalf("expected joined blocker reason, got %q", dec.Reason)
		}
	})
}
