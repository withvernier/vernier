package coord

import (
	"encoding/json"
	"strings"
	"testing"
	"vernier/internal/coordinator"
)

func TestChiefStreamPropagatesToolUseIDAcrossParallelToolsB20(t *testing.T) {
	messages := []string{
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a","name":"Read","input":{"file_path":"first.txt"}},{"type":"tool_use","id":"b","name":"Edit","input":{"file_path":"second.txt"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a","is_error":false,"content":"first ok"}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"b","is_error":true,"content":"second failed"}]}}`,
	}

	cases := []struct {
		name  string
		order []int
	}{
		{name: "first-then-second", order: []int{0, 1, 2}},
		{name: "second-then-first", order: []int{0, 2, 1}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := NewChiefTurnStreamHub()
			_, _, ch, unsub := h.Subscribe(0)
			defer unsub()
			h.BeginTurn(8, 2, "claude", nil)

			parser := coordinator.NewLineParser("claude")
			for _, idx := range tc.order {
				for _, ev := range coordinator.ParseLineEvents(parser, coordinator.StreamStdout, messages[idx]) {
					h.ObserveEvent(8, ev)
				}
			}

			var live []ChiefStreamEvent
			for len(ch) > 0 {
				live = append(live, <-ch)
			}
			_, replay, _, stop := h.Subscribe(8)
			stop()

			for label, stream := range map[string][]ChiefStreamEvent{"live": live, "replay": replay} {
				starts := make(map[string]ChiefStreamEvent)
				ends := make(map[string]ChiefStreamEvent)
				for _, ev := range stream {
					if ev.Type != "step" {
						continue
					}
					switch ev.Kind {
					case "tool_start":
						starts[ev.ToolUseID] = ev
					case "tool_end":
						ends[ev.ToolUseID] = ev
					}
				}
				if got := starts["a"]; got.ToolName != "Read" || got.ToolUseID != "a" {
					t.Fatalf("%s: unexpected Read tool_start: %+v", label, got)
				}
				if got := starts["b"]; got.ToolName != "Edit" || got.ToolUseID != "b" {
					t.Fatalf("%s: unexpected Edit tool_start: %+v", label, got)
				}
				if got := ends["a"]; got.ToolName != "Read" || got.ToolUseID != "a" || got.IsError || got.Summary != "first ok" {
					t.Fatalf("%s: unexpected Read tool_end: %+v", label, got)
				}
				if got := ends["b"]; got.ToolName != "Edit" || got.ToolUseID != "b" || !got.IsError || got.Summary != "second failed" {
					t.Fatalf("%s: unexpected Edit tool_end: %+v", label, got)
				}

				raw, err := json.Marshal(ends["b"])
				if err != nil {
					t.Fatalf("%s: marshal tool_end: %v", label, err)
				}
				if !strings.Contains(string(raw), `"tool_use_id":"b"`) {
					t.Fatalf("%s: JSON missing tool_use_id: %s", label, raw)
				}
			}
		})
	}
}

func TestChiefStreamPropagatesToolUseIDForDuplicateToolNamesAndOrphanEnd(t *testing.T) {
	h := NewChiefTurnStreamHub()
	h.BeginTurn(9, 1, "claude", nil)

	h.ObserveEvent(9, coordinator.ParsedEvent{
		Kind:     coordinator.EventToolStart,
		ToolName: "Read",
		Summary:  "tool: Read",
		Tool:     &coordinator.ToolEvent{CallID: "call-1", ToolName: "Read"},
	})
	h.ObserveEvent(9, coordinator.ParsedEvent{
		Kind:     coordinator.EventToolStart,
		ToolName: "Read",
		Summary:  "tool: Read",
		Tool:     &coordinator.ToolEvent{CallID: "call-2", ToolName: "Read"},
	})
	h.ObserveEvent(9, coordinator.ParsedEvent{
		Kind:    coordinator.EventToolEnd,
		Summary: "read 1 ok",
		Tool:    &coordinator.ToolEvent{CallID: "call-1"},
	})
	h.ObserveEvent(9, coordinator.ParsedEvent{
		Kind:    coordinator.EventToolEnd,
		IsError: true,
		Summary: "read 2 failed",
		Tool:    &coordinator.ToolEvent{CallID: "call-2"},
	})
	h.ObserveEvent(9, coordinator.ParsedEvent{
		Kind:    coordinator.EventToolEnd,
		IsError: true,
		Summary: "orphan failure",
		Tool:    &coordinator.ToolEvent{CallID: "orphan-9"},
	})

	_, replay, _, stop := h.Subscribe(9)
	stop()

	var toolEnds []ChiefStreamEvent
	for _, ev := range replay {
		if ev.Type == "step" && ev.Kind == "tool_end" {
			toolEnds = append(toolEnds, ev)
		}
	}
	if len(toolEnds) != 3 {
		t.Fatalf("expected 3 tool_end events, got %d: %+v", len(toolEnds), toolEnds)
	}
	if toolEnds[0].ToolUseID != "call-1" || toolEnds[0].ToolName != "Read" || toolEnds[0].IsError {
		t.Fatalf("unexpected first tool_end: %+v", toolEnds[0])
	}
	if toolEnds[1].ToolUseID != "call-2" || toolEnds[1].ToolName != "Read" || !toolEnds[1].IsError {
		t.Fatalf("unexpected second tool_end: %+v", toolEnds[1])
	}
	if toolEnds[2].ToolUseID != "orphan-9" || toolEnds[2].ToolName != "" || !toolEnds[2].IsError {
		t.Fatalf("unexpected orphan tool_end: %+v", toolEnds[2])
	}
}

// simulateReducerStreamText mirrors chief-stream-reducer.ts reconnect text_delta handling.
func simulateReducerStreamText(events []ChiefStreamEvent) string {
	var lastSeq int64
	var replaying bool
	var text string
	seenTurn := false
	for _, ev := range events {
		if ev.Type == "connected" {
			replaying = seenTurn && ev.TurnID > 0
			continue
		}
		if ev.Seq > 0 && ev.Seq <= lastSeq {
			continue
		}
		if ev.Seq > 0 {
			lastSeq = ev.Seq
		}
		seenTurn = true
		if ev.Type == "turn_start" {
			text = ""
		} else if ev.Type == "text_delta" && ev.Delta != "" {
			if replaying && text != "" && strings.HasPrefix(ev.Delta, text) {
				text = ev.Delta
			} else {
				text += ev.Delta
			}
		}
		replaying = false
	}
	return text
}

func TestChiefStreamReconnectTextDeltaCoalescingAcrossProgressB14(t *testing.T) {
	t.Run("progress between deltas coalesces into single cumulative text_delta", func(t *testing.T) {
		h := NewChiefTurnStreamHub()
		_, _, ch, unsub := h.Subscribe(0)
		defer unsub()

		h.BeginTurn(8, 2, "demo", nil)
		events := []coordinator.ParsedEvent{
			{Kind: coordinator.EventDelta, Delta: `{"turn_summary":"a`},
			{Kind: coordinator.EventProgress, Summary: "Updating draft"},
			{Kind: coordinator.EventDelta, Delta: "b"},
			{Kind: coordinator.EventDelta, Delta: "c"},
		}
		for _, ev := range events {
			h.ObserveEvent(8, ev)
		}

		var live []ChiefStreamEvent
		for len(ch) > 0 {
			live = append(live, <-ch)
		}
		turnID, replay, _, stop := h.Subscribe(0)
		stop()

		// Replay must have strictly increasing seq and exactly one coalesced text_delta("abc").
		var textDeltas []ChiefStreamEvent
		var prevSeq int64
		for _, ev := range replay {
			if ev.Seq <= prevSeq {
				t.Fatalf("replay seq not strictly increasing: prev=%d cur=%d replay=%+v", prevSeq, ev.Seq, replay)
			}
			prevSeq = ev.Seq
			if ev.Type == "text_delta" {
				textDeltas = append(textDeltas, ev)
			}
		}
		if len(textDeltas) != 1 || textDeltas[0].Delta != "abc" || textDeltas[0].Seq != 5 {
			t.Fatalf("expected single coalesced text_delta(\"abc\", seq=5), got %+v (replay=%+v)", textDeltas, replay)
		}

		// Live stream produces "abc".
		direct := simulateReducerStreamText(live)
		if direct != "abc" {
			t.Fatalf("direct streamed text = %q, want %q", direct, "abc")
		}

		// Client received A, progress, B (seq 1..4) and reconnects to receive replay -> must stay "abc", not "abbc".
		reconnectedSeq := append([]ChiefStreamEvent{}, live[:4]...)
		reconnectedSeq = append(reconnectedSeq, ChiefStreamEvent{Type: "connected", TurnID: turnID})
		reconnectedSeq = append(reconnectedSeq, replay...)
		got := simulateReducerStreamText(reconnectedSeq)
		if got != "abc" {
			t.Fatalf("reconnected streamed text = %q, want %q (replay=%+v)", got, "abc", replay)
		}
	})

	t.Run("contiguous single group matches reducer reconnect test", func(t *testing.T) {
		h := NewChiefTurnStreamHub()
		_, _, ch, unsub := h.Subscribe(0)
		defer unsub()

		h.BeginTurn(7, 1, "demo", nil)
		h.ObserveEvent(7, coordinator.ParsedEvent{Kind: coordinator.EventDelta, Delta: `{"turn_summary":"Plan:`})
		h.ObserveEvent(7, coordinator.ParsedEvent{Kind: coordinator.EventDelta, Delta: ` run checks`})

		var live []ChiefStreamEvent
		for len(ch) > 0 {
			live = append(live, <-ch)
		}
		turnID, replay, _, stop := h.Subscribe(7)
		stop()

		// Client saw turn_start + "Plan:", then reconnects.
		seq := append([]ChiefStreamEvent{}, live[:2]...)
		seq = append(seq, ChiefStreamEvent{Type: "connected", TurnID: turnID})
		seq = append(seq, replay...)
		if got := simulateReducerStreamText(seq); got != "Plan: run checks" {
			t.Fatalf("reconnected contiguous text = %q, want %q", got, "Plan: run checks")
		}
	})

	t.Run("replay preserves cumulative text_delta under high progress volume and keeps adjacent thinking separate", func(t *testing.T) {
		h := NewChiefTurnStreamHub()
		h.BeginTurn(11, 1, "demo", nil)
		h.ObserveEvent(11, coordinator.ParsedEvent{Kind: coordinator.EventThinking, Delta: "Think 1"})
		h.ObserveEvent(11, coordinator.ParsedEvent{Kind: coordinator.EventDelta, Delta: `{"turn_summary":"head `})
		for i := 0; i < chiefStreamMaxReplayEvents+10; i++ {
			h.ObserveEvent(11, coordinator.ParsedEvent{Kind: coordinator.EventProgress, Summary: "step"})
		}
		h.ObserveEvent(11, coordinator.ParsedEvent{Kind: coordinator.EventThinking, Delta: "Think 2"})
		h.ObserveEvent(11, coordinator.ParsedEvent{Kind: coordinator.EventDelta, Delta: "tail"})

		h.mu.Lock()
		rec := h.turns[11]
		if len(rec.replay) > chiefStreamMaxReplayEvents || rec.replayBytes > chiefStreamMaxReplayBytes {
			t.Fatalf("replay bounds exceeded: len=%d bytes=%d", len(rec.replay), rec.replayBytes)
		}
		var expectedBytes int
		for _, ev := range rec.replay {
			expectedBytes += estimateChiefStreamEventBytes(ev)
		}
		if rec.replayBytes != expectedBytes {
			t.Fatalf("replayBytes mismatch: got=%d want=%d", rec.replayBytes, expectedBytes)
		}
		h.mu.Unlock()

		_, replay, _, stop := h.Subscribe(11)
		stop()

		var textDeltas []string
		for _, ev := range replay {
			if ev.Type == "text_delta" {
				textDeltas = append(textDeltas, ev.Delta)
			}
		}
		if len(textDeltas) != 1 || textDeltas[0] != "head tail" {
			t.Fatalf("expected cumulative text_delta \"head tail\", got %+v", textDeltas)
		}
	})
}
