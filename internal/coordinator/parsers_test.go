package coordinator

import (
	"strings"
	"testing"
)

func TestCodexJSONLParserExtractsEventsAndFallsBackSafely(t *testing.T) {
	t.Parallel()
	p := NewLineParser(ParserCodexJSONL)

	evStart := p.ParseLine(StreamStdout, `{"type":"item.started","item":{"type":"command_execution","command":"go test ./..."}}`)
	if evStart.Kind != EventToolStart || evStart.ToolName != "command_execution" || !strings.Contains(evStart.Summary, "go test") {
		t.Fatalf("unexpected codex tool start: %+v", evStart)
	}

	evFail := p.ParseLine(StreamStdout, `{"type":"item.completed","item":{"type":"command_execution","command":"go test","exit_code":1}}`)
	if evFail.Kind != EventToolEnd || !evFail.IsError {
		t.Fatalf("expected codex non-zero command exit as error tool_end, got %+v", evFail)
	}

	evMsg := p.ParseLine(StreamStdout, `{"type":"item.completed","item":{"type":"agent_message","text":"All tests pass."}}`)
	if evMsg.Kind != EventText || evMsg.Summary != "All tests pass." {
		t.Fatalf("unexpected codex agent_message: %+v", evMsg)
	}

	evDone := p.ParseLine(StreamStdout, `{"type":"turn.completed","turn_id":"turn-1","usage":{"input_tokens":1200,"cached_input_tokens":600,"output_tokens":350}}`)
	if evDone.Kind != EventResult || !evDone.Done || evDone.Usage == nil || evDone.Usage.InputTokens != 1200 || evDone.Usage.CachedTokens != 600 || evDone.Usage.OutputTokens != 350 || evDone.Usage.Cumulative {
		t.Fatalf("unexpected codex turn.completed: %+v", evDone)
	}

	evErr := p.ParseLine(StreamStdout, `{"type":"turn.failed","error":{"message":"rate limit exceeded"}}`)
	if evErr.Kind != EventError || !evErr.IsError || !strings.Contains(evErr.Summary, "rate limit") {
		t.Fatalf("unexpected codex turn.failed: %+v", evErr)
	}

	evBad := p.ParseLine(StreamStderr, `{truncated json`)
	if evBad.Kind != EventText || evBad.RawLine != `{truncated json` {
		t.Fatalf("expected malformed json fallback to text, got %+v", evBad)
	}
}

func TestClaudeJSONLParserExtractsToolUsageAndResults(t *testing.T) {
	t.Parallel()
	p := NewLineParser(ParserClaudeJSONL)

	evSys := p.ParseLine(StreamStdout, `{"type":"system","subtype":"init","model":"claude-sonnet-4"}`)
	if evSys.Kind != EventProgress || !strings.Contains(evSys.Summary, "claude-sonnet-4") {
		t.Fatalf("unexpected claude system event: %+v", evSys)
	}

	evTool := p.ParseLine(StreamStdout, `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Edit","input":{"file_path":"a.go"}}],"usage":{"input_tokens":400,"output_tokens":80}}}`)
	if evTool.Kind != EventToolStart || evTool.ToolName != "Edit" || evTool.Usage == nil || evTool.Usage.InputTokens != 400 {
		t.Fatalf("unexpected claude tool_use event: %+v", evTool)
	}

	evToolRes := p.ParseLine(StreamStdout, `{"type":"user","message":{"content":[{"type":"tool_result","is_error":true,"content":"permission denied"}]}}`)
	if evToolRes.Kind != EventToolEnd || !evToolRes.IsError {
		t.Fatalf("expected claude error tool_result, got %+v", evToolRes)
	}

	evRes := p.ParseLine(StreamStdout, `{"type":"result","subtype":"success","is_error":false,"result":"Done","total_cost_usd":0.042,"usage":{"input_tokens":500,"cache_read_input_tokens":210,"cache_creation_input_tokens":40,"output_tokens":120}}`)
	if evRes.Kind != EventResult || !evRes.Done || evRes.IsError || evRes.Usage == nil || evRes.Usage.CostUSD < 0.04 || evRes.Usage.CachedTokens != 210 || evRes.Usage.CacheCreationTokens != 40 || !evRes.Usage.Cumulative {
		t.Fatalf("unexpected claude result event: %+v", evRes)
	}

	evResErr := p.ParseLine(StreamStdout, `{"type":"result","subtype":"error","is_error":true,"result":"auth failed"}`)
	if evResErr.Kind != EventError || !evResErr.IsError || !evResErr.Done {
		t.Fatalf("expected claude error result, got %+v", evResErr)
	}

	evAgyRes := p.ParseLine(StreamStdout, `{"event":"result","result":{"conversation_id":"conv-agy-99","status":"OK","response":"`+"```vrn-actions\\n{\\\"turn_summary\\\":\\\"ok\\\",\\\"silent\\\":true,\\\"action_cards\\\":[]}\\n```"+`","usage":{"input_tokens":320,"output_tokens":95}}}`)
	if evAgyRes.Kind != EventResult || !evAgyRes.Done || evAgyRes.IsError || evAgyRes.SessionID != "conv-agy-99" || !strings.Contains(evAgyRes.Summary, "vrn-actions") || evAgyRes.Usage == nil || evAgyRes.Usage.InputTokens != 320 || evAgyRes.Usage.OutputTokens != 95 {
		t.Fatalf("unexpected agy result event: %+v", evAgyRes)
	}
}

func TestTextParserAndScanStreamHandlesOversizedAndPartialLines(t *testing.T) {
	t.Parallel()
	p := NewLineParser("agy")
	errEv := p.ParseLine(StreamStderr, "fatal: repository not found")
	if errEv.Kind != EventError || !errEv.IsError {
		t.Fatalf("expected stderr fatal line classified as error, got %+v", errEv)
	}

	huge := strings.Repeat("x", 512)
	input := "first line\n" + huge + "\nlast partial without newline"
	var got []ParsedEvent
	if err := ScanStream(strings.NewReader(input), StreamStdout, NewLineParser(ParserText), 64, func(ev ParsedEvent) {
		got = append(got, ev)
	}); err != nil {
		t.Fatalf("ScanStream error: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 parsed lines, got %d: %+v", len(got), got)
	}
	if got[0].RawLine != "first line" {
		t.Fatalf("line 0 = %q", got[0].RawLine)
	}
	if !strings.HasSuffix(got[1].RawLine, "[truncated]") || len(got[1].RawLine) > 80 {
		t.Fatalf("expected bounded truncated line 1, got len=%d %q", len(got[1].RawLine), got[1].RawLine)
	}
	if got[2].RawLine != "last partial without newline" {
		t.Fatalf("line 2 = %q", got[2].RawLine)
	}
}

func TestParsersExtractSessionIDsAcrossProviders(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		parser string
		line   string
		wantID string
	}{
		{
			name:   "agy step_update conversation_id via claude_jsonl",
			parser: ParserClaudeJSONL,
			line:   `{"type":"step_update","conversation_id":"conv-agy-123","status":"running"}`,
			wantID: "conv-agy-123",
		},
		{
			name:   "agy nested step_update conversation_id via agy alias",
			parser: "agy",
			line:   `{"step_update":{"conversation_id":"conv-agy-nested-456","step":"edit"}}`,
			wantID: "conv-agy-nested-456",
		},
		{
			name:   "claude system init session_id",
			parser: ParserClaudeJSONL,
			line:   `{"type":"system","subtype":"init","session_id":"sess-claude-789","model":"claude-sonnet-4"}`,
			wantID: "sess-claude-789",
		},
		{
			name:   "claude init event session_id",
			parser: "claude",
			line:   `{"type":"init","session_id":"sess-claude-init-1"}`,
			wantID: "sess-claude-init-1",
		},
		{
			name:   "codex thread.started thread_id",
			parser: ParserCodexJSONL,
			line:   `{"type":"thread.started","thread_id":"0194f3a1-thread-codex"}`,
			wantID: "0194f3a1-thread-codex",
		},
		{
			name:   "codex nested thread.id",
			parser: "codex",
			line:   `{"type":"thread.started","thread":{"id":"thr-nested-99"}}`,
			wantID: "thr-nested-99",
		},
		{
			name:   "text parser ignores session_id",
			parser: ParserText,
			line:   `{"type":"thread.started","thread_id":"ignored"}`,
			wantID: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ev := NewLineParser(tc.parser).ParseLine(StreamStdout, tc.line)
			if ev.SessionID != tc.wantID {
				t.Fatalf("ParseLine(%q) SessionID=%q, want %q (event=%+v)", tc.line, ev.SessionID, tc.wantID, ev)
			}
		})
	}
}

func TestClaudeStreamEventsAndCodexIncrementalItems(t *testing.T) {
	t.Parallel()
	cp := NewLineParser(ParserClaudeJSONL)

	evText := cp.ParseLine(StreamStdout, `{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" world\n"}}}`)
	if evText.Kind != EventDelta || evText.Delta != " world\n" || evText.response != nil {
		t.Fatalf("unexpected claude text_delta: %+v", evText)
	}

	evThink := cp.ParseLine(StreamStdout, `{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":" checking queue"}}}`)
	if evThink.Kind != EventThinking || evThink.Delta != " checking queue" || evThink.response != nil {
		t.Fatalf("unexpected claude thinking_delta: %+v", evThink)
	}

	evTool := cp.ParseLine(StreamStdout, `{"type":"stream_event","event":{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tu_1","name":"Bash"}}}`)
	if evTool.Kind != EventToolStart || evTool.ToolName != "Bash" || evTool.Summary != "tool: Bash" || evTool.response != nil {
		t.Fatalf("unexpected claude stream tool_use: %+v", evTool)
	}

	// Ensure stream_event never overrides final result in responseAccumulator.
	acc := newResponseAccumulator(ParserClaudeJSONL, false)
	acc.observe(evText)
	acc.observe(cp.ParseLine(StreamStdout, `{"type":"result","subtype":"success","is_error":false,"result":"FINAL"}`))
	if got, err := acc.result(); err != nil || got != "FINAL" {
		t.Fatalf("responseAccumulator with stream_event = (%q, %v), want (FINAL, nil)", got, err)
	}

	// Codex incremental item.updated / reasoning / mcp_tool_call events.
	xp := NewLineParser(ParserCodexJSONL)
	evUpd := xp.ParseLine(StreamStdout, `{"type":"item.updated","item":{"type":"agent_message","text":"{\"turn_summary\":\"Hi"}}`)
	if evUpd.Kind != EventText || evUpd.Delta != `{"turn_summary":"Hi` || evUpd.response != nil {
		t.Fatalf("unexpected codex item.updated agent_message: %+v", evUpd)
	}
	evReason := xp.ParseLine(StreamStdout, `{"type":"item.updated","item":{"type":"reasoning","text":"Analyzing dependencies"}}`)
	if evReason.Kind != EventThinking || evReason.Delta != "Analyzing dependencies" || evReason.response != nil {
		t.Fatalf("unexpected codex reasoning: %+v", evReason)
	}
	evMCPStart := xp.ParseLine(StreamStdout, `{"type":"item.started","item":{"type":"mcp_tool_call","name":"sdd_search","server":"vernier"}}`)
	if evMCPStart.Kind != EventToolStart || evMCPStart.ToolName != "sdd_search" {
		t.Fatalf("unexpected codex mcp_tool_call start: %+v", evMCPStart)
	}
	evCmdUpd := xp.ParseLine(StreamStdout, `{"type":"item.updated","item":{"type":"command_execution","command":"go test ./..."}}`)
	if evCmdUpd.Kind != EventProgress || evCmdUpd.ToolName != "command_execution" {
		t.Fatalf("unexpected codex command_execution update: %+v", evCmdUpd)
	}
}
