package observability

import (
	"slices"
	"strings"
	"testing"
	"time"

	"vernier/internal/desk/dbgen/metricsdb"
)

func TestFrictionScopePrecedence(t *testing.T) {
	now := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	rows := []metricsdb.HarnessEvent{
		{ID: 1, RunID: 12, Kind: "cli_retry"},
		{ID: 2, RunID: 13, Kind: "cli_error", TaskKey: "VRN-1", PartKey: "R1"},
		{ID: 3, TaskKey: "vrn-1", PartKey: " r1 ", Kind: "cli_error"},
		{ID: 4, TaskKey: "VRN-1", PartKey: "R2", Kind: "cli_retry"},
		{ID: 5, TaskKey: "VRN-1", Kind: "cli_error"},
		{ID: 6, ProjectKey: "local", OccurredAt: now.Add(-time.Hour), Kind: "cli_retry"},
		{ID: 7, ProjectKey: "local", OccurredAt: now.Add(-time.Hour + time.Second), Kind: "cli_retry"},
		{ID: 8, ProjectKey: "other", OccurredAt: now, Kind: "cli_error"},
	}
	for _, tc := range []struct {
		name   string
		report FrictionReport
		ids    []int64
	}{
		{"run with unassigned task events", FrictionReport{ProjectKey: "local", TaskKey: "VRN-1", PartKey: "R1", RunID: 12}, []int64{1, 3, 5}},
		{"task part", FrictionReport{ProjectKey: "local", TaskKey: "VRN-1", PartKey: "R1"}, []int64{2, 3, 5}},
		{"whole task", FrictionReport{TaskKey: "VRN-1"}, []int64{2, 3, 4, 5}},
		{"project within last hour", FrictionReport{ProjectKey: "local"}, []int64{7}},
		{"no matching run", FrictionReport{ProjectKey: "local", RunID: 99}, nil},
		{"unscoped", FrictionReport{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.report.Category = "cli_ergonomics"
			got := CorroborateFriction(tc.report, rows, now)
			status := "corroborated"
			if len(tc.ids) == 0 {
				status = "uncorroborated"
			}
			if got.Status != status || !slices.Equal(got.EventIDs, tc.ids) || got.Note == "" {
				t.Fatalf("want %s with events %v, got %+v", status, tc.ids, got)
			}
		})
	}
}

func TestFrictionTestsDurationAndErrors(t *testing.T) {
	req := FrictionReport{Category: "slow_tests", RunID: 42}
	for _, tc := range []struct {
		ms         int64
		firstError bool
		status     string
	}{
		{0, false, "uncorroborated"},
		{1999, false, "contradicted"},
		{2000, false, "uncorroborated"},
		{4999, false, "uncorroborated"},
		{5000, false, "corroborated"},
		{1, true, "corroborated"},
	} {
		ev := metricsdb.HarnessEvent{ID: 5, RunID: 42, Kind: "eval_run", DurationMs: tc.ms, IsFirstError: tc.firstError}
		got := CorroborateFriction(req, []metricsdb.HarnessEvent{ev}, time.Time{})
		var ids []int64
		if tc.status != "uncorroborated" {
			ids = []int64{5}
		}
		if got.Status != tc.status || !slices.Equal(got.EventIDs, ids) {
			t.Errorf("duration %dms first_error=%v: want %s, got %+v", tc.ms, tc.firstError, tc.status, got)
		}
	}
}

func TestFrictionEvidenceLimitsAndCommandHint(t *testing.T) {
	rows := make([]metricsdb.HarnessEvent, 12)
	for i := range rows {
		rows[i] = metricsdb.HarnessEvent{ID: int64(12 - i), RunID: 1, Kind: "eval_run", Target: "go test"}
	}
	req := FrictionReport{Category: "none", RunID: 1}
	clean := CorroborateFriction(req, rows, time.Time{})
	if clean.Status != "corroborated" || !slices.Equal(clean.EventIDs, []int64{12, 11, 10, 9, 8}) {
		t.Fatalf("clean event evidence: %+v", clean)
	}
	for i := range rows {
		rows[i].IsFirstError = true
	}
	wantIDs := []int64{12, 11, 10, 9, 8, 7, 6, 5, 4, 3}
	contradicted := CorroborateFriction(req, rows, time.Time{})
	if contradicted.Status != "contradicted" || !slices.Equal(contradicted.EventIDs, wantIDs) || !strings.Contains(contradicted.Note, "12") {
		t.Fatalf("contradicting events: %+v", contradicted)
	}
	req.Category = "path_conflict"
	req.CommandHint = "GO TEST ./..."
	matched := CorroborateFriction(req, rows, time.Time{})
	if matched.Status != "corroborated" || !slices.Equal(matched.EventIDs, wantIDs) || !strings.Contains(matched.Note, "12") {
		t.Fatalf("matching error target: %+v", matched)
	}
	req.CommandHint = "bun run build"
	if got := CorroborateFriction(req, rows, time.Time{}); got.Status != "uncorroborated" || len(got.EventIDs) != 0 {
		t.Fatalf("wrong error target: %+v", got)
	}
}
