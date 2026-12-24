package observability

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"vernier/internal/desk/desktest"
)

func TestTokenWasteBreakdownReport(t *testing.T) {
	var suite desktest.Suite
	t.Cleanup(suite.Close)
	_, pool := suite.Database(t, desktest.Project)
	ctx := t.Context()
	until := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	since := until.Add(-24 * time.Hour)
	desktest.MustExec(t, ctx, pool, `
		INSERT INTO run_telemetry (created_at, tokens_in, tokens_out, cached_tokens, cache_creation_tokens, skill_sha, status, ledger)
		VALUES
			($1, 100, 20, 50, 5, 'sha-b', 'completed', '{"coverage":"full","tool_calls_total":9}'),
			($2, 300, 30, 250, 20, 'sha-b', 'completed', '{"coverage":"partial_no_reads","rot_aborted":true,"edit_fail_loops":2,"rot":{"code":"denied_loop","identical_loops":3},"denied_actions":4,"deny_reasons":{"scope":4},"auto_compactions":2}'),
			($2, 50, 5, 0, 0, 'sha-a', 'failed', '{}'),
			($2, 50, 5, 10, 0, 'sha-a', 'stopped', '{"tool_errors_total":1,"rot":{"code":"denied_loop"}}'),
			($2, 0, 5, 0, 0, '', 'completed', '{}'),
			($1::timestamptz - interval '1 second', 1000, 100, 500, 7, 'old', 'failed', '{}'),
			($2::timestamptz + interval '1 second', 1000, 100, 500, 7, 'future', 'failed', '{}')`, since, until)
	reports := NewReports(pool, func(context.Context) (json.RawMessage, error) {
		return json.RawMessage(`{"tasks":[]}`), nil
	}, L4Codes{})
	resp, err := reports.Optimization(ctx, "24h", since, until, "current")
	if err != nil {
		t.Fatal(err)
	}
	want := &TokenWasteBreakdown{
		TokenCacheUsage: TokenCacheUsage{TokensIn: 500, CachedTokens: 310, CacheCreationTokens: 25, CacheHitRatio: 0.62, UncachedInputShare: 0.38},
		Runs:            5, TokensOut: 65, RunsWithWaste: 3, TokensOnWasteRuns: 440,
		WasteRunShare: 0.6, WasteTokenShare: 440.0 / 565, Coverage: 0.6, AutoCompactions: 2,
		BySkillSHA: []SkillTokenCacheUsage{
			{SkillSHA: ""},
			{SkillSHA: "sha-a", TokenCacheUsage: TokenCacheUsage{TokensIn: 100, CachedTokens: 10, CacheHitRatio: 0.1, UncachedInputShare: 0.9}},
			{SkillSHA: "sha-b", TokenCacheUsage: TokenCacheUsage{TokensIn: 400, CachedTokens: 300, CacheCreationTokens: 25, CacheHitRatio: 0.75, UncachedInputShare: 0.25}},
		},
		TopWasteReasons: []TokenWasteReason{
			{Source: "rot.code", Code: "denied_loop", Runs: 2},
			{Source: "deny_reasons", Code: "scope", Runs: 1},
		},
	}
	if got := resp.TokenWasteBreakdown; !reflect.DeepEqual(got, want) {
		t.Fatalf("token waste breakdown = %+v, want %+v", got, want)
	}
	assertTokenWasteJSON(t, resp, `{"cache_hit_ratio":0.62,"coverage":0.6}`)

	resp, err = reports.Optimization(ctx, "24h", until.AddDate(0, 0, 1), until.AddDate(0, 0, 2), "current")
	if err != nil {
		t.Fatal(err)
	}
	assertTokenWasteJSON(t, resp, "")
}

func assertTokenWasteJSON(t *testing.T, response OptimizationMetricsResponse, want string) {
	t.Helper()
	raw, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	section, found := payload["token_waste_breakdown"]
	if want == "" {
		if found {
			t.Fatalf("empty window included token_waste_breakdown: %s", section)
		}
		return
	}
	var fields, expected map[string]json.RawMessage
	if err := json.Unmarshal(section, &fields); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatal(err)
	}
	for key, value := range expected {
		if string(fields[key]) != string(value) {
			t.Errorf("token_waste_breakdown.%s = %s, want %s", key, fields[key], value)
		}
	}
}

func TestTokenWasteBreakdownSignals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ledger string
		status string
		waste  bool
	}{
		{name: "rot abort", ledger: `{"rot_aborted":true}`, waste: true},
		{name: "edit failures", ledger: `{"edit_fail_loops":1}`, waste: true},
		{name: "identical loops", ledger: `{"rot":{"identical_loops":1}}`, waste: true},
		{name: "tool errors", ledger: `{"tool_errors_total":1}`, waste: true},
		{name: "denials", ledger: `{"denied_actions":1}`, waste: true},
		{name: "failed status without ledger", status: "failed", waste: true},
		{name: "stopped status without ledger", status: "stopped", waste: true},
		{name: "compaction and unrelated counters", ledger: `{"coverage":"full","auto_compactions":1,"tool_calls_total":4,"files_read":2,"write_ops":1,"test_runs":1,"test_runs_failed":1}`},
		{name: "malformed ledger with failed status", ledger: `{"tool_errors_total":"invalid"}`, status: "failed", waste: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var totals tokenWasteTotals
			totals.add(tokenWasteRun{status: tc.status, ledger: []byte(tc.ledger)})
			got := totals.breakdown()
			if (got.RunsWithWaste == 1) != tc.waste || (got.WasteRunShare == 1) != tc.waste {
				t.Fatalf("waste detection = %+v, want flagged %t", got, tc.waste)
			}
			if got.CacheHitRatio != 0 || got.UncachedInputShare != 0 || got.WasteTokenShare != 0 {
				t.Fatalf("zero token denominators = %+v", got)
			}
		})
	}
}

func TestTokenWasteBreakdownRanksReasons(t *testing.T) {
	var totals tokenWasteTotals
	totals.add(tokenWasteRun{tokensIn: 5, cachedTokens: 6, ledger: []byte(`{
		"denied_actions":14,"deny_reasons":{"f":1,"e":1,"d":1,"c":1,"b":1,"a":9,"zero":0,"":3},"rot":{"code":"a"}
	}`)})
	totals.add(tokenWasteRun{ledger: []byte(`{"denied_actions":1,"deny_reasons":{"f":1}}`)})
	got := totals.breakdown()
	if got.CacheHitRatio != 1.2 || got.UncachedInputShare != 0 {
		t.Fatalf("legacy cache usage = %+v", got.TokenCacheUsage)
	}
	want := []TokenWasteReason{
		{Source: "deny_reasons", Code: "f", Runs: 2},
		{Source: "deny_reasons", Code: "a", Runs: 1},
		{Source: "deny_reasons", Code: "b", Runs: 1},
		{Source: "deny_reasons", Code: "c", Runs: 1},
		{Source: "deny_reasons", Code: "d", Runs: 1},
	}
	if !reflect.DeepEqual(got.TopWasteReasons, want) {
		t.Fatalf("top waste reasons = %+v, want %+v", got.TopWasteReasons, want)
	}
}
