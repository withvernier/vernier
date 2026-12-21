package observability

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/metricsdb"
)

func TestReportsEmptyAndStateErrors(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	var empty Reports
	opt, err := empty.Optimization(ctx, "7d", now.AddDate(0, 0, -7), now, "current")
	if err != nil || opt.RunnerEconomics == nil || opt.TopFriction == nil || opt.TopPathContention == nil || opt.SkillVersions == nil ||
		opt.TelemetryCoverage != "no_runs" || opt.TelemetryCoveragePct != 0 ||
		opt.CurrentSkillSHA != "current" || opt.Window != "7d" || opt.From != "2025-12-25T12:00:00Z" || opt.To != opt.GeneratedAt || opt.To != "2026-01-01T12:00:00Z" {
		t.Fatalf("empty optimization: %+v, %v", opt, err)
	}
	if events, err := empty.OTel(ctx, now, "repo", "current"); err != nil || events == nil || len(events) != 0 {
		t.Fatalf("empty export: %+v, %v", events, err)
	}

	failure := errors.New("state unavailable")
	for _, test := range []struct {
		name  string
		state json.RawMessage
		err   error
	}{
		{"read", nil, failure}, {"decode", json.RawMessage("{"), nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			// State errors must stop both reports before any SQL query.
			r := Reports{q: &dbgen.Queries{}, readState: func(context.Context) (json.RawMessage, error) { return test.state, test.err }}
			_, _, lifeErr := r.Lifecycle(ctx, now)
			_, complianceErr := r.Compliance(ctx, now)
			for _, got := range []error{lifeErr, complianceErr} {
				var syntax *json.SyntaxError
				if test.err != nil && !errors.Is(got, test.err) || test.err == nil && !errors.As(got, &syntax) {
					t.Fatalf("lost state error: %v", got)
				}
			}
		})
	}
}

func TestRunnerEconomicsMergesPartialProfiles(t *testing.T) {
	tel := []metricsdb.MetricsTelemetryByProfileWindowRow{
		{
			RunnerProfile: "full", TelemetryRuns: 2, TelemetryWithTokens: 2,
			TokensIn: 10, CachedTokens: 21, ThinkingTokens: 7, CostUsd: 1.12345671,
			BlindEdits: 3, DeniedActions: 4, TestRuns: 5, EditFailLoops: 2,
			UntestedRuns: 1, AutoCompactions: 1, RotAborts: 1,
		},
		{RunnerProfile: "a", TelemetryRuns: 2, TelemetryWithTokens: 1, TokensIn: 4, CachedTokens: 1},
	}
	dispatches := []metricsdb.MetricsDispatchesByProfileWindowRow{
		{RunnerProfile: "b", Total: 2, Started: 2, Failed: 2},
		{RunnerProfile: "full", Total: 8, Started: 6, Completed: 3, Failed: 1, Stopped: 2, Active: 2, InterruptedByRestart: 1},
	}
	got := runnerEconomics(tel, dispatches)
	want := []RunnerEconomicsRow{
		{
			RunnerProfile: "full", Runs: 8, DispatchesTotal: 8, DispatchesStarted: 6,
			Completed: 3, Failed: 1, Stopped: 2, Interrupted: 1, Active: 2,
			TelemetryRuns: 2, TelemetryWithTokens: 2, TelemetryCoveragePct: 33.33,
			TokensIn: 10, CachedTokens: 21, ThinkingTokens: 7, CacheHitRatioPct: 100,
			CostUSD: 1.123457, CostPerCompletedUSD: 0.374486,
			BlindEdits: 3, DeniedActions: 4, TestRuns: 5, EditFailLoops: 2,
			UntestedRuns: 1, AutoCompactions: 1, RotAborts: 1,
		},
		{
			RunnerProfile: "a", Runs: 0, TelemetryRuns: 2, TelemetryWithTokens: 1,
			TelemetryCoveragePct: 50, TokensIn: 4, CachedTokens: 1, CacheHitRatioPct: 25,
		},
		{
			RunnerProfile: "b", Runs: 2, DispatchesTotal: 2, DispatchesStarted: 2, Failed: 2,
		},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("profile join:\ngot  %+v\nwant %+v", got, want)
	}
	cov, pct := computeTelemetryCoverage(got)
	if cov != "partial" || pct != 30 {
		t.Fatalf("coverage = (%q, %v), want (partial, 30)", cov, pct)
	}
}

func TestComputeTelemetryCoverageStates(t *testing.T) {
	cases := []struct {
		name    string
		rows    []RunnerEconomicsRow
		wantCov string
		wantPct float64
	}{
		{"no_runs", nil, "no_runs", 0},
		{"none_dispatches_only", []RunnerEconomicsRow{{DispatchesTotal: 3, DispatchesStarted: 2}}, "none", 0},
		{"partial", []RunnerEconomicsRow{{DispatchesTotal: 4, DispatchesStarted: 4, TelemetryRuns: 4, TelemetryWithTokens: 2}}, "partial", 50},
		{"complete", []RunnerEconomicsRow{{DispatchesTotal: 2, DispatchesStarted: 2, TelemetryRuns: 2, TelemetryWithTokens: 2}}, "complete", 100},
		{"complete_telemetry_only", []RunnerEconomicsRow{{TelemetryRuns: 3, TelemetryWithTokens: 3}}, "complete", 100},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cov, pct := computeTelemetryCoverage(tc.rows)
			if cov != tc.wantCov || pct != tc.wantPct {
				t.Fatalf("got (%q, %v), want (%q, %v)", cov, pct, tc.wantCov, tc.wantPct)
			}
		})
	}
}

func TestSkillVersionComparisonOrdering(t *testing.T) {
	now := time.Date(2026, 1, 1, 15, 0, 0, 0, time.FixedZone("MSK", 3*60*60))
	const cur = "1234567890abcdef"
	disp := []metricsdb.MetricsSkillVersionDispatchesWindowRow{
		{SkillSha: cur, Dispatches: 5, Completed: 2, Failed: 1, LastSeenAt: now.Add(-time.Hour)},
		{SkillSha: "z", LastSeenAt: now},
	}
	tel := []metricsdb.MetricsSkillVersionTelemetryWindowRow{
		{SkillSha: "a", LastSeenAt: now, Runs: 4},
		{SkillSha: "only-telemetry"},
	}
	fr := []metricsdb.MetricsSkillVersionFrictionWindowRow{
		{SkillSha: "a", LastSeenAt: now.Add(-time.Minute), FrictionEvents: 3},
		{SkillSha: "y", LastSeenAt: now.Add(time.Hour), FirstErrorEvents: 2},
	}
	got := skillVersionComparison(disp, tel, fr, cur)
	if len(got) != 5 || !got[0].IsCurrent || got[0].SkillSHAShort != "1234567890ab" || got[0].SuccessRatePct != 66.67 ||
		got[1].SkillSHA != "y" || got[1].FirstErrorEvents != 2 ||
		got[2].SkillSHA != "a" || got[2].Runs != 4 || got[2].FrictionEvents != 3 || got[2].LastSeenAt != "2026-01-01T12:00:00Z" ||
		got[3].SkillSHA != "z" || got[4].SkillSHA != "only-telemetry" || got[4].LastSeenAt != "" {
		t.Fatalf("joined skill versions: %+v", got)
	}
}
