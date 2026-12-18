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
