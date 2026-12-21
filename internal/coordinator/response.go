package coordinator

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	errResponseRead      = errors.New("runner stream read failed")
	errResponseMalformed = errors.New("runner emitted malformed JSONL")
	errResponseTruncated = errors.New("runner stdout exceeded the line limit")
	errResponseMissing   = errors.New("runner completed without a final response")
	errResponseFailed    = errors.New("runner reported a failed response")
)

// Structured streams carry diagnostics and tool output alongside the answer.
// Only the parser can identify a response, including an explicitly empty one.
type responseAccumulator struct {
	plain, capture, clipped bool
	stdout                  strings.Builder
	answer                  string
	err                     error
}

func newResponseAccumulator(parser string, capture bool) *responseAccumulator {
	_, plain := NewLineParser(parser).(textLineParser)
	return &responseAccumulator{plain: plain, capture: capture || plain}
}

func (a *responseAccumulator) observe(ev ParsedEvent) {
	if ev.Stream != StreamStdout {
		return
	}
	if a.capture && !a.clipped {
		// Chief retains diagnostics independently of the final answer. For
		// plain text, the capture itself is the answer and cannot be clipped.
		if a.stdout.Len()+len(ev.RawLine)+1 > maxCaptureBytes {
			a.clipped = true
			a.stdout.WriteString("[truncated]\n")
			if a.plain {
				a.err = errResponseTruncated
			}
		} else {
			a.stdout.WriteString(ev.RawLine)
			a.stdout.WriteByte('\n')
		}
	}
	if ev.responseErr != nil {
		a.err = ev.responseErr
	}
	if a.err != nil || a.plain {
		return
	}
	switch {
	case ev.Kind == EventError:
		a.err = errResponseFailed
	case ev.response != nil:
		a.answer = *ev.response
	case ev.Kind == EventToolStart:
		a.answer = ""
	}
}

func (a *responseAccumulator) raw() string { return strings.TrimSpace(a.stdout.String()) }

func (a *responseAccumulator) result() (string, error) {
	if a.err != nil {
		return "", a.err
	}
	text := a.answer
	if a.plain {
		text = a.raw()
	}
	if strings.TrimSpace(text) == "" {
		return "", errResponseMissing
	}
	return text, nil
}

const (
	maxCaptureBytes   = 1 << 20
	maxEnvelopeString = 128
)

// eventEnvelope keeps JSON structure and short strings only. Even Decoder.Token
// buffers a complete string, so shrink bulk output before decoding. Validate
// escapes in discarded bytes and never classify an event from its prefix.
type eventEnvelope struct {
	data                     []byte
	pending                  [utf8.UTFMax]byte
	n, start, hex            int
	quoted, escaped, invalid bool
}

func (e *eventEnvelope) feed(p []byte) {
	for _, b := range p {
		// Excess structure (many short fields) is ambiguous. Drain to LF.
		if e.invalid || len(e.data) >= DefaultMaxLineBytes {
			e.invalid = true
			return
		}
		if b >= utf8.RuneSelf || e.n != 0 {
			e.pending[e.n] = b
			e.n++
			if !utf8.FullRune(e.pending[:e.n]) {
				continue
			}
			if !utf8.Valid(e.pending[:e.n]) || !e.quoted || e.escaped || e.hex > 0 {
				e.invalid = true
				return
			}
			if len(e.data)-e.start < maxEnvelopeString {
				e.data = append(e.data, e.pending[:e.n]...)
			}
			e.n = 0
			continue
		}
		if !e.quoted {
			e.data = append(e.data, b)
			if b == '"' {
				e.start, e.quoted = len(e.data), true
			}
			continue
		}
		switch {
		case e.hex > 0:
			e.invalid = !strings.ContainsRune("0123456789abcdefABCDEF", rune(b))
			e.hex--
		case e.escaped:
			e.escaped = false
			if b == 'u' {
				e.hex = 4
			} else {
				e.invalid = !strings.ContainsRune(`"\/bfnrt`, rune(b))
			}
		case b == '\\':
			e.escaped = true
		case b == '"':
			// A placeholder can never equal a recognised discriminator.
			if len(e.data)-e.start >= maxEnvelopeString {
				e.data = append(e.data[:e.start], "[truncated]"...)
			}
			e.quoted = false
		case b < 0x20:
			e.invalid = true
		}
		if len(e.data)-e.start < maxEnvelopeString {
			e.data = append(e.data, b)
		}
	}
}

// Reject duplicate keys (including escaped aliases) before applying the
// provider's normal parser, which would otherwise silently keep the last type.
func uniqueJSONValue(d *json.Decoder, depth int) bool {
	tok, err := d.Token()
	if err != nil || depth > 64 {
		return false
	}
	if tok != json.Delim('{') && tok != json.Delim('[') {
		return true
	}
	var seen map[string]bool
	if tok == json.Delim('{') {
		seen = make(map[string]bool)
	}
	for d.More() {
		if seen != nil {
			key, err := d.Token()
			name, ok := key.(string)
			if err != nil || !ok || seen[name] {
				return false
			}
			seen[name] = true
		}
		if !uniqueJSONValue(d, depth+1) {
			return false
		}
	}
	_, err = d.Token()
	return err == nil
}

func (e *eventEnvelope) event(parser LineParser, stream StreamKind, raw string) ParsedEvent {
	ev := ParsedEvent{Timestamp: time.Now().UTC(), Stream: stream, Kind: EventText,
		RawLine: raw, Summary: "[truncated]", responseErr: errResponseTruncated}
	switch parser.(type) {
	case codexJSONLParser, claudeJSONLParser:
	default:
		ev = parser.ParseLine(stream, raw)
		ev.responseErr = errResponseTruncated
		return ev
	}
	if e.invalid || e.n != 0 || e.quoted || !json.Valid(e.data) || !uniqueJSONValue(json.NewDecoder(bytes.NewReader(e.data)), 0) {
		return ev
	}
	var obj map[string]any
	if json.Unmarshal(e.data, &obj) != nil || obj == nil {
		return ev
	}
	_, result := obj["result"]
	if result || obj["error"] != nil || boolField(obj, "is_error") {
		return ev
	}
	parsed := parser.ParseLine(stream, string(e.data))
	if !isServiceEvent(parser, obj, parsed) {
		return ev
	}
	// Do not propagate placeholder IDs, deltas or usage from the compact
	// representation. Preserve tool metadata (ToolName, ExitCode, IsError,
	// non-truncated Command/Paths/CallID) for oversized command_execution and
	// tool_result frames.
	ev.Kind, ev.Done, ev.IsError = parsed.Kind, parsed.Done, parsed.IsError
	if parsed.ToolName != "" && parsed.ToolName != "[truncated]" {
		ev.ToolName = parsed.ToolName
	}
	if parsed.Tool != nil {
		ev.Tool = sanitizeTruncatedToolEvent(parsed.Tool)
	}
	ev.responseErr = nil
	return ev
}

func sanitizeTruncatedToolEvent(src *ToolEvent) *ToolEvent {
	if src == nil {
		return nil
	}
	out := &ToolEvent{
		Action: src.Action,
		Denied: src.Denied,
	}
	if src.CallID != "" && src.CallID != "[truncated]" {
		out.CallID = src.CallID
	}
	if src.ToolName != "" && src.ToolName != "[truncated]" {
		out.ToolName = src.ToolName
	}
	if src.Command != "" && src.Command != "[truncated]" {
		out.Command = src.Command
	}
	if src.DenyCode != "" && src.DenyCode != "[truncated]" {
		out.DenyCode = src.DenyCode
	}
	for _, p := range src.Paths {
		if p != "" && p != "[truncated]" {
			out.Paths = append(out.Paths, p)
		}
	}
	if src.ExitCode != nil {
		code := *src.ExitCode
		out.ExitCode = &code
	}
	return out
}

func isServiceEvent(parser LineParser, obj map[string]any, ev ParsedEvent) bool {
	if ev.response != nil || ev.responseErr != nil || ev.Kind == EventError {
		return false
	}
	kind, explicit := obj["type"].(string)
	if _, present := obj["type"]; present && (!explicit || kind == "") {
		return false
	}
	_, hasItem := obj["item"]
	switch parser.(type) {
	case codexJSONLParser:
		switch kind {
		case "turn.started", "thread.started", "turn.completed", "thread.completed", "session.completed":
			return !hasItem
		case "item.started", "item.updated", "item.completed":
			item := mapField(obj, "item")
			switch stringField(item, "type") {
			case "reasoning", "command_execution", "mcp_tool_call", "file_change", "tool_call":
				return true
			case "agent_message", "assistant_message":
				return stringField(item, "phase") == "commentary"
			}
		}
	case claudeJSONLParser:
		if hasItem {
			return false
		}
		switch kind {
		case "user":
			return ev.Kind == EventToolEnd
		case "assistant":
			return ev.Kind == EventToolStart
		case "stream_event":
			return ev.Kind == EventToolStart || ev.Kind == EventDelta || ev.Kind == EventThinking
		case "system", "init", "step_update":
			return true
		case "":
			return mapField(obj, "init") != nil || mapField(obj, "step_update") != nil
		}
	}
	return false
}
