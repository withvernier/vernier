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
		{RunnerProfile: "full", Runs: 1, TokensIn: 10, CachedTokens: 21, CostUsd: 1.12345671},
		{RunnerProfile: "a", Runs: 2, TokensIn: 4, CachedTokens: 1},
	}
	dispatches := []metricsdb.MetricsDispatchesByProfileWindowRow{
		{RunnerProfile: "b", Total: 2, Failed: 2},
		{RunnerProfile: "full", Total: 8, Completed: 3, Failed: 1},
	}
	got := runnerEconomics(tel, dispatches)
	want := []RunnerEconomicsRow{
		{RunnerProfile: "full", Runs: 1, TokensIn: 10, CachedTokens: 21, CostUSD: 1.123457, Completed: 3, Failed: 1, CacheHitRatioPct: 100, CostPerCompletedUSD: 0.374486},
		{RunnerProfile: "a", Runs: 2, TokensIn: 4, CachedTokens: 1, CacheHitRatioPct: 25},
		{RunnerProfile: "b", Runs: 2, Failed: 2},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("profile join: %+v, want %+v", got, want)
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
