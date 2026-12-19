package observability

import (
	"testing"
	"time"
)

func TestComplianceMetricsPureCalculation(t *testing.T) {
	now := time.Now().UTC()
	since := now.Add(-24 * time.Hour)

	t.Run("empty_inputs", func(t *testing.T) {
		got := ComputeComplianceMetrics(nil, nil, nil, since)
		want := ComplianceMetrics{}
		if got != want {
			t.Fatalf("empty ComputeComplianceMetrics = %+v, want %+v", got, want)
		}
	})

	t.Run("repeated_starts_dedup_and_window", func(t *testing.T) {
		runs := []ComplianceRunFact{
			// VRN-10 R1: two distinct runs inside window -> counts as 1 repeated part.
			{TaskKey: "VRN-10", PartKey: "R1", RunID: 101, StartedAt: now.Add(-3 * time.Hour)},
			{TaskKey: "vrn-10", PartKey: "r1", RunID: 102, StartedAt: now.Add(-2 * time.Hour)},
			// Duplicate of RunID 102 from another table -> must NOT create extra count.
			{TaskKey: "VRN-10", PartKey: "R1", RunID: 102, StartedAt: now.Add(-2 * time.Hour)},
			// VRN-10 R2: single run repeated twice with same RunID -> NOT a repeated start.
			{TaskKey: "VRN-10", PartKey: "R2", RunID: 201, StartedAt: now.Add(-1 * time.Hour)},
			{TaskKey: "VRN-10", PartKey: "R2", RunID: 201, StartedAt: now.Add(-1 * time.Hour)},
			// VRN-11 R1: one old run before window + one inside window -> only 1 in window.
			{TaskKey: "VRN-11", PartKey: "R1", RunID: 301, StartedAt: now.Add(-48 * time.Hour)},
			{TaskKey: "VRN-11", PartKey: "R1", RunID: 302, StartedAt: now.Add(-1 * time.Hour)},
			// VRN-12 R1: three distinct runs -> still counts as 1 repeated part.
			{TaskKey: "VRN-12", PartKey: "R1", RunID: 401, StartedAt: now.Add(-5 * time.Hour)},
			{TaskKey: "VRN-12", PartKey: "R1", RunID: 402, StartedAt: now.Add(-4 * time.Hour)},
			{TaskKey: "VRN-12", PartKey: "R1", RunID: 403, StartedAt: now.Add(-3 * time.Hour)},
		}

		got := ComputeComplianceMetrics(runs, nil, nil, since)
		if got.RepeatedStartParts != 2 {
			t.Fatalf("RepeatedStartParts = %d, want 2", got.RepeatedStartParts)
		}

		// With zero since (all-time), VRN-11 R1 also becomes repeated -> 3.
		allTime := ComputeComplianceMetrics(runs, nil, nil, time.Time{})
		if allTime.RepeatedStartParts != 3 {
			t.Fatalf("all-time RepeatedStartParts = %d, want 3", allTime.RepeatedStartParts)
		}
	})

	t.Run("return_friction_coverage_and_none_exclusion", func(t *testing.T) {
		returns := []ComplianceReturnFact{
			// Covered by exact RunID match.
			{TaskKey: "VRN-20", PartKey: "R1", RunID: 501, RequestID: 1, ReturnedAt: now.Add(-2 * time.Hour)},
			// Duplicate RequestID -> must be deduplicated.
			{TaskKey: "VRN-20", PartKey: "R1", RunID: 501, RequestID: 1, ReturnedAt: now.Add(-2 * time.Hour)},
			// Covered by (TaskKey, PartKey) match without RunID.
			{TaskKey: "VRN-21", PartKey: "R2", RequestID: 2, ReturnedAt: now.Add(-1 * time.Hour)},
			// Covered by task-level friction (empty PartKey).
			{TaskKey: "VRN-22", PartKey: "R1", RequestID: 3, ReturnedAt: now.Add(-30 * time.Minute)},
			// Uncovered: only category="none" exists for this part.
			{TaskKey: "VRN-23", PartKey: "R1", RunID: 504, RequestID: 4, ReturnedAt: now.Add(-20 * time.Minute)},
			// Uncovered: friction exists only for a different part R2 of VRN-24.
			{TaskKey: "VRN-24", PartKey: "R1", RunID: 505, RequestID: 5, ReturnedAt: now.Add(-10 * time.Minute)},
			// Outside window -> ignored.
			{TaskKey: "VRN-25", PartKey: "R1", RequestID: 6, ReturnedAt: now.Add(-72 * time.Hour)},
		}
		frictions := []ComplianceFrictionFact{
			{TaskKey: "VRN-20", PartKey: "R1", RunID: 501, Category: "slow_tests", CreatedAt: now.Add(-2 * time.Hour)},
			{TaskKey: "VRN-21", PartKey: "R2", Category: "cli_ergonomics", CreatedAt: now.Add(-50 * time.Minute)},
			{TaskKey: "VRN-22", PartKey: "", Category: "skill_unclear", CreatedAt: now.Add(-25 * time.Minute)},
			{TaskKey: "VRN-23", PartKey: "R1", RunID: 504, Category: "none", CreatedAt: now.Add(-15 * time.Minute)},
			{TaskKey: "VRN-24", PartKey: "R2", Category: "path_conflict", CreatedAt: now.Add(-5 * time.Minute)},
		}

		got := ComputeComplianceMetrics(nil, returns, frictions, since)
		if got.TotalReturns != 5 || got.ReturnsWithFriction != 3 || got.FrictionCoverageRatio != 0.6 {
			t.Fatalf("return coverage = %+v, want total=5 covered=3 ratio=0.6", got)
		}
	})
}
