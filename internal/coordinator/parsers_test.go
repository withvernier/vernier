package coordinator

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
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

func TestCodexOversizedCommandBoundaries(t *testing.T) {
	t.Parallel()
	const answer = `{"type":"item.completed","item":{"type":"agent_message","phase":"final_answer","text":"ok"}}`
	const done = `{"type":"turn.completed","usage":{"output_tokens":7}}`
	const start = `{"type":"item.completed","item":{"id":"item_1","type":"command_execution","command":"go test ./...","aggregated_output":"`
	output := start + strings.Repeat("x", 1<<20) + `\n{\"type\":\"agent_message\"}\n`
	for _, tc := range []struct {
		name, tail string
		valid      bool
	}{
		{"complete", `","exit_code":0,"status":"completed"}}`, true},
		{"malformed suffix", `","exit_code":0,}}`, false},
		{"duplicate event type", `"},"type":"turn.failed"}`, false},
		{"duplicate item type", `","type":"agent_message","text":"other"}}`, false},
		{"escaped duplicate type", `","\u0074ype":"agent_message"}}`, false},
	} {
		for i, position := range []string{"before answer", "after answer"} {
			t.Run(tc.name+"/"+position, func(t *testing.T) {
				lines := []string{answer, answer, done}
				lines[i] = output + tc.tail
				acc := newResponseAccumulator(ParserCodexJSONL, true)
				var events []ParsedEvent
				err := ScanStream(strings.NewReader(strings.Join(lines, "\r\n")), StreamStdout, NewLineParser(ParserCodexJSONL), DefaultMaxLineBytes, func(ev ParsedEvent) {
					events = append(events, ev)
					acc.observe(ev)
				})
				if err != nil {
					t.Fatal(err)
				}
				if len(events) != 3 || events[1-i].RawLine != answer || !events[2].Done || events[2].Usage == nil || events[2].Usage.OutputTokens != 7 {
					t.Fatalf("lost JSONL boundaries or final usage, events=%d", len(events))
				}
				const marker = " [truncated]"
				raw := events[i].RawLine
				if !strings.HasSuffix(raw, marker) || len(raw) > DefaultMaxLineBytes+len(marker) || strings.Count(acc.raw(), marker) != 1 {
					t.Fatalf("expected one bounded truncation diagnostic, raw bytes=%d", len(raw))
				}
				got, err := acc.result()
				if tc.valid && (err != nil || got != "ok") {
					t.Fatalf("answer=%q err=%v", got, err)
				}
				if !tc.valid && (err == nil || got != "") {
					t.Fatalf("unsafe command tail accepted: answer=%q err=%v", got, err)
				}
			})
		}
	}
	t.Run("read error while draining", func(t *testing.T) {
		acc := newResponseAccumulator(ParserCodexJSONL, false)
		stream := io.MultiReader(strings.NewReader(answer+"\n"+output), iotest.ErrReader(io.ErrUnexpectedEOF))
		err := ScanStream(stream, StreamStdout, NewLineParser(ParserCodexJSONL), DefaultMaxLineBytes, acc.observe)
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("scan error=%v", err)
		}
		if got, err := acc.result(); got != "" || !errors.Is(err, errResponseRead) {
			t.Fatalf("answer=%q error=%v", got, err)
		}
	})
}

func TestOversizedEnvelopeClassification(t *testing.T) {
	large := strings.Repeat("ж", 100<<10)
	for _, tc := range []struct {
		name, parser, line string
		want               EventKind
	}{
		{"late tool", ParserClaudeJSONL, `{"type":"assistant","message":{"content":[{"type":"text","text":"` + large + `"},{"type":"tool_use","name":"Read"}]}}`, EventToolStart},
		{"late type", ParserCodexJSONL, `{"item":{"aggregated_output":"` + large + `","type":"command_execution"},"type":"item.completed"}`, EventToolEnd},
		{"session", ParserCodexJSONL, `{"type":"thread.started","thread_id":"` + large + `"}`, EventProgress},
		{"invalid escape", ParserCodexJSONL, `{"type":"thread.started","detail":"` + large + `\u12x4"}`, ""},
		{"invalid utf8", ParserCodexJSONL, `{"type":"turn.started","text":"` + large + "\xff" + `"}`, ""},
		{"conflicting item", ParserCodexJSONL, `{"type":"turn.completed","item":{"type":"agent_message","phase":"final_answer","text":"` + large + `"}}`, ""},
		{"wrong type", ParserClaudeJSONL, `{"type":42,"init":{"detail":"` + large + `"}}`, ""},
		{"conflicting result", ParserClaudeJSONL, `{"type":"system","result":"` + large + `"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got ParsedEvent
			err := ScanStream(strings.NewReader(tc.line), StreamStdout, NewLineParser(tc.parser), 0, func(ev ParsedEvent) { got = ev })
			if err != nil || got.SessionID != "" || got.Delta != "" || got.response != nil {
				t.Fatalf("scan error %v or compacted content leaked", err)
			}
			if tc.want == "" {
				if got.responseErr != errResponseTruncated {
					t.Fatal("accepted ambiguous event")
				}
			} else if got.Kind != tc.want || got.responseErr != nil {
				t.Fatalf("kind %s error %v", got.Kind, got.responseErr)
			}
		})
	}
}

func TestStructuredToolEventsAcrossAgyClaudeAndCodex(t *testing.T) {
	t.Parallel()
	cp := NewLineParser(ParserClaudeJSONL)

	// agy step_update tool ACTIVE -> read, DONE -> write, ERROR -> exec with exit_code, search, plus usage.
	evRead := cp.ParseLine(StreamStdout, `{"type":"step_update","step_update":{"step_index":3,"step_type":"tool","state":"ACTIVE","tool_name":"read_file","tool_info":{"parameters":{"Path":"internal/coordinator/ledger.go"}},"usage":{"input_tokens":12000,"cache_read_tokens":8000,"thinking_tokens":120,"output_tokens":90}}}`)
	if evRead.Kind != EventToolStart || evRead.Tool == nil || evRead.Tool.Action != "read" || evRead.Tool.CallID != "step:3" || len(evRead.Tool.Paths) != 1 || evRead.Tool.Paths[0] != "internal/coordinator/ledger.go" {
		t.Fatalf("unexpected agy read step_update: %+v tool=%+v", evRead, evRead.Tool)
	}
	if evRead.Usage == nil || evRead.Usage.MessageID != "step:3" || evRead.Usage.CachedTokens != 8000 || evRead.Usage.ThinkingTokens != 120 {
		t.Fatalf("unexpected agy step_update usage: %+v", evRead.Usage)
	}

	evWrite := cp.ParseLine(StreamStdout, `{"step_update":{"step_index":4,"step_type":"tool","state":"DONE","tool_name":"edit_file","tool_info":{"parameters":{"TargetFile":"internal/coordinator/usage.go"}}}}`)
	if evWrite.Kind != EventToolEnd || evWrite.IsError || evWrite.Tool == nil || evWrite.Tool.Action != "write" || len(evWrite.Tool.Paths) != 1 || evWrite.Tool.Paths[0] != "internal/coordinator/usage.go" {
		t.Fatalf("unexpected agy write step_update: %+v tool=%+v", evWrite, evWrite.Tool)
	}

	evExec := cp.ParseLine(StreamStdout, `{"step_update":{"step_index":5,"step_type":"tool","state":"ERROR","tool_name":"run_command","tool_info":{"parameters":{"CommandLine":"go test ./..."},"exit_code":1}}}`)
	if evExec.Kind != EventToolEnd || !evExec.IsError || evExec.Tool == nil || evExec.Tool.Action != "exec" || evExec.Tool.Command != "go test ./..." || evExec.Tool.ExitCode == nil || *evExec.Tool.ExitCode != 1 {
		t.Fatalf("unexpected agy exec error step_update: %+v tool=%+v", evExec, evExec.Tool)
	}

	evSearch := cp.ParseLine(StreamStdout, `{"step_update":{"step_index":6,"step_type":"tool","state":"ACTIVE","tool_name":"grep_search","tool_info":{"parameters":{"SearchPath":"internal/coordinator"}}}}`)
	if evSearch.Tool == nil || evSearch.Tool.Action != "search" {
		t.Fatalf("unexpected agy search tool event: %+v", evSearch.Tool)
	}

	// claude assistant tool_use & user tool_result with hook deny markers.
	evClEdit := cp.ParseLine(StreamStdout, `{"type":"assistant","message":{"id":"m1","content":[{"type":"tool_use","id":"tu_10","name":"Edit","input":{"file_path":"internal/a.go"}}]}}`)
	if evClEdit.Tool == nil || evClEdit.Tool.CallID != "tu_10" || evClEdit.Tool.Action != "write" || len(evClEdit.Tool.Paths) != 1 || evClEdit.Tool.Paths[0] != "internal/a.go" {
		t.Fatalf("unexpected claude Edit tool event: %+v", evClEdit.Tool)
	}
	evClBash := cp.ParseLine(StreamStdout, `{"type":"assistant","message":{"id":"m2","content":[{"type":"tool_use","id":"tu_11","name":"Bash","input":{"command":"go test ./internal/coordinator/..."}}]}}`)
	if evClBash.Tool == nil || evClBash.Tool.Action != "exec" || evClBash.Tool.Command != "go test ./internal/coordinator/..." {
		t.Fatalf("unexpected claude Bash tool event: %+v", evClBash.Tool)
	}
	evClDeny := cp.ParseLine(StreamStdout, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu_10","is_error":true,"content":"write_scope_denied: path outside plan"}]}}`)
	if evClDeny.Kind != EventToolEnd || !evClDeny.IsError || evClDeny.Tool == nil || evClDeny.Tool.CallID != "tu_10" || !evClDeny.Tool.Denied || evClDeny.Tool.DenyCode != "write_scope_denied" {
		t.Fatalf("unexpected claude denied tool_result: %+v tool=%+v", evClDeny, evClDeny.Tool)
	}
	evClHookDeny := cp.ParseLine(StreamStdout, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu_11","is_error":true,"content":[{"type":"text","text":"операция отклонена политикой хука"}]}]}}`)
	if evClHookDeny.Tool == nil || !evClHookDeny.Tool.Denied || evClHookDeny.Tool.DenyCode != "hook_denied" {
		t.Fatalf("expected hook_denied for array content block, got %+v", evClHookDeny.Tool)
	}
	evClNormalFail := cp.ParseLine(StreamStdout, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu_12","is_error":true,"content":"FAIL internal/coordinator"}]}}`)
	if evClNormalFail.Tool == nil || evClNormalFail.Tool.Denied || !evClNormalFail.IsError {
		t.Fatalf("normal test failure must not be marked Denied: %+v", evClNormalFail.Tool)
	}

	// codex file_change & command_execution.
	xp := NewLineParser(ParserCodexJSONL)
	evFC := xp.ParseLine(StreamStdout, `{"type":"item.completed","item":{"id":"fc_1","type":"file_change","changes":[{"path":"internal/a.go","kind":"update"},{"path":"internal/b.go","kind":"add"}]}}`)
	if evFC.Kind != EventToolEnd || evFC.Tool == nil || evFC.Tool.CallID != "fc_1" || evFC.Tool.Action != "write" || len(evFC.Tool.Paths) != 2 || evFC.Tool.Paths[0] != "internal/a.go" || evFC.Tool.Paths[1] != "internal/b.go" {
		t.Fatalf("unexpected codex file_change tool event: %+v tool=%+v", evFC, evFC.Tool)
	}
	evCmd := xp.ParseLine(StreamStdout, `{"type":"item.completed","item":{"id":"cmd_1","type":"command_execution","command":"go test ./...","exit_code":2}}`)
	if evCmd.Kind != EventToolEnd || !evCmd.IsError || evCmd.Tool == nil || evCmd.Tool.CallID != "cmd_1" || evCmd.Tool.Action != "exec" || evCmd.Tool.Command != "go test ./..." || evCmd.Tool.ExitCode == nil || *evCmd.Tool.ExitCode != 2 {
		t.Fatalf("unexpected codex command_execution tool event: %+v tool=%+v", evCmd, evCmd.Tool)
	}
}

func TestClaudeParallelToolUseAndToolResultPreservedInScanStream(t *testing.T) {
	t.Parallel()
	stream := strings.Join([]string{
		`{"type":"assistant","message":{"id":"m-par-1","model":"claude-sonnet-4","usage":{"input_tokens":500,"output_tokens":90},"content":[{"type":"text","text":"reading two files"},{"type":"tool_use","id":"tu_a","name":"Read","input":{"file_path":"internal/a.go"}},{"type":"tool_use","id":"tu_b","name":"Bash","input":{"command":"go test ./internal/coordinator/..."}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu_a","is_error":false,"content":"package coordinator"},{"type":"tool_result","tool_use_id":"tu_b","is_error":true,"content":"--- FAIL: TestAlpha (0.01s)\n    alpha_test.go:19: want 2 got 1\nFAIL\tvernier/internal/coordinator\t0.04s\nexit status 1"}]}}`,
	}, "\n")

	var events []ParsedEvent
	err := ScanStream(strings.NewReader(stream), StreamStdout, NewLineParser(ParserClaudeJSONL), DefaultMaxLineBytes, func(ev ParsedEvent) {
		events = append(events, ev)
	})
	if err != nil {
		t.Fatalf("ScanStream: %v", err)
	}
	if len(events) != 4 {
		t.Fatalf("expected 4 events from 2 parallel assistant/user lines, got %d: %+v", len(events), events)
	}
	if events[0].Kind != EventToolStart || events[0].Tool == nil || events[0].Tool.CallID != "tu_a" || events[0].Usage == nil || events[0].Usage.InputTokens != 500 {
		t.Fatalf("unexpected first tool_use event: %+v", events[0])
	}
	if events[1].Kind != EventToolStart || events[1].Tool == nil || events[1].Tool.CallID != "tu_b" || events[1].Usage != nil {
		t.Fatalf("second parallel tool_use must preserve CallID without duplicating usage: %+v", events[1])
	}
	if events[2].Kind != EventToolEnd || events[2].IsError || events[2].Tool == nil || events[2].Tool.CallID != "tu_a" || events[2].Tool.FailureDigest != nil {
		t.Fatalf("unexpected first tool_result: %+v", events[2])
	}
	d := events[3].Tool.FailureDigest
	if events[3].Kind != EventToolEnd || !events[3].IsError || events[3].Tool.CallID != "tu_b" || d == nil {
		t.Fatalf("expected failure digest on failed test tool_result, got %+v tool=%+v", events[3], events[3].Tool)
	}
	if d.FailureKind != FailureKindAssertion || len(d.FailedTests) != 1 || d.FailedTests[0] != "TestAlpha" || len(d.Packages) != 1 || d.Packages[0] != "vernier/internal/coordinator" || d.ExitCode == nil || *d.ExitCode != 1 {
		t.Fatalf("unexpected failure digest: %+v", d)
	}
}

func TestFailureDigestAcrossProvidersAndTailExtraction(t *testing.T) {
	t.Parallel()
	// Codex failed test command extracts digest from aggregated_output tail.
	xp := NewLineParser(ParserCodexJSONL)
	bigPrefix := strings.Repeat("ok noise line\n", 2000)
	codexLine := `{"type":"item.completed","item":{"id":"cmd_t1","type":"command_execution","command":"go test ./internal/foo","exit_code":2,"aggregated_output":"` + strings.ReplaceAll(bigPrefix, "\n", `\n`) + `panic: runtime error: invalid memory address or nil pointer dereference\nFAIL\tvernier/internal/foo\t0.02s"}}`
	evCodex := xp.ParseLine(StreamStdout, codexLine)
	if evCodex.Tool == nil || evCodex.Tool.FailureDigest == nil {
		t.Fatalf("expected codex failure digest, got %+v", evCodex.Tool)
	}
	if evCodex.Tool.FailureDigest.FailureKind != FailureKindPanic || evCodex.Tool.FailureDigest.ExitCode == nil || *evCodex.Tool.FailureDigest.ExitCode != 2 {
		t.Fatalf("unexpected codex panic digest: %+v", evCodex.Tool.FailureDigest)
	}
	if len(evCodex.Tool.FailureDigest.ErrorAnchor) > maxFailureAnchorBytes {
		t.Fatalf("error anchor exceeds 160 bytes: %d", len(evCodex.Tool.FailureDigest.ErrorAnchor))
	}

	// Non-test command must NOT produce FailureDigest.
	evNonTest := xp.ParseLine(StreamStdout, `{"type":"item.completed","item":{"id":"cmd_nt","type":"command_execution","command":"git status","exit_code":1,"aggregated_output":"fatal: not a git repo"}}`)
	if evNonTest.Tool == nil || evNonTest.Tool.FailureDigest != nil {
		t.Fatalf("non-test command must not produce FailureDigest: %+v", evNonTest.Tool)
	}

	// Agy step_update failed test command extracts build_error digest from toolInfo.output.
	cp := NewLineParser("agy")
	cp.ParseLine(StreamStdout, `{"step_update":{"step_index":10,"step_type":"tool","state":"ACTIVE","tool_name":"run_command","tool_info":{"parameters":{"CommandLine":"go test ./internal/bar"}}}}`)
	evAgy := cp.ParseLine(StreamStdout, `{"step_update":{"step_index":10,"step_type":"tool","state":"ERROR","tool_name":"run_command","tool_info":{"exit_code":1,"output":"# vernier/internal/bar\ninternal/bar/x.go:12:4: undefined: missingSym\nFAIL\tvernier/internal/bar [build failed]"}}}`)
	if evAgy.Tool == nil || evAgy.Tool.FailureDigest == nil {
		t.Fatalf("expected agy failure digest, got %+v", evAgy.Tool)
	}
	if evAgy.Tool.FailureDigest.FailureKind != FailureKindBuildError || len(evAgy.Tool.FailureDigest.Packages) != 1 || evAgy.Tool.FailureDigest.Packages[0] != "vernier/internal/bar" {
		t.Fatalf("unexpected agy build_error digest: %+v", evAgy.Tool.FailureDigest)
	}

	// Direct ExtractTestFailureDigest checks timeout + cap of 5 failed test names + 160B anchor.
	var manyTests strings.Builder
	for i := 1; i <= 8; i++ {
		manyTests.WriteString("--- FAIL: TestCase")
		manyTests.WriteByte(byte('0' + i))
		manyTests.WriteString(" (0.00s)\n")
	}
	manyTests.WriteString("    case_test.go:10: " + strings.Repeat("long-detail-", 30) + "\n")
	dMany := ExtractTestFailureDigest(manyTests.String(), nil)
	if dMany.FailureKind != FailureKindAssertion || len(dMany.FailedTests) != 5 || len(dMany.ErrorAnchor) > maxFailureAnchorBytes {
		t.Fatalf("unexpected bounded assertion digest: %+v", dMany)
	}
	dTimeout := ExtractTestFailureDigest("panic: test timed out after 30s\nFAIL\tpkg/x", nil)
	if dTimeout.FailureKind != FailureKindTimeout {
		t.Fatalf("expected timeout failure kind, got %+v", dTimeout)
	}
}

func TestExtractGitRevertTargets(t *testing.T) {
	t.Parallel()
	cases := []struct {
		cmd  string
		want []string
	}{
		{"git restore internal/a.go internal/b.go", []string{"internal/a.go", "internal/b.go"}},
		{"git restore --source=HEAD -- internal/c.go", []string{"internal/c.go"}},
		{"git restore --staged internal/a.go", nil},
		{"git restore --staged --worktree internal/a.go", []string{"internal/a.go"}},
		{"git checkout -- internal/x.go internal/y.go", []string{"internal/x.go", "internal/y.go"}},
		{"git checkout HEAD -- internal/z.go", []string{"internal/z.go"}},
		{"git checkout -b feat/new", nil},
		{"git -C /repo reset --hard HEAD~1", []string{"."}},
		{"git reset --soft HEAD~1", nil},
		{"go test ./... && git restore a.go", []string{"a.go"}},
	}
	for _, tc := range cases {
		got := ExtractGitRevertTargets(tc.cmd)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("ExtractGitRevertTargets(%q) = %v, want %v", tc.cmd, got, tc.want)
		}
	}
}
