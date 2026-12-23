package observability

import (
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"vernier/internal/desk/dbgen/metricsdb"
)

func TestComplianceReturnFrictionWindowExcludesPreSinceByRunID(t *testing.T) {
	base := time.Date(2026, time.May, 1, 12, 0, 0, 0, time.UTC)
	returns := []ComplianceReturnFact{
		{
			TaskKey:    "VRN-1",
			PartKey:    "R1",
			RunID:      7,
			RequestID:  100,
			ReturnedAt: base.Add(60 * time.Second),
		},
	}

	t.Run("boundary_at_since_is_included", func(t *testing.T) {
		frictions := []ComplianceFrictionFact{
			{TaskKey: "VRN-1", PartKey: "R1", RunID: 7, Category: "slow_tests", CreatedAt: base},
		}
		got := ComputeComplianceMetrics(nil, returns, frictions, base)
		if got.TotalReturns != 1 || got.ReturnsWithFriction != 1 || got.FrictionCoverageRatio != 1 {
			t.Fatalf("at since boundary = %+v, want total=1 covered=1 ratio=1", got)
		}
	})

	t.Run("before_since_without_run_id_excluded", func(t *testing.T) {
		frictions := []ComplianceFrictionFact{
			{TaskKey: "VRN-1", PartKey: "R1", Category: "slow_tests", CreatedAt: base.Add(-time.Second)},
		}
		got := ComputeComplianceMetrics(nil, returns, frictions, base)
		if got.TotalReturns != 1 || got.ReturnsWithFriction != 0 || got.FrictionCoverageRatio != 0 {
			t.Fatalf("pre-since without run_id = %+v, want total=1 covered=0 ratio=0", got)
		}
	})

	t.Run("before_since_with_matching_run_id_excluded", func(t *testing.T) {
		frictions := []ComplianceFrictionFact{
			{TaskKey: "VRN-1", PartKey: "R1", RunID: 7, Category: "slow_tests", CreatedAt: base.Add(-time.Second)},
		}
		got := ComputeComplianceMetrics(nil, returns, frictions, base)
		if got.TotalReturns != 1 || got.ReturnsWithFriction != 0 || got.FrictionCoverageRatio != 0 {
			t.Fatalf("pre-since with matching run_id = %+v, want total=1 covered=0 ratio=0", got)
		}
	})

	t.Run("before_since_task_only_excluded", func(t *testing.T) {
		frictions := []ComplianceFrictionFact{
			{TaskKey: "VRN-1", Category: "slow_tests", CreatedAt: base.Add(-time.Second)},
		}
		got := ComputeComplianceMetrics(nil, returns, frictions, base)
		if got.TotalReturns != 1 || got.ReturnsWithFriction != 0 || got.FrictionCoverageRatio != 0 {
			t.Fatalf("pre-since task-only = %+v, want total=1 covered=0 ratio=0", got)
		}
	})
}

func TestTruncateFieldUTF8BoundaryAndNormalizeProjectKey(t *testing.T) {
	exact128 := strings.Repeat("x", 126) + "Я"
	over129 := strings.Repeat("x", 127) + "Я"
	emoji128 := strings.Repeat("x", 124) + "🚀"
	emoji129 := strings.Repeat("x", 125) + "🚀"

	for _, tc := range []struct {
		name   string
		in     string
		maxLen int
		want   string
	}{
		{"exact_128_cyrillic_preserved", exact128, 128, exact128},
		{"over_129_cyrillic_drops_split_rune", over129, 128, strings.Repeat("x", 127)},
		{"exact_128_emoji_preserved", emoji128, 128, emoji128},
		{"over_129_emoji_drops_split_rune", emoji129, 128, strings.Repeat("x", 125)},
		{"all_multibyte_cut_on_rune_boundary", strings.Repeat("Я", 65), 128, strings.Repeat("Я", 64)},
		{"max_smaller_than_first_rune", "Я", 1, ""},
		{"zero_max_len", "abc", 0, ""},
		{"negative_max_len", "abc", -5, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := TruncateField(tc.in, tc.maxLen)
			if got != tc.want {
				t.Fatalf("TruncateField(%d bytes, %d) = %q (%d bytes), want %q (%d bytes)", len(tc.in), tc.maxLen, got, len(got), tc.want, len(tc.want))
			}
			if !utf8.ValidString(got) {
				t.Fatalf("TruncateField returned invalid UTF-8: %x", []byte(got))
			}
			if tc.maxLen >= 0 && len(got) > tc.maxLen {
				t.Fatalf("TruncateField exceeded maxLen: %d > %d", len(got), tc.maxLen)
			}
		})
	}

	m := &Metrics{Project: "local", SkillSHA: func() string { return "sha" }}
	ctrl, err := m.normalizeFrictionSubmitRequest(FrictionSubmitRequest{
		ProjectKey: exact128,
		Category:   "none",
	})
	if err != nil {
		t.Fatalf("control normalize failed: %v", err)
	}
	if ctrl.ProjectKey != exact128 || !utf8.ValidString(ctrl.ProjectKey) {
		t.Fatalf("control ProjectKey = %q (valid=%v), want exact 128 bytes", ctrl.ProjectKey, utf8.ValidString(ctrl.ProjectKey))
	}

	trunc, err := m.normalizeFrictionSubmitRequest(FrictionSubmitRequest{
		ProjectKey: over129,
		Category:   "none",
	})
	if err != nil {
		t.Fatalf("over-limit normalize failed: %v", err)
	}
	if !utf8.ValidString(trunc.ProjectKey) || len(trunc.ProjectKey) > 128 || trunc.ProjectKey != strings.Repeat("x", 127) {
		t.Fatalf("truncated ProjectKey = %q (len=%d valid=%v), want 127 x", trunc.ProjectKey, len(trunc.ProjectKey), utf8.ValidString(trunc.ProjectKey))
	}
}

func TestFrictionCmdErrorContradictsNoneAndCorroboratesCLI(t *testing.T) {
	now := time.Date(2026, time.May, 1, 12, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		name string
		kind string
		id   int64
	}{
		{"cmd_error", "cmd_error", 41},
		{"cli_error_control", "cli_error", 42},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := []metricsdb.HarnessEvent{
				{ID: tc.id, RunID: 1, Kind: tc.kind},
			}

			noneGot := CorroborateFriction(FrictionReport{RunID: 1, Category: "none"}, rows, now)
			if noneGot.Status != FrictionContradicted || !slices.Equal(noneGot.EventIDs, []int64{tc.id}) {
				t.Fatalf("category=none with %s: got %+v, want contradicted with [%d]", tc.kind, noneGot, tc.id)
			}

			cliGot := CorroborateFriction(FrictionReport{RunID: 1, Category: "cli_ergonomics"}, rows, now)
			if cliGot.Status != FrictionCorroborated || !slices.Equal(cliGot.EventIDs, []int64{tc.id}) {
				t.Fatalf("category=cli_ergonomics with %s: got %+v, want corroborated with [%d]", tc.kind, cliGot, tc.id)
			}
		})
	}

	t.Run("clean_telemetry_still_corroborates_none", func(t *testing.T) {
		rows := []metricsdb.HarnessEvent{
			{ID: 43, RunID: 1, Kind: "eval_run"},
		}
		got := CorroborateFriction(FrictionReport{RunID: 1, Category: "none"}, rows, now)
		if got.Status != FrictionCorroborated || !slices.Equal(got.EventIDs, []int64{43}) {
			t.Fatalf("clean telemetry = %+v, want corroborated with [43]", got)
		}
	})
}

func TestFrictionProjectScopeWindowExcludesFutureEvents(t *testing.T) {
	now := time.Date(2026, time.May, 1, 12, 0, 0, 0, time.UTC)
	req := FrictionReport{ProjectKey: "A", Category: "cli_ergonomics"}

	for _, tc := range []struct {
		name       string
		occurredAt time.Time
		wantStatus string
		wantIDs    []int64
	}{
		{"at_lower_bound_excluded", now.Add(-time.Hour), FrictionUncorroborated, nil},
		{"one_second_before_now_included", now.Add(-time.Second), FrictionCorroborated, []int64{10}},
		{"at_now_included", now, FrictionCorroborated, []int64{10}},
		{"one_second_in_future_excluded", now.Add(time.Second), FrictionUncorroborated, nil},
		{"one_hour_in_future_excluded", now.Add(time.Hour), FrictionUncorroborated, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := []metricsdb.HarnessEvent{
				{ID: 10, ProjectKey: "A", Kind: "cli_error", OccurredAt: tc.occurredAt},
			}
			got := CorroborateFriction(req, rows, now)
			if got.Status != tc.wantStatus || !slices.Equal(got.EventIDs, tc.wantIDs) {
				t.Fatalf("occurredAt=%v: got %+v, want status=%s ids=%v", tc.occurredAt, got, tc.wantStatus, tc.wantIDs)
			}
		})
	}

	t.Run("mixed_timestamps_keep_only_half_open_last_hour", func(t *testing.T) {
		rows := []metricsdb.HarnessEvent{
			{ID: 1, ProjectKey: "A", Kind: "cli_error", OccurredAt: now.Add(-time.Hour)},
			{ID: 2, ProjectKey: "A", Kind: "cli_error", OccurredAt: now.Add(-time.Second)},
			{ID: 3, ProjectKey: "A", Kind: "cli_error", OccurredAt: now},
			{ID: 4, ProjectKey: "A", Kind: "cli_error", OccurredAt: now.Add(time.Hour)},
		}
		got := CorroborateFriction(req, rows, now)
		if got.Status != FrictionCorroborated || !slices.Equal(got.EventIDs, []int64{2, 3}) {
			t.Fatalf("mixed window = %+v, want corroborated with [2 3]", got)
		}
	})
}

func TestComplianceRepeatedStartsMergesRunStartBeforeWindow(t *testing.T) {
	base := time.Date(2026, time.May, 1, 12, 0, 0, 0, time.UTC)

	t.Run("duplicate_old_run_same_timestamp_control", func(t *testing.T) {
		runs := []ComplianceRunFact{
			{TaskKey: "VRN-1", PartKey: "R1", RunID: 1, StartedAt: base.Add(-time.Hour)},
			{TaskKey: "VRN-1", PartKey: "R1", RunID: 1, StartedAt: base.Add(-time.Hour)},
			{TaskKey: "VRN-1", PartKey: "R1", RunID: 2, StartedAt: base.Add(time.Hour)},
		}
		got := ComputeComplianceMetrics(runs, nil, nil, base)
		if got.RepeatedStartParts != 0 {
			t.Fatalf("control RepeatedStartParts = %d, want 0", got.RepeatedStartParts)
		}
	})

	t.Run("old_run_with_in_window_observation_does_not_create_false_repeat", func(t *testing.T) {
		runs := []ComplianceRunFact{
			{TaskKey: "VRN-1", PartKey: "R1", RunID: 1, StartedAt: base.Add(-time.Hour)},
			{TaskKey: "VRN-1", PartKey: "R1", RunID: 1, StartedAt: base.Add(time.Minute)},
			{TaskKey: "VRN-1", PartKey: "R1", RunID: 2, StartedAt: base.Add(time.Hour)},
		}
		got := ComputeComplianceMetrics(runs, nil, nil, base)
		if got.RepeatedStartParts != 0 {
			t.Fatalf("RepeatedStartParts = %d, want 0", got.RepeatedStartParts)
		}

		// All-time window still counts both distinct runs as a repeated start.
		allTime := ComputeComplianceMetrics(runs, nil, nil, time.Time{})
		if allTime.RepeatedStartParts != 1 {
			t.Fatalf("all-time RepeatedStartParts = %d, want 1", allTime.RepeatedStartParts)
		}
	})

	t.Run("in_window_observation_before_known_start_and_zero_timestamp_active_run", func(t *testing.T) {
		runs := []ComplianceRunFact{
			{TaskKey: "VRN-1", PartKey: "R1", RunID: 1, StartedAt: base.Add(time.Minute)},
			{TaskKey: "VRN-1", PartKey: "R1", RunID: 1},
			{TaskKey: "VRN-1", PartKey: "R1", RunID: 1, StartedAt: base.Add(-time.Hour)},
			{TaskKey: "VRN-1", PartKey: "R1", RunID: 2, StartedAt: base.Add(time.Hour)},
		}
		got := ComputeComplianceMetrics(runs, nil, nil, base)
		if got.RepeatedStartParts != 0 {
			t.Fatalf("reordered + zero-ts RepeatedStartParts = %d, want 0", got.RepeatedStartParts)
		}
	})

	t.Run("two_distinct_runs_started_within_window_still_counted", func(t *testing.T) {
		runs := []ComplianceRunFact{
			{TaskKey: "VRN-1", PartKey: "R1", RunID: 1, StartedAt: base},
			{TaskKey: "VRN-1", PartKey: "R1", RunID: 1, StartedAt: base.Add(5 * time.Minute)},
			{TaskKey: "VRN-1", PartKey: "R1", RunID: 2, StartedAt: base.Add(time.Hour)},
		}
		got := ComputeComplianceMetrics(runs, nil, nil, base)
		if got.RepeatedStartParts != 1 {
			t.Fatalf("two runs in window RepeatedStartParts = %d, want 1", got.RepeatedStartParts)
		}
	})
}
