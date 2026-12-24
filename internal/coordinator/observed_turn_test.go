package coordinator

import "testing"

func TestObservedTurnCounterUsesCodexCompletionFrames(t *testing.T) {
	t.Parallel()
	profile := RunnerProfile{Parser: ParserCodexJSONL}
	counter := NewObservedTurnCounter(profile)
	parser := NewLineParser(profile.Parser)
	for _, tc := range []struct {
		stream StreamKind
		line   string
		want   *int
	}{
		{StreamStdout, `{"type":"session.completed","usage":{"input_tokens":10}}`, nil},
		{StreamStdout, `{"type":"turn.started","turn_id":"turn-1"}`, new(0)},
		{StreamStderr, `{"type":"turn.completed","turn_id":"turn-1"}`, new(0)},
		{StreamStdout, `{"type":"turn.completed"`, new(0)},
		{StreamStdout, `{"type":"turn.completed","thread_id":"first"}`, new(1)},
		{StreamStdout, `{"type":"turn.completed","turn_id":"turn-1","usage":{"input_tokens":10}}`, new(1)},
		{StreamStdout, `{"type":"thread.completed","usage":{"input_tokens":10}}`, new(1)},
		{StreamStdout, `{"type":"thread.started","thread_id":"second"}`, new(1)},
		{StreamStdout, `{"type":"turn.completed","turn_id":"turn-1"}`, new(2)},
		{StreamStdout, `{"type":"turn.started","turn_id":"turn-2"}`, new(2)},
		{StreamStdout, `{"type":"turn.failed","turn_id":"turn-2"}`, new(2)},
		{StreamStdout, `{"type":"turn.started"}`, new(2)},
		{StreamStdout, `{"type":"turn.completed","usage":{"input_tokens":10}}`, new(3)},
		{StreamStdout, `{"type":"turn.completed","usage":{"input_tokens":20}}`, new(3)},
		{StreamStdout, `{"type":"turn.started"}`, new(3)},
		{StreamStdout, `{"type":"turn.completed","usage":{"input_tokens":10}}`, new(4)},
	} {
		counter.Observe(parser.ParseLine(tc.stream, tc.line))
		got := counter.Snapshot()
		if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Fatalf("unexpected turn count after %s %s: %v, want %v", tc.stream, tc.line, got, tc.want)
		}
	}
}

func TestObservedTurnCounterLeavesUnsupportedStreamsUnknown(t *testing.T) {
	t.Parallel()
	for _, profile := range []RunnerProfile{
		{Parser: ParserText},
		{Parser: ParserClaudeJSONL},
		{Parser: "agy"},
		{Parser: ParserACP},
		{Parser: ParserCodexJSONL, PromptMode: PromptModeACP},
		{},
	} {
		counter := NewObservedTurnCounter(profile)
		parser := NewLineParser(profile.Parser)
		for _, line := range []string{
			`{"type":"turn.started"}`,
			`{"type":"turn.completed"}`,
			`{"type":"result","subtype":"success","num_turns":12}`,
		} {
			counter.Observe(parser.ParseLine(StreamStdout, line))
		}
		if got := counter.Snapshot(); got != nil {
			t.Fatalf("unsupported profile %+v reported %d turns", profile, *got)
		}
	}
}
