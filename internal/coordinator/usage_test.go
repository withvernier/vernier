package coordinator

import (
	"math"
	"sync"
	"testing"
)

func TestUsageAccumulatorClaudeNoDoubleCounting(t *testing.T) {
	t.Parallel()
	p := NewLineParser(ParserClaudeJSONL)
	acc := NewUsageAccumulator(ParserClaudeJSONL)

	lines := []string{
		`{"type":"system","subtype":"init","session_id":"sess-1","model":"claude-sonnet-4-5"}`,
		// Streaming duplicate chunks for msg-1 must deduplicate via MessageID (taking max).
		`{"type":"assistant","message":{"id":"msg-1","model":"claude-sonnet-4-5","content":[{"type":"tool_use","name":"Read"}],"usage":{"input_tokens":400,"cache_read_input_tokens":150,"cache_creation_input_tokens":50,"output_tokens":20}}}`,
		`{"type":"assistant","message":{"id":"msg-1","model":"claude-sonnet-4-5","content":[{"type":"tool_use","name":"Read"}],"usage":{"input_tokens":400,"cache_read_input_tokens":150,"cache_creation_input_tokens":50,"output_tokens":80}}}`,
		// Second assistant turn.
		`{"type":"assistant","message":{"id":"msg-2","model":"claude-sonnet-4-5","content":[{"type":"text","text":"Done"}],"usage":{"input_tokens":600,"cache_read_input_tokens":350,"cache_creation_input_tokens":0,"output_tokens":120}}}`,
		// Final cumulative result summarizes the entire run; MUST NOT add on top of msg-1 + msg-2.
		`{"type":"result","subtype":"success","is_error":false,"total_cost_usd":0.0315,"usage":{"input_tokens":1000,"cache_read_input_tokens":500,"cache_creation_input_tokens":50,"output_tokens":200}}`,
	}
	for _, line := range lines {
		acc.Observe(p.ParseLine(StreamStdout, line))
	}

	got := acc.Snapshot()
	if got.InputTokens != 1000 || got.OutputTokens != 200 || got.CachedTokens != 500 || got.CacheCreationTokens != 50 {
		t.Fatalf("claude usage double-counted or wrong: %+v", got)
	}
	if math.Abs(got.CostUSD-0.0315) > 1e-6 {
		t.Fatalf("cost_usd = %v, want 0.0315", got.CostUSD)
	}
	if got.Model != "claude-sonnet-4-5" || !got.AuthoritativeResult || !acc.HasUsage() {
		t.Fatalf("unexpected metadata in snapshot: %+v", got)
	}
}

func TestUsageAccumulatorClaudeCostOnlyResultFallsBackToSteps(t *testing.T) {
	t.Parallel()
	p := NewLineParser(ParserClaudeJSONL)
	acc := NewUsageAccumulator(ParserClaudeJSONL)

	acc.Observe(p.ParseLine(StreamStdout, `{"type":"assistant","message":{"id":"m1","content":[{"type":"text","text":"a"}],"usage":{"input_tokens":300,"cache_read_input_tokens":120,"output_tokens":50}}}`))
	acc.Observe(p.ParseLine(StreamStdout, `{"type":"assistant","message":{"id":"m2","content":[{"type":"text","text":"b"}],"usage":{"input_tokens":200,"cache_read_input_tokens":80,"output_tokens":40}}}`))
	acc.Observe(p.ParseLine(StreamStdout, `{"type":"result","subtype":"success","total_cost_usd":0.012}`))

	got := acc.Snapshot()
	if got.InputTokens != 500 || got.OutputTokens != 90 || got.CachedTokens != 200 {
		t.Fatalf("expected step totals preserved when result only has cost, got %+v", got)
	}
	if math.Abs(got.CostUSD-0.012) > 1e-6 {
		t.Fatalf("cost_usd = %v, want 0.012", got.CostUSD)
	}
}

func TestUsageAccumulatorAgyNoDoubleCounting(t *testing.T) {
	t.Parallel()
	p := NewLineParser("agy")
	acc := NewUsageAccumulator("agy")

	acc.Observe(p.ParseLine(StreamStdout, `{"type":"init","model":"gemini-2.5-pro","session_id":"conv-agy-1"}`))
	acc.Observe(p.ParseLine(StreamStdout, `{"type":"assistant","message":{"id":"step-1","content":[{"type":"text","text":"thinking"}],"usage":{"input_tokens":300,"cached_tokens":100,"output_tokens":60}}}`))
	acc.Observe(p.ParseLine(StreamStdout, `{"event":"result","result":{"conversation_id":"conv-agy-1","status":"OK","response":"done","usage":{"input_tokens":450,"cached_tokens":180,"output_tokens":110,"cost_usd":0.0085}}}`))

	got := acc.Snapshot()
	if got.InputTokens != 450 || got.OutputTokens != 110 || got.CachedTokens != 180 {
		t.Fatalf("agy usage wrong (possible double-count): %+v", got)
	}
	if math.Abs(got.CostUSD-0.0085) > 1e-6 || got.Model != "gemini-2.5-pro" {
		t.Fatalf("agy metadata wrong: %+v", got)
	}
}

func TestUsageAccumulatorCodexMultiTurnAndDedupe(t *testing.T) {
	t.Parallel()
	p := NewLineParser(ParserCodexJSONL)
	acc := NewUsageAccumulator(ParserCodexJSONL)

	lines := []string{
		`{"type":"thread.started","thread_id":"thr-1","model":"gpt-5.3-codex"}`,
		`{"type":"turn.completed","turn_id":"t-1","usage":{"input_tokens":1200,"cached_input_tokens":600,"output_tokens":200}}`,
		// Exact replay of turn t-1 must not double count.
		`{"type":"turn.completed","turn_id":"t-1","usage":{"input_tokens":1200,"cached_input_tokens":600,"output_tokens":200}}`,
		// Second distinct turn adds cleanly.
		`{"type":"turn.completed","turn_id":"t-2","usage":{"input_tokens":800,"cached_input_tokens":500,"output_tokens":150}}`,
	}
	for _, line := range lines {
		acc.Observe(p.ParseLine(StreamStdout, line))
	}

	got := acc.Snapshot()
	if got.InputTokens != 2000 || got.CachedTokens != 1100 || got.OutputTokens != 350 {
		t.Fatalf("codex multi-turn usage wrong: %+v", got)
	}
	if got.Model != "gpt-5.3-codex" {
		t.Fatalf("model = %q, want gpt-5.3-codex", got.Model)
	}
}

func TestUsageAccumulatorCommitSegmentAndConcurrency(t *testing.T) {
	t.Parallel()
	acc := NewUsageAccumulator(ParserClaudeJSONL)

	// Process segment 1 (e.g. failed resume attempt)
	acc.Add(TokenUsage{InputTokens: 100, OutputTokens: 20, CachedTokens: 30, CostUSD: 0.001, Cumulative: true})
	acc.CommitSegment()
	// Process segment 2 (worktree-only fallback)
	acc.Add(TokenUsage{MessageID: "m1", InputTokens: 200, OutputTokens: 50, CachedTokens: 80})
	acc.Add(TokenUsage{InputTokens: 500, OutputTokens: 100, CachedTokens: 200, CostUSD: 0.005, Cumulative: true})

	got := acc.Snapshot()
	if got.InputTokens != 600 || got.OutputTokens != 120 || got.CachedTokens != 230 || math.Abs(got.CostUSD-0.006) > 1e-6 {
		t.Fatalf("segment aggregation wrong: %+v", got)
	}

	// Race safety check with concurrent observers.
	raceAcc := NewUsageAccumulator(ParserCodexJSONL)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				raceAcc.Observe(ParsedEvent{
					Model: "codex-mini",
					Usage: &TokenUsage{InputTokens: 10, OutputTokens: 5, CachedTokens: 2},
				})
				_ = raceAcc.Snapshot()
			}
		}()
	}
	wg.Wait()
	final := raceAcc.Snapshot()
	if final.InputTokens != 2000 || final.OutputTokens != 1000 || final.CachedTokens != 400 {
		t.Fatalf("concurrent aggregation mismatch: %+v", final)
	}
}

func TestUsageAccumulatorAgyCacheReadThinkingAndStepInputTokens(t *testing.T) {
	t.Parallel()
	p := NewLineParser("agy")
	acc := NewUsageAccumulator("agy")

	lines := []string{
		`{"type":"step_update","step_update":{"step_index":1,"step_type":"tool","state":"ACTIVE","tool_name":"read_file","usage":{"input_tokens":40000,"cache_read_tokens":30000,"output_tokens":500,"thinking_tokens":250}}}`,
		// Duplicate step:1 update with higher output/thinking must deduplicate via step:1.
		`{"type":"step_update","step_update":{"step_index":1,"step_type":"tool","state":"DONE","tool_name":"read_file","usage":{"input_tokens":40000,"cache_read_tokens":30000,"output_tokens":600,"thinking_tokens":300}}}`,
		`{"type":"step_update","step_update":{"step_index":2,"step_type":"tool","state":"DONE","tool_name":"edit_file","usage":{"input_tokens":65000,"cache_read_tokens":55000,"output_tokens":400,"thinking_tokens":150}}}`,
	}
	for _, line := range lines {
		acc.Observe(p.ParseLine(StreamStdout, line))
	}

	// Verify mid-run telemetry before final result arrives (safe on interruption).
	mid := acc.Snapshot()
	if mid.InputTokens != 105000 || mid.CachedTokens != 85000 || mid.OutputTokens != 1000 || mid.ThinkingTokens != 450 {
		t.Fatalf("agy mid-run usage wrong: %+v", mid)
	}
	if mid.StepInputTokens != 65000 {
		t.Fatalf("mid StepInputTokens = %d, want 65000", mid.StepInputTokens)
	}

	// Cumulative final result updates totals but preserves last step input context size.
	acc.Observe(p.ParseLine(StreamStdout, `{"event":"result","result":{"status":"OK","response":"done","usage":{"input_tokens":105000,"cache_read_tokens":85000,"output_tokens":1000,"thinking_tokens":450}}}`))
	got := acc.Snapshot()
	if got.InputTokens != 105000 || got.CachedTokens != 85000 || got.ThinkingTokens != 450 || got.StepInputTokens != 65000 {
		t.Fatalf("agy final snapshot wrong: %+v", got)
	}
	if tu := acc.TokenUsage(); tu.ThinkingTokens != 450 || tu.StepInputTokens != 65000 {
		t.Fatalf("TokenUsage missing thinking/step fields: %+v", tu)
	}

	// Anthropic cache_read_input_tokens + cache_creation_input_tokens contribute to StepInputTokens.
	cp := NewLineParser(ParserClaudeJSONL)
	cacc := NewUsageAccumulator(ParserClaudeJSONL)
	cacc.Observe(cp.ParseLine(StreamStdout, `{"type":"assistant","message":{"id":"m1","content":[{"type":"text","text":"a"}],"usage":{"input_tokens":400,"cache_read_input_tokens":15000,"cache_creation_input_tokens":600,"output_tokens":50}}}`))
	if cs := cacc.Snapshot(); cs.StepInputTokens != 16000 {
		t.Fatalf("claude StepInputTokens = %d, want 16000", cs.StepInputTokens)
	}
}

func TestUsageAccumulatorEstimatedCostAndProviderOverride(t *testing.T) {
	t.Parallel()
	acc := NewUsageAccumulator(ParserCodexJSONL)
	p := NewLineParser(ParserCodexJSONL)
	acc.Observe(p.ParseLine(StreamStdout, `{"type":"thread.started","model":"gpt-5.3-codex"}`))
	acc.Observe(p.ParseLine(StreamStdout, `{"type":"turn.completed","turn_id":"turn-1","usage":{"input_tokens":1000000,"cached_input_tokens":400000,"output_tokens":200000}}`))
	if got := acc.Snapshot(); got.CostUSD != 3.92 {
		t.Fatalf("estimated snapshot = %+v, want cost 3.92", got)
	}
	acc.Add(TokenUsage{Cumulative: true, CostUSD: 1.23})
	if got := acc.Snapshot(); got.CostUSD != 1.23 || got.InputTokens != 1_000_000 {
		t.Fatalf("provider snapshot = %+v, want cost 1.23 and existing tokens", got)
	}
	acc.CommitSegment()
	acc.Add(TokenUsage{Model: "gemini-2.5-pro", InputTokens: 1_000_000})
	if got := acc.Snapshot(); got.CostUSD != 2.48 {
		t.Fatalf("mixed segment snapshot = %+v, want cost 2.48", got)
	}
}

func TestUsageAccumulatorEstimateUsesCumulativeTokens(t *testing.T) {
	t.Parallel()
	acc := NewUsageAccumulator(ParserCodexJSONL)
	acc.Add(TokenUsage{Model: "gpt-5", InputTokens: 10_000, OutputTokens: 10_000})
	acc.Add(TokenUsage{Cumulative: true, InputTokens: 5_000, OutputTokens: 3_000})
	if got := acc.Snapshot(); got.CostUSD != 0.03625 || got.InputTokens != 5_000 || !got.AuthoritativeResult {
		t.Fatalf("cumulative snapshot = %+v, want cost 0.03625 and 5000 input tokens", got)
	}
}
