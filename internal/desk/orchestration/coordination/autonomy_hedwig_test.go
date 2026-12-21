package coordination_test

import (
	"slices"
	"testing"
	"time"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/orchestration/coordination"
)

func makeDecisionRow(base time.Time, offsetSec, durSec int, verdict string) dbgen.ActivityListOperatorDecisionsRow {
	decided := base.Add(time.Duration(offsetSec) * time.Second)
	created := decided.Add(-time.Duration(durSec) * time.Second)
	return dbgen.ActivityListOperatorDecisionsRow{
		CreatedAt: created,
		DecidedAt: decided,
		Verdict:   verdict,
	}
}

func TestComputeHedwigLiveSummaryEmptyNeverDegraded(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	summary := coordination.ComputeHedwigLiveSummary(
		coordination.ControlLevelA2,
		nil,
		coordination.AutonomyCalibrationStats{DelegatedCount: 5, OverrideCount: 3, OverrideRate: 0.6},
		now,
	)
	if summary.DecisionCount != 0 || summary.ReturnCount != 0 {
		t.Fatalf("expected zero counts for empty history, got %+v", summary)
	}
	if summary.Degraded || len(summary.Reasons) != 0 {
		t.Fatalf("empty history must never report degraded, got %+v", summary)
	}
	if summary.AgreementRate != 0 || summary.FalsePositiveRate != 0 || summary.RubberStampRate != 0 {
		t.Fatalf("expected zero rates for empty history, got %+v", summary)
	}
	if summary.RubberStampRisk != coord.HedwigRubberStampLow {
		t.Fatalf("expected low rubber-stamp risk, got %q", summary.RubberStampRisk)
	}
	if summary.Direction != coord.HedwigDirectionHold || summary.SuggestedLevel != coordination.ControlLevelA2 {
		t.Fatalf("expected hold at a2, got direction=%q suggested=%q", summary.Direction, summary.SuggestedLevel)
	}
}

func TestComputeHedwigLiveSummaryHealthyAndPromote(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	base := now.Add(-2 * time.Hour)
	rows := make([]dbgen.ActivityListOperatorDecisionsRow, 0, 8)
	for i := range 8 {
		rows = append(rows, makeDecisionRow(base, i*180, 45, "approve"))
	}

	summary := coordination.ComputeHedwigLiveSummary(
		coordination.ControlLevelA1,
		rows,
		coordination.AutonomyCalibrationStats{},
		now,
	)
	if summary.DecisionCount != 8 || summary.ReturnCount != 0 {
		t.Fatalf("unexpected counts: %+v", summary)
	}
	if summary.AgreementRate != 1 || summary.FalsePositiveRate != 0 || summary.RubberStampRate != 0 {
		t.Fatalf("unexpected rates: %+v", summary)
	}
	if summary.Degraded || len(summary.Reasons) != 0 {
		t.Fatalf("expected healthy non-degraded summary, got %+v", summary)
	}
	if summary.Direction != coord.HedwigDirectionPromote || summary.SuggestedLevel != coordination.ControlLevelA2 {
		t.Fatalf("expected promote to a2 after 8 clean decisions, got %+v", summary)
	}
}

func TestComputeHedwigLiveSummaryDegradedRubberStampAndReturns(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	base := now.Add(-30 * time.Minute)

	// 5 rapid approvals (<15s) trigger high rubber-stamp risk + cooldown + degraded.
	fastRows := make([]dbgen.ActivityListOperatorDecisionsRow, 0, 5)
	for i := range 5 {
		fastRows = append(fastRows, makeDecisionRow(base, i*30, 5, "approve"))
	}
	fastSummary := coordination.ComputeHedwigLiveSummary(
		coordination.ControlLevelA3,
		fastRows,
		coordination.AutonomyCalibrationStats{},
		now,
	)
	if !fastSummary.Degraded || !fastSummary.CooldownRecommended {
		t.Fatalf("expected degraded + cooldown on fast streak, got %+v", fastSummary)
	}
	if fastSummary.RubberStampRate != 1 || fastSummary.RubberStampRisk != coord.HedwigRubberStampHigh {
		t.Fatalf("unexpected rubber-stamp metrics: %+v", fastSummary)
	}
	if !slices.Contains(fastSummary.Reasons, coordination.HedwigReasonCodeRubberStampHigh) ||
		!slices.Contains(fastSummary.Reasons, coordination.HedwigReasonCodeCooldownRecommended) {
		t.Fatalf("expected rubber_stamp_high and cooldown_recommended reasons, got %+v", fastSummary.Reasons)
	}

	// 2 returns out of 4 deliberate decisions (50% >= 35%) + high override rate trigger degraded demote.
	returnRows := []dbgen.ActivityListOperatorDecisionsRow{
		makeDecisionRow(base, 60, 40, "approve"),
		makeDecisionRow(base, 180, 40, "return"),
		makeDecisionRow(base, 300, 40, "approve"),
		makeDecisionRow(base, 420, 40, "changes_requested"),
	}
	retSummary := coordination.ComputeHedwigLiveSummary(
		coordination.ControlLevelA2,
		returnRows,
		coordination.AutonomyCalibrationStats{DelegatedCount: 4, OverrideCount: 2, OverrideRate: 0.5},
		now,
	)
	if !retSummary.Degraded {
		t.Fatalf("expected degraded summary on high return/override rates, got %+v", retSummary)
	}
	if retSummary.AgreementRate != 0.5 || retSummary.FalsePositiveRate != 0.5 {
		t.Fatalf("unexpected agreement/false-positive rates: %+v", retSummary)
	}
	if retSummary.Direction != coord.HedwigDirectionDemote || retSummary.SuggestedLevel != coordination.ControlLevelA1 {
		t.Fatalf("expected demote to a1, got %+v", retSummary)
	}
	if !slices.Contains(retSummary.Reasons, coord.HedwigReasonHighReturnRate) ||
		!slices.Contains(retSummary.Reasons, coordination.HedwigReasonCodeHighOverrideRate) {
		t.Fatalf("expected high_return_rate and high_override_rate reasons, got %+v", retSummary.Reasons)
	}
}

func TestAutonomyStatusEndpointIncludesHedwigSummary(t *testing.T) {
	f := newMergeFixture(t)
	st := getAutonomyStatus(t, f)
	if st.Hedwig == nil {
		t.Fatalf("expected non-nil hedwig summary in GET /api/coordinator/autonomy response: %+v", st)
	}
	if st.Hedwig.DecisionCount != 0 || st.Hedwig.Degraded {
		t.Fatalf("expected neutral non-degraded hedwig summary on fresh fixture, got %+v", st.Hedwig)
	}
	if st.Hedwig.RubberStampRisk != coord.HedwigRubberStampLow {
		t.Fatalf("expected low rubber_stamp_risk, got %+v", st.Hedwig)
	}
}
