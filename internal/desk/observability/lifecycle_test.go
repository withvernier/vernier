package observability

import (
	"testing"
	"time"

	"vernier/internal/desk/dbgen"
)

func TestLifecycleReturnsDeduplicateAuditFailures(t *testing.T) {
	codes := L4Codes{MissingCmd: "missing", DirtyEval: "dirty", CheckFailed: "failed"}
	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	before := since.Add(-time.Millisecond)
	tasks := []deskStateLifecycleTask{{Number: 7, History: []deskStateLifecycleEntry{
		{ID: 1, Key: "R1", When: &since, Decision: "return", Reason: "DIRTY"},
		{ID: 2, Key: "R1", When: &before, Decision: "return", Reason: "missing"},
		{ID: 3, Key: "R2", When: &since, Decision: "return", Reason: "review"},
	}}}
	returns, _, seen := codes.aggregateDeskLifecycleStats(tasks, nil, nil, since)
	logs := []dbgen.AutonomyAuditLog{
		{RequestID: 1, Status: "failed", Reason: "dirty", CreatedAt: since},
		{RequestID: 2, Status: "failed", Reason: "missing", CreatedAt: before},
		{RequestID: 4, Status: "failed", Reason: "failed", CreatedAt: since},
		{RequestID: 4, Status: "failed", Reason: "failed", CreatedAt: since},
		{RequestID: 5, Status: "failed", Reason: "review", CreatedAt: since},
		{RequestID: 6, Status: "approved", Reason: "dirty", CreatedAt: since},
	}
	codes.appendAutonomyL4Failures(&returns, logs, seen, since)
	if want := (ReturnCodeBreakdown{Total: 3, L4DirtyEval: 1, L4CheckFailed: 1, ReviewReturn: 1}); returns != want {
		t.Fatalf("returns %+v, want %+v", returns, want)
	}
}

func TestLifecycleMergeTimePrefersReviewedCommit(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	byCommit, byPart := indexDeskMergeTimestamps([]dbgen.CoordinatorJournalFactsMergesRow{
		{Number: 1, Part: "R1", ReviewedCommit: "new", ObservedAt: now.Add(time.Hour)},
		{Number: 1, Part: " R1 ", ReviewedCommit: " old ", ObservedAt: now},
		{Number: 2, Part: "R1", ReviewedCommit: "old", ObservedAt: now.Add(-time.Hour)},
	})
	if ts, ok := lookupMergeTimestamp(1, "R1", map[string]string{"repo": "old"}, byCommit, byPart); !ok || !ts.Equal(now) {
		t.Fatalf("explicit SHA: %s (%t)", ts, ok)
	}
	if ts, ok := lookupMergeTimestamp(1, "R1", nil, byCommit, byPart); !ok || !ts.Equal(now.Add(time.Hour)) {
		t.Fatalf("latest part merge: %s (%t)", ts, ok)
	}
	if got := computeStageLatencyStats([]int64{100, -1, 0, 10}); got != (StageLatencyStats{Samples: 3, P50MS: 10, P90MS: 82}) {
		t.Fatalf("latency percentiles: %+v", got)
	}
}

func TestLifecycleMissingMarkersAreNotFailures(t *testing.T) {
	if got := (L4Codes{}).Classify("review"); got != ReviewReturn {
		t.Fatalf("unconfigured codes classified review as %q", got)
	}
}
