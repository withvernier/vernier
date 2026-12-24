package coordinator

import (
	"math"
	"testing"
)

func TestUsagePricing(t *testing.T) {
	t.Parallel()
	snap := UsageSnapshot{
		InputTokens: 1_000_000, CachedTokens: 400_000, CacheCreationTokens: 100_000,
		OutputTokens: 200_000, ThinkingTokens: 50_000,
	}
	for _, tt := range []struct {
		model string
		want  float64
	}{
		{"gpt-5", 2.8},
		{"gpt-5-mini-2025-08-07", 0.56},
		{" GPT-5.3-CODEX ", 3.92},
		{"gpt-5.4-mini", 1.38},
		{"gpt-5.6", 9.2},
		{"gpt-5.6-terra", 3.68},
		{"gpt-6.2-sol", 3.24},
		{"gpt-6.2-terra", 1.62},
		{"gpt-6.2-luna", 0.164},
		{"gpt-6.2", 3.24},
		{"gpt-6.2-astra", 12.96},
		{"gpt-6.3-astra", 12.96},
		{"gpt-6.3", 12.96},
		{" MODELS/GPT-6.3-ASTRA-2026-12-11 ", 12.96},
		{"gpt-6.1-terra", 1.62},
		{"gpt-6-luna", 0.164},
		{"gpt-6.3-sol", 3.24},
		{"gpt-6.10-terra-preview-01-15", 1.62},
		{"gpt-6.10-luna-20270115", 0.164},
		{"gpt-6.10-sol-latest", 3.24},
		{"gpt-4.1-2025-04-14", 3},
		{"gpt-4.1-nano", 0.15},
		{"o3", 3},
		{"o3-mini", 1.76},
		{"o4-mini", 1.65},
		{"codex-mini-latest", 2.25},
		{"claude-sonnet-4-5-20250929", 6.495},
		{"claude-opus-4-1-20250805", 32.475},
		{"claude-opus-4-6", 10.825},
		{"claude-opus-5-6", 8.58},
		{"claude-haiku-4-5", 2.165},
		{"models/gemini-2.5-pro", 3.3},
		{"gemini-2.5-flash-lite", 0.164},
		{"gemini-3.1-pro-preview", 4.28},
		{"model-unknown", 0},
		{"gpt-50", 0},
		{"gpt-5-unknown", 0},
		{"gpt-5.7-sol", 0},
		{"gpt-6.10", 0},
		{"gpt-6.10-astra", 0},
		{"gpt-6.10-unknown", 0},
		{"gpt-6.10-unknown-sol", 0},
		{"gpt-6.10-solstice", 0},
		{"gpt-6.x-sol", 0},
		{"gpt-60.10-sol", 0},
		{"claude-unknown", 0},
		{"claude-opus-4-99", 0},
		{"gemini-unknown", 0},
		{"gemini-2.5-flash-unknown", 0},
		{"", 0},
	} {
		t.Run(tt.model, func(t *testing.T) {
			got := EstimateUsageCostUSD(tt.model, snap)
			if math.Abs(got-tt.want) > 1e-9 {
				t.Fatalf("cost = %g, want %g", got, tt.want)
			}
		})
	}
}

func TestUsagePricingCacheOnlyAndNegativeCounts(t *testing.T) {
	t.Parallel()
	snap := UsageSnapshot{InputTokens: -50, OutputTokens: -100, CachedTokens: 200, ThinkingTokens: -10}
	if got, want := EstimateUsageCostUSD("gpt-5", snap), 0.000025; math.Abs(got-want) > 1e-9 {
		t.Fatalf("cost = %g, want %g", got, want)
	}
}
