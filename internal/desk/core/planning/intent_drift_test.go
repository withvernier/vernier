package planning

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"vernier/internal/desk/core/action"
	"vernier/internal/openspec"
)

func sampleDeskArchitecture() openspec.Architecture {
	return openspec.Architecture{
		Components: []openspec.Component{
			{
				ID:        "desk-transaction",
				Container: "server",
				Code:      []string{"internal/desk/transaction", "internal/desk/core"},
			},
			{
				ID:        "ui-desk",
				Container: "mailbox",
				Code:      []string{"web/src/features/desk"},
			},
		},
		Traces: []openspec.Trace{
			{
				Component: "desk-transaction",
				File:      "internal/desk/transaction/plan_preflight.go",
				Symbol:    "RunDeskPlanPreflight",
				Test:      "internal/desk/transaction/openspec_test.go#TestOpenSpecSubmission",
			},
			{
				Component: "desk-transaction",
				File:      "internal/desk/transaction/work_plan.go",
				Symbol:    "planWithWarnings",
				Test:      "internal/desk/transaction/writecheck_test.go#TestWriteCheckTwoWorktrees",
			},
		},
	}
}

func supportedCohortHistory() []IntentHistorySample {
	return []IntentHistorySample{
		{
			TaskID:                    "task-1",
			PlanRev:                   1,
			Part:                      "R1",
			PlanVerdict:               "approve",
			PlannedPaths:              []string{"internal/desk/transaction/plan_preflight.go", "internal/desk/core/planning/preflight.go"},
			RequiredCheckCount:        0,
			PrimaryRunCount:           1,
			ResultCount:               1,
			ResultReturns:             1,
			EvaluatorFailureCount:     2,
			CorroboratedFrictionCount: 1,
		},
		{
			TaskID:                    "task-1",
			PlanRev:                   2,
			Part:                      "R1",
			PreviousPlanRev:           1,
			PlanVerdict:               "approve",
			PlannedPaths:              []string{"internal/desk/transaction/plan_preflight.go", "internal/desk/core/planning/preflight.go", "internal/desk/transaction/work_plan.go", "internal/desk/transaction/work_apply.go"},
			AddedPaths:                []string{"internal/desk/transaction/work_plan.go", "internal/desk/transaction/work_apply.go"},
			RequiredCheckCount:        1,
			PrimaryRunCount:           1,
			ResultCount:               1,
			ResultApprovals:           1,
		},
		{
			TaskID:                    "task-2",
			PlanRev:                   2,
			Part:                      "R1",
			PreviousPlanRev:           1,
			PlanVerdict:               "return",
			PlannedPaths:              []string{"internal/desk/transaction/work.go", "internal/desk/transaction/work_plan.go", "internal/desk/core/planning/dependencies.go", "internal/desk/transaction/work_apply.go"},
			AddedPaths:                []string{"internal/desk/transaction/work_plan.go", "internal/desk/transaction/work_apply.go"},
			RequiredCheckCount:        0,
			PrimaryRunCount:           2,
			ResultCount:               2,
			ResultReturns:             1,
			ResultApprovals:           1,
			EvaluatorFailureCount:     1,
			CorroboratedFrictionCount: 1,
		},
		{
			TaskID:                    "task-3",
			PlanRev:                   2,
			Part:                      "R1",
			PreviousPlanRev:           1,
			PlanVerdict:               "approve",
			PlannedPaths:              []string{"internal/desk/transaction/decisions.go", "internal/desk/transaction/work_plan.go"},
			AddedPaths:                []string{"internal/desk/transaction/work_plan.go"},
			RequiredCheckCount:        0,
			PrimaryRunCount:           1,
			ResultCount:               1,
			ResultReturns:             1,
			EvaluatorFailureCount:     1,
			CorroboratedFrictionCount: 0,
		},
		{
			TaskID:             "task-4",
			PlanRev:            1,
			Part:               "R1",
			PlanVerdict:        "approve",
			PlannedPaths:       []string{"internal/desk/transaction/pair.go"},
			RequiredCheckCount: 2,
			PrimaryRunCount:    1,
			ResultCount:        1,
			ResultApprovals:    1,
		},
		// Unrelated component must not pollute desk-transaction cohort counts.
		{
			TaskID:                    "ui-task-1",
			PlanRev:                   2,
			Part:                      "R1",
			PreviousPlanRev:           1,
			PlanVerdict:               "return",
			PlannedPaths:              []string{"web/src/features/desk/sheet.tsx", "web/src/features/desk/toolbar.tsx"},
			AddedPaths:                []string{"web/src/features/desk/toolbar.tsx"},
			ResultReturns:             2,
			EvaluatorFailureCount:     3,
			CorroboratedFrictionCount: 2,
		},
	}
}

func TestEvaluateIntentDriftSupportedCohortProducesStableRankedWarnings(t *testing.T) {
	t.Parallel()

	arch := sampleDeskArchitecture()
	history := supportedCohortHistory()
	rows := []action.Criteria{
		{
			Text: "Update transaction preflight flow",
			Paths: []string{
				"internal/desk/transaction/plan_preflight.go",
				"internal/desk/transaction/intent_drift.go",
				"internal/desk/core/planning/preflight.go",
				"internal/desk/core/planning/intent_drift.go",
			},
		},
	}

	got := EvaluateIntentDrift(IntentDriftInput{
		Rows:            rows,
		History:         history,
		Architecture:    arch,
		ComponentChecks: map[string][]string{"desk-transaction": {"transaction-unit"}},
	})
	if len(got) != 3 {
		t.Fatalf("expected 3 advisories (risk, companion, check), got %d: %+v", len(got), got)
	}

	// Verify deterministic ranking order (highest score first).
	for i := 1; i < len(got); i++ {
		if got[i-1].Score < got[i].Score {
			t.Fatalf("advisories not ranked by score desc: %+v", got)
		}
	}

	byCode := make(map[string]IntentDriftAdvisory, len(got))
	for _, adv := range got {
		byCode[adv.Code] = adv
		if adv.Part != "R1" {
			t.Fatalf("unexpected part %q in %+v", adv.Part, adv)
		}
		if adv.SampleTasks != 4 {
			t.Fatalf("advisory %s SampleTasks = %d, want 4 (unrelated ui-desk task excluded)", adv.Code, adv.SampleTasks)
		}
		if !strings.Contains(adv.Message, "4") {
			t.Fatalf("advisory %s message missing sample count: %q", adv.Code, adv.Message)
		}
	}

	risk, ok := byCode[IntentDriftRiskCode]
	if !ok {
		t.Fatalf("missing %s advisory in %+v", IntentDriftRiskCode, got)
	}
	if risk.AffectedTasks != 3 || risk.RevisionTasks != 3 || risk.ResultReworkTasks != 3 || risk.FrictionTasks != 2 {
		t.Fatalf("unexpected risk counts: %+v", risk)
	}
	for _, factor := range []string{"c4_components", "result_rework", "scope_additions", "corroborated_friction", "check_coverage", "path_count"} {
		if !slices.Contains(risk.Factors, factor) {
			t.Fatalf("expected risk factor %q in %v", factor, risk.Factors)
		}
	}

	companion, ok := byCode[IntentDriftCompanionPathCode]
	if !ok {
		t.Fatalf("missing %s advisory in %+v", IntentDriftCompanionPathCode, got)
	}
	wantCompanions := []string{"internal/desk/transaction/work_plan.go", "internal/desk/transaction/work_apply.go"}
	if diff := cmp.Diff(wantCompanions, companion.Candidates); diff != "" {
		t.Fatalf("companion candidates (-want +got):\n%s", diff)
	}
	if companion.AffectedTasks != 3 || !strings.Contains(companion.Message, "3/4") {
		t.Fatalf("companion sample count mismatch: %+v", companion)
	}

	checkGap, ok := byCode[IntentDriftCheckGapCode]
	if !ok {
		t.Fatalf("missing %s advisory in %+v", IntentDriftCheckGapCode, got)
	}
	if checkGap.EvalFailureTasks != 3 || checkGap.EvalFailureTotal != 4 {
		t.Fatalf("unexpected check failure counts: %+v", checkGap)
	}
	for _, want := range []string{
		"internal/desk/transaction/openspec_test.go",
		"internal/desk/transaction/writecheck_test.go",
		"transaction-unit",
	} {
		if !slices.Contains(checkGap.Candidates, want) {
			t.Fatalf("expected check candidate %q in %v", want, checkGap.Candidates)
		}
	}

	// Shuffled and duplicated history must produce byte-identical output.
	shuffled := slices.Clone(history)
	slices.Reverse(shuffled)
	shuffled = append(shuffled, history[0], history[2])
	gotShuffled := EvaluateIntentDrift(IntentDriftInput{
		Rows:            rows,
		History:         shuffled,
		Architecture:    arch,
		ComponentChecks: map[string][]string{"desk-transaction": {"transaction-unit"}},
	})
	if diff := cmp.Diff(got, gotShuffled); diff != "" {
		t.Fatalf("shuffled history changed advisories (-want +got):\n%s", diff)
	}
}

func TestEvaluateIntentDriftSparseDataAndHealthyCohortEmitNoWarnings(t *testing.T) {
	t.Parallel()

	arch := sampleDeskArchitecture()
	rows := []action.Criteria{{
		Text:  "Update transaction preflight",
		Paths: []string{"internal/desk/transaction/plan_preflight.go"},
	}}

	// Two distinct tasks with many revisions still remain below DefaultMinIntentCohortTasks (3).
	sparse := []IntentHistorySample{
		{TaskID: "t1", PlanRev: 1, Part: "R1", PlannedPaths: []string{"internal/desk/transaction/a.go"}, ResultReturns: 1, EvaluatorFailureCount: 2, CorroboratedFrictionCount: 1},
		{TaskID: "t1", PlanRev: 2, Part: "R1", PreviousPlanRev: 1, PlannedPaths: []string{"internal/desk/transaction/a.go", "internal/desk/transaction/b.go"}, AddedPaths: []string{"internal/desk/transaction/b.go"}, ResultReturns: 1},
		{TaskID: "t1", PlanRev: 3, Part: "R1", PreviousPlanRev: 2, PlannedPaths: []string{"internal/desk/transaction/a.go", "internal/desk/transaction/b.go"}, AddedPaths: []string{"internal/desk/transaction/b.go"}},
		{TaskID: "t2", PlanRev: 2, Part: "R1", PreviousPlanRev: 1, PlannedPaths: []string{"internal/desk/transaction/c.go", "internal/desk/transaction/b.go"}, AddedPaths: []string{"internal/desk/transaction/b.go"}, ResultReturns: 2, EvaluatorFailureCount: 2, CorroboratedFrictionCount: 2},
	}
	if got := EvaluateIntentDrift(IntentDriftInput{Rows: rows, History: sparse, Architecture: arch}); len(got) != 0 {
		t.Fatalf("sparse history emitted warnings: %+v", got)
	}

	// Four distinct healthy tasks with zero revisions/rework/failures produce no advisories.
	healthy := []IntentHistorySample{
		{TaskID: "h1", PlanRev: 1, Part: "R1", PlanVerdict: "approve", PlannedPaths: []string{"internal/desk/transaction/a.go"}, RequiredCheckCount: 1, ResultCount: 1, ResultApprovals: 1},
		{TaskID: "h2", PlanRev: 1, Part: "R1", PlanVerdict: "approve", PlannedPaths: []string{"internal/desk/transaction/b.go"}, RequiredCheckCount: 1, ResultCount: 1, ResultApprovals: 1},
		{TaskID: "h3", PlanRev: 1, Part: "R1", PlanVerdict: "approve", PlannedPaths: []string{"internal/desk/transaction/c.go"}, RequiredCheckCount: 1, ResultCount: 1, ResultApprovals: 1},
		{TaskID: "h4", PlanRev: 1, Part: "R1", PlanVerdict: "approve", PlannedPaths: []string{"internal/desk/transaction/d.go"}, RequiredCheckCount: 1, ResultCount: 1, ResultApprovals: 1},
	}
	if got := EvaluateIntentDrift(IntentDriftInput{Rows: rows, History: healthy, Architecture: arch}); len(got) != 0 {
		t.Fatalf("healthy cohort emitted warnings: %+v", got)
	}
}

func TestEvaluateIntentDriftDeduplicatesCoveredPathsCouplingAndChecks(t *testing.T) {
	t.Parallel()

	arch := sampleDeskArchitecture()
	history := supportedCohortHistory()

	// 1. Companion paths covered by planned paths or existing missing_coupled_paths (including glob/dir).
	rows := []action.Criteria{{
		Text: "Update transaction preflight with covered paths and checks",
		Paths: []string{
			"internal/desk/transaction/plan_preflight.go",
			"internal/desk/transaction/work_plan.go",
		},
		RequiredChecks: []string{
			"go test -race ./internal/desk/transaction/...",
			"transaction-unit",
		},
	}}
	existing := []openspec.PlanPreflightWarning{{
		Code:       "missing_coupled_paths",
		Part:       "R1",
		Path:       "internal/desk/transaction/plan_preflight.go",
		Candidates: []string{"internal/desk/transaction/work_*.go"},
	}}

	got := EvaluateIntentDrift(IntentDriftInput{
		Rows:             rows,
		History:          history,
		Architecture:     arch,
		ExistingWarnings: existing,
		ComponentChecks:  map[string][]string{"desk-transaction": {"transaction-unit"}},
	})
	for _, adv := range got {
		if adv.Code == IntentDriftCompanionPathCode {
			t.Fatalf("already covered companion paths emitted warning: %+v", adv)
		}
		if adv.Code == IntentDriftCheckGapCode {
			t.Fatalf("already covered checks emitted warning: %+v", adv)
		}
	}

	// 2. Directory prefix in planned paths covers all companion paths inside it.
	dirRows := []action.Criteria{{
		Text:           "Update transaction directory",
		Paths:          []string{"internal/desk/transaction/"},
		RequiredChecks: []string{"openspec_test.go", "writecheck_test.go"},
	}}
	gotDir := EvaluateIntentDrift(IntentDriftInput{
		Rows:         dirRows,
		History:      history,
		Architecture: arch,
	})
	for _, adv := range gotDir {
		if adv.Code == IntentDriftCompanionPathCode || adv.Code == IntentDriftCheckGapCode {
			t.Fatalf("directory scope or check basename did not suppress advisory: %+v", adv)
		}
	}

	// 3. Without architecture traces, declaring any -check suppresses generic check gap.
	noArchRows := []action.Criteria{{
		Text:           "Update transaction with check",
		Paths:          []string{"internal/desk/transaction/plan_preflight.go"},
		RequiredChecks: []string{"verify preflight"},
	}}
	gotNoArch := EvaluateIntentDrift(IntentDriftInput{
		Rows:    noArchRows,
		History: history,
	})
	for _, adv := range gotNoArch {
		if adv.Code == IntentDriftCheckGapCode {
			t.Fatalf("declared check without traces should suppress check gap: %+v", adv)
		}
	}
}

func TestIntentDriftAdvisoriesAreInformationalAndNeutralToBlockingCount(t *testing.T) {
	t.Parallel()

	for _, code := range []string{
		IntentDriftCompanionPathCode,
		IntentDriftCheckGapCode,
		IntentDriftRiskCode,
	} {
		if !IsInformationalWarning(code) {
			t.Fatalf("IsInformationalWarning(%q) = false, want true", code)
		}
	}

	advisories := EvaluateIntentDrift(IntentDriftInput{
		Rows:         []action.Criteria{{Text: "Update preflight", Paths: []string{"internal/desk/transaction/plan_preflight.go"}}},
		History:      supportedCohortHistory(),
		Architecture: sampleDeskArchitecture(),
	})
	warnings := IntentDriftPreflightWarnings(advisories)
	if len(warnings) == 0 {
		t.Fatal("expected non-empty preflight warnings for supported cohort")
	}
	if got := CountBlockingWarnings(warnings); got != 0 {
		t.Fatalf("CountBlockingWarnings(intent drift advisories) = %d, want 0", got)
	}
	mixed := append(slices.Clone(warnings), openspec.PlanPreflightWarning{
		Code: "ghost_path_typo",
		Part: "R1",
		Path: "missing.go",
	})
	if got := CountBlockingWarnings(mixed); got != 1 {
		t.Fatalf("CountBlockingWarnings(mixed) = %d, want 1", got)
	}
}
