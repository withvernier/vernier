package coordination_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/transaction"
)

func TestAggregateStackGateInputsFailClosed(t *testing.T) {
	yes, no := true, false

	t.Run("empty_inputs_fail_closed", func(t *testing.T) {
		agg, ok := coordination.AggregateStackGateInputs(nil, coordination.AutonomyGateInput{})
		if ok || agg.Risk != reviewpolicy.RiskHigh {
			t.Fatalf("expected fail-closed empty aggregation, got ok=%v risk=%q", ok, agg.Risk)
		}
		if agg.EvaluatorPassed == nil || *agg.EvaluatorPassed || agg.TestGuardPassed == nil || *agg.TestGuardPassed {
			t.Fatalf("expected all A0 gates false on empty aggregation: %+v", agg)
		}
	})

	t.Run("aggregates_max_risk_union_paths_sum_loc_or_flags_and_a0_gates", func(t *testing.T) {
		inA := coordination.AutonomyGateInput{
			TaskID: "t-a", TaskKey: "VRN-1", PartKey: "R1", PlanVersion: 1, RequestID: 10,
			Risk: reviewpolicy.RiskLow, Paths: []string{"docs/a.md"}, DiffLOC: 120,
			EvaluatorPassed: &yes, TreeSHAMatched: &yes, TestGuardPassed: &yes, ReflexionPassed: &yes, ErosionPassed: &yes,
		}
		inB := coordination.AutonomyGateInput{
			TaskID: "t-b", TaskKey: "VRN-2", PartKey: "R1", PlanVersion: 1, RequestID: 20,
			Risk: reviewpolicy.RiskHigh, Paths: []string{"internal/security/b.go"}, DiffLOC: 260,
			Tainted: true, HasOpenA1: true, SourceUntrusted: true, PreflightWarnings: 2,
			EvaluatorPassed: &yes, TreeSHAMatched: &yes, TestGuardPassed: &no, ReflexionPassed: &yes, ErosionPassed: nil,
		}
		agg, ok := coordination.AggregateStackGateInputs([]coordination.AutonomyGateInput{inA, inB}, inB)
		if !ok {
			t.Fatalf("expected ok=true for non-empty stack")
		}
		if agg.Stage != "A4" || agg.ItemKind != "merge" || agg.Risk != reviewpolicy.RiskHigh {
			t.Fatalf("unexpected stage/risk: %+v", agg)
		}
		if agg.DiffLOC != 380 {
			t.Fatalf("DiffLOC=%d want 380", agg.DiffLOC)
		}
		if !slices.Contains(agg.Paths, "docs/a.md") || !slices.Contains(agg.Paths, "internal/security/b.go") {
			t.Fatalf("expected union of Paths, got %v", agg.Paths)
		}
		if !agg.Tainted || !agg.HasOpenA1 || !agg.HasOpenL1 || !agg.SourceUntrusted || agg.PreflightWarnings != 2 {
			t.Fatalf("expected OR flags and summed warnings: %+v", agg)
		}
		if agg.EvaluatorPassed == nil || !*agg.EvaluatorPassed || agg.TreeSHAMatched == nil || !*agg.TreeSHAMatched {
			t.Fatalf("expected EvaluatorPassed & TreeSHAMatched true: %+v", agg)
		}
		if agg.TestGuardPassed == nil || *agg.TestGuardPassed {
			t.Fatalf("expected TestGuardPassed false via AND: %+v", agg)
		}
		if agg.ErosionPassed == nil || *agg.ErosionPassed {
			t.Fatalf("expected nil ErosionPassed to fail closed as false: %+v", agg)
		}
	})

	t.Run("unknown_risk_tier_escalates_to_high", func(t *testing.T) {
		inA := coordination.AutonomyGateInput{
			TaskID: "t-a", Risk: reviewpolicy.RiskLow,
			EvaluatorPassed: &yes, TreeSHAMatched: &yes, TestGuardPassed: &yes, ReflexionPassed: &yes, ErosionPassed: &yes,
		}
		inUnk := inA
		inUnk.Risk = ""
		agg, ok := coordination.AggregateStackGateInputs([]coordination.AutonomyGateInput{inA, inUnk}, inA)
		if !ok || agg.Risk != reviewpolicy.RiskHigh {
			t.Fatalf("unknown risk must fail closed to RiskHigh, got ok=%v risk=%q", ok, agg.Risk)
		}
	})
}

func TestA4StackedCommitsAggregateGateAndVetoDriftRebuildsGate(t *testing.T) {
	t.Run("stacked_perimeter_commit_blocks_a4_even_when_first_candidate_is_green", func(t *testing.T) {
		f := newMergeFixture(t)
		ctx := t.Context()
		q := dbgen.New(f.app.db)
		repo := f.app.repos[f.app.project]
		if err := q.CoordinatorEnsureSettings(ctx); err != nil {
			t.Fatal(err)
		}
		// Keep chief_enabled=true during setup so auto-accept does not trigger A4 prematurely.
		if _, err := q.CoordinatorChiefUpdateSettings(ctx, dbgen.CoordinatorChiefUpdateSettingsParams{
			ChiefEnabled: true, ChiefProfile: "claude", IntakeProfile: "claude",
			CoalesceWindowMs: 3000, MaxTurnsPerSession: 20, InterventionBudgetPct: 15,
		}); err != nil {
			t.Fatal(err)
		}
		putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
			AutoStage: strPtr(coord.AutoStageMerge), MaxAutoRisk: strPtr(coord.AutoRiskStandard),
			AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(0),
		})
		mainBefore := f.git("rev-parse", "main")

		// Commit A: low-risk docs change.
		tidA := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Stack A docs"}, 200)
		f.read(t)
		planA := postActionRes(t, f, Command{Action: "plan", Task: tidA, Rows: []Criteria{{Text: "Docs A", Paths: []string{"docs/stack-a.md"}, RequiredChecks: []string{"unit"}}}})
		postActionRes(t, f, Command{Action: "approve", ID: planA.Request, Body: "ok"})
		reqA, shaA := submitGreenPartCoord(t, f, tidA, "feat/stack-b1", "main", "docs/stack-a.md", "# A\n")
		postActionRes(t, f, Command{Action: "approve", ID: reqA, Body: "ok"})

		// Commit B stacked on A: touches protected perimeter internal/security/stack_b.go.
		tidB := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Stack B perimeter"}, 200)
		f.read(t)
		planB := postActionRes(t, f, Command{Action: "plan", Task: tidB, Rows: []Criteria{{Text: "Security B", Paths: []string{"internal/security/stack_b.go"}, RequiredChecks: []string{"unit"}}}})
		postActionRes(t, f, Command{Action: "approve", ID: planB.Request, Body: "ok"})
		reqB, _ := submitGreenPartCoord(t, f, tidB, "feat/stack-b1", shaA, "internal/security/stack_b.go", "package security\n")
		postActionRes(t, f, Command{Action: "approve", ID: reqB, Body: "ok"})

		yes := true
		f.app.coordination().AutonomyEngine().SchedulePostCommitA4(transaction.AutoCandidate{
			TaskID: tidA, PartKey: "R1", PlanVersion: 1, RequestID: reqA, CommitSHA: shaA,
			GateInput: coord.AutonomyGateInput{
				Stage: "A2", ItemKind: "submit", TaskID: tidA, PlanVersion: 1, RequestID: reqA,
				Risk: reviewpolicy.RiskLow, Paths: []string{"docs/stack-a.md"}, DiffLOC: 5,
				EvaluatorPassed: &yes, TreeSHAMatched: &yes, TestGuardPassed: &yes, ReflexionPassed: &yes, ErosionPassed: &yes,
			},
		})

		blocked := false
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(30 * time.Millisecond) {
			for _, entry := range getAutonomyStatus(t, f).AuditLog {
				if entry.Stage == "A4" && entry.Action == "escalated" && strings.Contains(entry.Reason, "защищённый периметр") {
					blocked = true
					break
				}
			}
			if blocked {
				break
			}
		}
		if !blocked {
			t.Fatalf("expected stacked A4 merge to be escalated due to commit B touching protected perimeter")
		}
		if head := f.git("rev-parse", "main"); head != mainBefore {
			t.Fatalf("unsafe stacked commit B must NOT be merged into main: got %s want %s", head, mainBefore)
		}
	})

	t.Run("veto_drift_reschedule_rebuilds_gate_and_blocks_unsafe_stacked_commit", func(t *testing.T) {
		f := newMergeFixture(t)
		repo := f.app.repos[f.app.project]
		putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
			AutoStage: strPtr(coord.AutoStageMerge), MaxAutoRisk: strPtr(coord.AutoRiskStandard),
			AuditSamplePct: intPtr(0), MergeVetoSeconds: intPtr(1),
		})
		mainBefore := f.git("rev-parse", "main")

		// Task A is low-risk and enters veto_pending.
		reqA, shaA := setupA4DriftTask(t, f, "Drift A safe", "feat/drift-sec", "main", "docs/drift-ok.md", "# ok\n")
		firstID := waitForPendingVetoID(t, f, reqA)

		// During veto window, stack Task B touching protected perimeter and approve it manually.
		tidB := f.post(t, Command{Action: "create", Repo: repo.Key, Title: "Drift B perimeter"}, 200)
		f.read(t)
		planB := postActionRes(t, f, Command{Action: "plan", Task: tidB, Rows: []Criteria{{Text: "Security edit", Paths: []string{"internal/security/drift_bad.go"}, RequiredChecks: []string{"unit"}}}})
		postActionRes(t, f, Command{Action: "approve", ID: planB.Request, Body: "ok"})
		reqB, _ := submitGreenPartCoord(t, f, tidB, "feat/drift-sec", shaA, "internal/security/drift_bad.go", "package security\n")
		postActionRes(t, f, Command{Action: "approve", ID: reqB, Body: "ok"})

		if !waitForDriftedVeto(t, f, firstID) {
			t.Fatalf("expected original veto_pending #%d to be cancelled on commit drift", firstID)
		}

		// Rescheduled queueA4AutoMerge must rebuild aggregated GateInput and escalate B's protected perimeter.
		escalated := false
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(30 * time.Millisecond) {
			for _, entry := range getAutonomyStatus(t, f).AuditLog {
				if entry.Stage == "A4" && entry.Action == "escalated" && strings.Contains(entry.Reason, "защищённый периметр") {
					escalated = true
					break
				}
			}
			if escalated {
				break
			}
		}
		if !escalated {
			t.Fatalf("expected rescheduled A4 after drift to escalate on commit B's protected perimeter")
		}
		if head := f.git("rev-parse", "main"); head != mainBefore {
			t.Fatalf("drifted unsafe commit B must NOT be merged into main: got %s want %s", head, mainBefore)
		}
	})
}

func TestA4MergeTargetModeShiftBranchBlocksMainAndAllowsShiftBranch(t *testing.T) {
	t.Run("shift_branch_blocks_a4_merge_into_main", func(t *testing.T) {
		f := newMergeFixture(t)
		putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
			AutoStage: strPtr(coord.AutoStageMerge), MaxAutoRisk: strPtr(coord.AutoRiskStandard),
			MergeTargetMode: strPtr(coord.MergeTargetShiftBranch),
			AuditSamplePct:  intPtr(0), MergeVetoSeconds: intPtr(0),
		})
		mainBefore := f.git("rev-parse", "main")
		reqID, _ := setupA4DriftTask(t, f, "B4 block main", "feat/b4-main", "main", "docs/b4-main.md", "# main\n")

		blocked := false
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(30 * time.Millisecond) {
			for _, entry := range getAutonomyStatus(t, f).AuditLog {
				if entry.Stage == "A4" && entry.RequestID == reqID && entry.Action == "escalated" && strings.Contains(entry.Reason, coord.MergeTargetShiftBranch) {
					blocked = true
					break
				}
			}
			if blocked {
				break
			}
		}
		if !blocked {
			t.Fatalf("expected A4 auto-merge into main to be escalated under merge_target_mode=shift_branch")
		}
		if head := f.git("rev-parse", "main"); head != mainBefore {
			t.Fatalf("main must NOT be merged under shift_branch mode: got %s want %s", head, mainBefore)
		}
	})

	t.Run("shift_branch_allows_a4_merge_into_active_shift_branch", func(t *testing.T) {
		f := newMergeFixture(t)
		ctx := t.Context()
		repo := f.app.repos[f.app.project]
		const shiftBranch = "shift/vrn-922-b4"
		f.git("branch", shiftBranch, "main")
		mustExec(t, ctx, f.app.db,
			`INSERT INTO desk_project (repo, base_branch, active_branch)
			 VALUES ($1, 'main', $2)
			 ON CONFLICT (repo) DO UPDATE SET base_branch = 'main', active_branch = $2`,
			repo.Key, shiftBranch,
		)
		f.app.base().SetBranchMirror("main", shiftBranch)
		putAutonomySettings(t, f, coordination.CoordinatorAutonomyUpdateRequest{
			AutoStage: strPtr(coord.AutoStageMerge), MaxAutoRisk: strPtr(coord.AutoRiskStandard),
			MergeTargetMode: strPtr(coord.MergeTargetShiftBranch),
			AuditSamplePct:  intPtr(0), MergeVetoSeconds: intPtr(0),
		})

		mainBefore := f.git("rev-parse", "main")
		reqID, sha := setupA4DriftTask(t, f, "B4 allow shift", "feat/b4-shift", shiftBranch, "docs/b4-shift.md", "# shift\n")

		merged := false
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(30 * time.Millisecond) {
			for _, m := range getAutonomyStatus(t, f).RecentMerges {
				if m.RequestID == reqID && m.Status == "merged" && m.TargetBranch == shiftBranch {
					merged = true
					break
				}
			}
			if merged {
				break
			}
		}
		if !merged {
			t.Fatalf("expected A4 auto-merge into shift branch %q to succeed under merge_target_mode=shift_branch", shiftBranch)
		}
		if shiftHead := f.git("rev-parse", shiftBranch); shiftHead != sha {
			t.Fatalf("shift branch HEAD=%s want %s", shiftHead, sha)
		}
		if mainHead := f.git("rev-parse", "main"); mainHead != mainBefore {
			t.Fatalf("main must remain untouched when merging to shift branch: got %s want %s", mainHead, mainBefore)
		}
	})
}
