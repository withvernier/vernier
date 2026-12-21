package coordinator

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChiefCodexCompletedResponse(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "replay")
	summary := strings.Repeat("ответ", 300)
	want := "```vrn-actions\n" + `{"turn_summary":"` + summary + `","action_cards":[]}` + "\n```"
	msg, _ := json.Marshal(map[string]any{"type": "item.completed", "item": map[string]string{"type": "agent_message", "text": want}})
	stream := `#!/bin/sh
cat <<'END'
{"type":"thread.started","thread_id":"thread-1"}
{"type":"turn.started"}
{"type":"item.completed","item":{"type":"agent_message","phase":"commentary","text":"working"}}
` + string(msg) + `
{"type":"item.completed","item":{"type":"reasoning","text":"internal"}}
{"type":"turn.completed","usage":{"input_tokens":10,"output_tokens":5}}
END
`
	if err := os.WriteFile(script, []byte(stream), 0700); err != nil {
		t.Fatal(err)
	}
	res, err := (ChiefCLIExecutor{}).ExecuteTurn(context.Background(), ChiefExecRequest{Profile: RunnerProfile{Binary: script, Parser: ParserCodexJSONL, PromptMode: PromptModeStdin}, WorkDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	out, err := ParseChiefTurnOutput(res.Output)
	if err != nil || out.TurnSummary != summary || res.Usage.OutputTokens != 5 || res.SessionID != "thread-1" || !strings.Contains(res.RawOutput, "turn.completed") {
		t.Fatalf("invalid result session=%q length=%d err=%v", res.SessionID, len(res.Output), err)
	}
}

func TestResponseStreams(t *testing.T) {
	const answer = `{"type":"item.completed","item":{"type":"agent_message","text":"ok"}}`
	for _, tc := range []struct {
		name, parser, stdout, want string
		err                        error
	}{
		{"plain", ParserText, "first\nsecond", "first\nsecond", nil},
		{"claude", ParserClaudeJSONL, `{"type":"result","result":"ok"}`, "ok", nil},
		{"agy", ParserClaudeJSONL, `{"result":{"response":"ok","status":"OK"}}`, "ok", nil},
		{"stderr-only", ParserCodexJSONL, "", "", errResponseMissing},
		{"usage-only", ParserCodexJSONL, `{"type":"turn.completed"}`, "", errResponseMissing},
		{"commentary", ParserCodexJSONL, `{"type":"item.completed","item":{"type":"agent_message","phase":"commentary","text":"intermediate"}}`, "", errResponseMissing},
		{"partial", ParserCodexJSONL, `{"type":"item.updated","item":{"type":"agent_message","text":"partial"}}`, "", errResponseMissing},
		{"no-raw-fallback", ParserCodexJSONL, `{"turn_summary":"untrusted","action_cards":[]}`, "", errResponseMissing},
		{"malformed", ParserCodexJSONL, answer + "\n{bad", "", errResponseMalformed},
		{"tool failure followed by answer", ParserClaudeJSONL, `{"type":"user","message":{"content":[{"type":"tool_result","is_error":true}]}}
{"type":"result","result":"ok"}`, "ok", nil},
		{"truncated", ParserCodexJSONL, answer + "\n" + strings.Repeat("x", 257), "", errResponseTruncated},
		{"invalidated", ParserCodexJSONL, answer + "\n" + `{"type":"item.started","item":{"type":"command_execution"}}`, "", errResponseMissing},
		{"error", ParserClaudeJSONL, `{"type":"result","is_error":true,"result":"failed"}`, "", errResponseFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newResponseAccumulator(tc.parser, false)
			parser := NewLineParser(tc.parser)
			if err := ScanStream(strings.NewReader(tc.stdout), StreamStdout, parser, 256, a.observe); err != nil {
				t.Fatal(err)
			}
			a.observe(parser.ParseLine(StreamStderr, answer))
			got, err := a.result()
			if got != tc.want || err != tc.err {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}

func TestIntakePreservesStructuredAnswer(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "replay")
	want := strings.Repeat("x", 1200)
	msg := `{"type":"item.completed","item":{"type":"agent_message","text":"` + want + `"}}`
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat <<'EOF2'\n"+msg+"\n{\"type\":\"turn.completed\"}\nEOF2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p := BuildZeroToolProfile("replay", RunnerProfile{Binary: script, Parser: ParserCodexJSONL})
	got, err := (ZeroToolCLIExecutor{}).Execute(context.Background(), p, "sample")
	if err != nil || got != want {
		t.Fatalf("length=%d err=%v", len(got), err)
	}
}

func TestResponseOversizedEvents(t *testing.T) {
	large := strings.Repeat("x", 80<<10)
	for _, tc := range []struct{ parser, tool, final string }{
		{ParserCodexJSONL,
			`{"type":"item.completed","item":{"type":"command_execution","command":"ls","aggregated_output":"` + large + `","exit_code":0}}`,
			`{"type":"item.completed","item":{"type":"agent_message","phase":"final_answer","text":%s}}`},
		{ParserClaudeJSONL,
			`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"call_1","content":"` + large + `"}]}}`,
			`{"type":"result","subtype":"success","result":%s}`},
	} {
		answer := func(s string) string {
			data, _ := json.Marshal(s)
			return strings.Replace(tc.final, "%s", string(data), 1)
		}
		good := answer("ready")
		for _, test := range []struct {
			name, stream, want string
			err                error
		}{
			{"before", tc.tool + "\n" + good, "ready", nil},
			{"after", good + "\n" + tc.tool, "ready", nil},
			{"tool-only", tc.tool, "", errResponseMissing},
			{"final", good + "\n" + answer(large), "", errResponseTruncated},
			{"unknown", `{"type":"unknown","data":"` + large + `"}` + "\n" + good, "", errResponseTruncated},
			{"damaged-tool", good + "\n" + strings.TrimSuffix(tc.tool, "}"), "", errResponseTruncated},
		} {
			t.Run(tc.parser+"/"+test.name, func(t *testing.T) {
				a := newResponseAccumulator(tc.parser, true)
				if err := ScanStream(strings.NewReader(test.stream), StreamStdout, NewLineParser(tc.parser), 0, a.observe); err != nil {
					t.Fatal(err)
				}
				if got, err := a.result(); got != test.want || err != test.err {
					t.Fatalf("got length=%d err=%v, want %q err=%v", len(got), err, test.want, test.err)
				}
				if raw := a.raw(); !strings.Contains(raw, "[truncated]") || len(raw) >= len(large) {
					t.Fatalf("expected bounded truncation diagnostic, raw length=%d", len(raw))
				}
			})
		}
	}
}

func TestChiefAndIntakeOversizedEvents(t *testing.T) {
	const actions = "```vrn-actions\n" + `{"turn_summary":"готово","silent":true,"action_cards":[]}` + "\n```"
	const extract = `{"chunk_index":0,"intent":"status_update","claims":[],"risk_signals":[],"entities":[]}`
	large := strings.Repeat("x", 80<<10)
	replay := func(t *testing.T, parser, stream string) RunnerProfile {
		t.Helper()
		script := filepath.Join(t.TempDir(), "replay")
		if err := os.WriteFile(script, []byte("#!/bin/sh\ncat <<'EOF2'\n"+stream+"\nEOF2\n"), 0700); err != nil {
			t.Fatal(err)
		}
		return RunnerProfile{Binary: script, Parser: parser, PromptMode: PromptModeStdin}
	}
	t.Run("chief", func(t *testing.T) {
		data, _ := json.Marshal(actions)
		answer := `{"type":"result","result":` + string(data) + `}`
		tool := `{"type":"user","message":{"content":[{"type":"tool_result","content":"` + large + `"}]}}`
		profile := replay(t, ParserClaudeJSONL, answer+"\n"+tool)
		res, err := (ChiefCLIExecutor{}).ExecuteTurn(t.Context(), ChiefExecRequest{Profile: profile, WorkDir: t.TempDir()})
		if err != nil || res.Output != actions || !strings.Contains(res.RawOutput, "[truncated]") {
			t.Fatalf("Chief output length=%d err=%v", len(res.Output), err)
		}
		if out, err := ParseChiefTurnOutput(res.Output); err != nil || !out.Silent || out.TurnSummary != "готово" {
			t.Fatalf("invalid vrn-actions: %+v, %v", out, err)
		}
	})
	t.Run("intake", func(t *testing.T) {
		answer := func(body string) string {
			data, _ := json.Marshal(body)
			return `{"type":"item.completed","item":{"type":"agent_message","text":` + string(data) + `}}`
		}
		tool := `{"type":"item.completed","item":{"type":"command_execution","aggregated_output":"` + large + `"}}`
		run := func(stream string) (string, error) {
			p := BuildZeroToolProfile("codex", replay(t, ParserCodexJSONL, stream))
			return (ZeroToolCLIExecutor{}).Execute(t.Context(), p, "sample")
		}
		got, err := run(tool + "\n" + answer(extract))
		if err != nil || got != extract {
			t.Fatalf("Intake output length=%d err=%v", len(got), err)
		}
		if _, err := ParseStrictChunkExtract(got, 0, 6); err != nil {
			t.Fatal(err)
		}
		got, err = run(answer(actions) + "\n" + tool)
		if err != nil || got != actions {
			t.Fatalf("lost structured answer: length=%d err=%v", len(got), err)
		}
		if _, err := ParseStrictChunkExtract(got, 0, 6); err == nil {
			t.Fatal("Intake accepted Chief actions as a chunk")
		}
		start := `{"type":"item.started","item":{"type":"command_execution","command":"` + large + `"}}`
		got, err = run(start + "\n" + tool + "\n" + answer(extract))
		if _, blocked := err.(*IntakeValidationError); !blocked || got != "" {
			t.Fatalf("Intake allowed tool start: length=%d err=%v", len(got), err)
		}
	})
}

func TestResponseCaptureLimit(t *testing.T) {
	const limit = 1 << 20
	const answer = `{"type":"item.completed","item":{"type":"agent_message","text":"ready"}}`
	line := `{"type":"turn.started","detail":"` + strings.Repeat("x", 32<<10) + `"}` + "\n"
	stream := strings.Repeat(line, 2*limit/len(line)) + answer
	for _, tc := range []struct {
		parser, want string
		err          error
	}{
		{ParserCodexJSONL, "ready", nil},
		{ParserText, "", errResponseTruncated},
	} {
		t.Run(tc.parser, func(t *testing.T) {
			a := newResponseAccumulator(tc.parser, true)
			if err := ScanStream(strings.NewReader(stream), StreamStdout, NewLineParser(tc.parser), 0, a.observe); err != nil {
				t.Fatal(err)
			}
			if got, err := a.result(); got != tc.want || err != tc.err {
				t.Fatalf("got length=%d err=%v, want %q err=%v", len(got), err, tc.want, tc.err)
			}
			const marker = "[truncated]"
			if raw := a.raw(); len(raw) > limit+len(marker) || !strings.HasSuffix(raw, marker) || strings.Count(raw, marker) != 1 {
				t.Fatalf("expected one terminal truncation marker, raw bytes=%d", len(raw))
			}
		})
	}
}

func TestOversizedEnvelopePreservesToolMetadata(t *testing.T) {
	t.Parallel()
	large := strings.Repeat("y", 80<<10)

	// Codex oversized failed command_execution preserves ToolName, Command, CallID, ExitCode, and IsError.
	codexFail := `{"type":"item.completed","item":{"id":"cmd_big","type":"command_execution","command":"go test ./...","aggregated_output":"` + large + `","exit_code":1,"status":"failed"}}`
	var evCodex ParsedEvent
	if err := ScanStream(strings.NewReader(codexFail), StreamStdout, NewLineParser(ParserCodexJSONL), DefaultMaxLineBytes, func(ev ParsedEvent) {
		evCodex = ev
	}); err != nil {
		t.Fatalf("ScanStream codex: %v", err)
	}
	if evCodex.Kind != EventToolEnd || !evCodex.IsError || evCodex.ToolName != "command_execution" || evCodex.responseErr != nil {
		t.Fatalf("unexpected oversized codex event: %+v", evCodex)
	}
	if evCodex.Tool == nil || evCodex.Tool.CallID != "cmd_big" || evCodex.Tool.Command != "go test ./..." || evCodex.Tool.ExitCode == nil || *evCodex.Tool.ExitCode != 1 {
		t.Fatalf("oversized codex tool metadata lost: %+v", evCodex.Tool)
	}

	// Claude oversized error tool_result preserves CallID and IsError without propagating truncated content.
	claudeFail := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu_big","is_error":true,"content":"` + large + `"}]}}`
	var evClaude ParsedEvent
	if err := ScanStream(strings.NewReader(claudeFail), StreamStdout, NewLineParser(ParserClaudeJSONL), DefaultMaxLineBytes, func(ev ParsedEvent) {
		evClaude = ev
	}); err != nil {
		t.Fatalf("ScanStream claude: %v", err)
	}
	if evClaude.Kind != EventToolEnd || !evClaude.IsError || evClaude.responseErr != nil {
		t.Fatalf("unexpected oversized claude tool_result: %+v", evClaude)
	}
	if evClaude.Tool == nil || evClaude.Tool.CallID != "tu_big" {
		t.Fatalf("oversized claude tool_result lost CallID: %+v", evClaude.Tool)
	}
}
