package coordinator

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const (
	// DefaultMaxLineBytes bounds a single parsed stdout/stderr line to prevent OOM on giant output.
	DefaultMaxLineBytes = 64 * 1024
	maxSummaryRunes     = 500
)

// StreamKind identifies whether a line came from child stdout or stderr.
type StreamKind string

const (
	StreamStdout StreamKind = "stdout"
	StreamStderr StreamKind = "stderr"
)

// EventKind classifies a parsed agent output event.
type EventKind string

const (
	EventText      EventKind = "text"
	EventDelta     EventKind = "delta"
	EventThinking  EventKind = "thinking"
	EventToolStart EventKind = "tool_start"
	EventToolEnd   EventKind = "tool_end"
	EventProgress  EventKind = "progress"
	EventResult    EventKind = "result"
	EventUsage     EventKind = "usage"
	EventError     EventKind = "error"
)

// TokenUsage captures reported token and cost metrics from structured CLI output.
type TokenUsage struct {
	InputTokens         int64   `json:"input_tokens,omitempty"`
	OutputTokens        int64   `json:"output_tokens,omitempty"`
	CachedTokens        int64   `json:"cached_tokens,omitempty"`
	CacheCreationTokens int64   `json:"cache_creation_tokens,omitempty"`
	ThinkingTokens      int64   `json:"thinking_tokens,omitempty"`
	StepInputTokens     int64   `json:"step_input_tokens,omitempty"`
	CostUSD             float64 `json:"cost_usd,omitempty"`
	Cumulative          bool    `json:"cumulative,omitempty"`
	MessageID           string  `json:"message_id,omitempty"`
	Model               string  `json:"model,omitempty"`
}

// ToolEvent carries normalized structured metadata for a tool invocation or result.
type ToolEvent struct {
	CallID        string             `json:"call_id,omitempty"`
	Action        string             `json:"action,omitempty"` // "read" | "write" | "exec" | "search" | "other"
	ToolName      string             `json:"tool_name,omitempty"`
	Paths         []string           `json:"paths,omitempty"`
	Command       string             `json:"command,omitempty"`
	ExitCode      *int               `json:"exit_code,omitempty"`
	Denied        bool               `json:"denied,omitempty"`
	DenyCode      string             `json:"deny_code,omitempty"`
	FailureDigest *TestFailureDigest `json:"failure_digest,omitempty"`
}

// ParsedEvent is a normalized event extracted from a single stdout/stderr line.
type ParsedEvent struct {
	Timestamp time.Time   `json:"timestamp"`
	Stream    StreamKind  `json:"stream"`
	Kind      EventKind   `json:"kind"`
	Summary   string      `json:"summary"`
	Delta     string      `json:"delta,omitempty"`
	ToolName  string      `json:"tool_name,omitempty"`
	SessionID string      `json:"session_id,omitempty"`
	Model     string      `json:"model,omitempty"`
	RawLine   string      `json:"raw_line,omitempty"`
	IsError   bool        `json:"is_error,omitempty"`
	Done      bool        `json:"done,omitempty"`
	Usage     *TokenUsage `json:"usage,omitempty"`
	Tool      *ToolEvent  `json:"tool,omitempty"`

	response    *string
	responseErr error
}

// LineParser converts a single CLI output line into a structured ParsedEvent.
type LineParser interface {
	ParseLine(stream StreamKind, line string) ParsedEvent
}

type multiEventLineParser interface {
	ParseLineMulti(stream StreamKind, line string) []ParsedEvent
}

// ParseLineEvents parses one line into one or more normalized events,
// preserving parallel tool_use and tool_result blocks when supported by parser.
func ParseLineEvents(parser LineParser, stream StreamKind, line string) []ParsedEvent {
	if parser == nil {
		parser = textLineParser{}
	}
	if mp, ok := parser.(multiEventLineParser); ok {
		if evs := mp.ParseLineMulti(stream, line); len(evs) > 0 {
			return evs
		}
	}
	return []ParsedEvent{parser.ParseLine(stream, line)}
}

// NewLineParser returns the parser matching a RunnerProfile.Parser or profile ID.
func NewLineParser(name string) LineParser {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case ParserCodexJSONL, "codex":
		return codexJSONLParser{}
	case ParserClaudeJSONL, "claude", "agy":
		return claudeJSONLParser{state: newClaudeParserState()}
	default:
		return textLineParser{}
	}
}

// ScanStream reads bounded lines from r and emits parsed events without failing on huge lines.
func ScanStream(r io.Reader, stream StreamKind, parser LineParser, maxLineBytes int, onEvent func(ParsedEvent)) error {
	if r == nil {
		return nil
	}
	if parser == nil {
		parser = textLineParser{}
	}
	if maxLineBytes <= 0 {
		maxLineBytes = DefaultMaxLineBytes
	}
	br := bufio.NewReaderSize(r, min(maxLineBytes, 32*1024))
	for {
		line, overflow, err := readBoundedLine(br, maxLineBytes)
		if len(line) > 0 || overflow != nil {
			cleaned := strings.TrimRight(line, "\r\n")
			if overflow != nil {
				ev := overflow.event(parser, stream, cleaned+" [truncated]")
				if onEvent != nil {
					onEvent(ev)
				}
			} else if onEvent != nil {
				for _, ev := range ParseLineEvents(parser, stream, cleaned) {
					onEvent(ev)
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			if onEvent != nil {
				onEvent(ParsedEvent{Stream: stream, Kind: EventError, IsError: true, Timestamp: time.Now().UTC(), Summary: errResponseRead.Error(), responseErr: errResponseRead})
			}
			return err
		}
	}
}

func readBoundedLine(br *bufio.Reader, limit int) (string, *eventEnvelope, error) {
	var buf bytes.Buffer
	var overflow *eventEnvelope
	for {
		frag, err := br.ReadSlice('\n')
		if overflow == nil {
			n := min(len(frag), limit-buf.Len())
			buf.Write(frag[:n])
			frag = frag[n:]
			if len(frag) != 0 {
				overflow = &eventEnvelope{}
				overflow.feed(buf.Bytes())
			}
		}
		if overflow != nil {
			overflow.feed(frag)
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return buf.String(), overflow, err
		}
	}
}

type textLineParser struct{}

func (textLineParser) ParseLine(stream StreamKind, line string) ParsedEvent {
	now := time.Now().UTC()
	trimmed := strings.TrimSpace(line)
	ev := ParsedEvent{
		Timestamp: now,
		Stream:    stream,
		Kind:      EventText,
		Summary:   truncateSummary(trimmed),
		RawLine:   line,
	}
	if looksLikeErrorLine(stream, trimmed) {
		ev.Kind = EventError
		ev.IsError = true
	}
	return ev
}

func looksLikeErrorLine(stream StreamKind, trimmed string) bool {
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	for _, marker := range []string{"panic:", "fatal:", "error:", "traceback (most recent call last)"} {
		if strings.HasPrefix(lower, marker) || strings.Contains(lower, " "+marker) {
			return true
		}
	}
	if stream == StreamStderr {
		for _, marker := range []string{"permission denied", "command not found", "authentication failed", "rate limit"} {
			if strings.Contains(lower, marker) {
				return true
			}
		}
	}
	return false
}

type codexJSONLParser struct{}

func (codexJSONLParser) ParseLine(stream StreamKind, line string) ParsedEvent {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "{") {
		return textLineParser{}.ParseLine(stream, line)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil || obj == nil {
		ev := textLineParser{}.ParseLine(stream, line)
		ev.responseErr = errResponseMalformed
		return ev
	}
	evType := strings.ToLower(stringField(obj, "type"))
	if evType == "" {
		return textLineParser{}.ParseLine(stream, line)
	}
	ev := ParsedEvent{
		Timestamp: time.Now().UTC(),
		Stream:    stream,
		Kind:      EventProgress,
		SessionID: extractSessionID(obj),
		Model:     extractEventModel(obj),
		RawLine:   line,
	}
	switch evType {
	case "thread.started", "turn.started":
		ev.Summary = evType
	case "turn.completed":
		ev.Kind = EventResult
		ev.Done = true
		ev.Usage = extractTokenUsage(obj)
		if ev.Usage != nil {
			ev.Usage.MessageID = firstNonEmpty(stringField(obj, "turn_id"), stringField(obj, "id"))
			ev.Usage.Cumulative = false
			ev.Usage.Model = firstNonEmpty(ev.Usage.Model, ev.Model)
		}
		ev.Summary = formatUsageSummary("turn.completed", ev.Usage)
	case "thread.completed", "session.completed":
		ev.Kind = EventResult
		ev.Done = true
		ev.Usage = extractTokenUsage(obj)
		if ev.Usage != nil {
			ev.Usage.Cumulative = true
			ev.Usage.Model = firstNonEmpty(ev.Usage.Model, ev.Model)
		}
		ev.Summary = formatUsageSummary(evType, ev.Usage)
	case "turn.failed", "error":
		ev.Kind = EventError
		ev.IsError = true
		ev.Summary = truncateSummary(extractErrorMessage(obj, evType))
	case "item.started", "item.updated", "item.completed":
		parseCodexItemEvent(&ev, evType, obj)
	default:
		ev.Kind = EventProgress
		ev.Summary = truncateSummary(firstNonEmpty(stringField(obj, "message"), stringField(obj, "text"), evType))
	}
	return ev
}

func parseCodexItemEvent(ev *ParsedEvent, evType string, obj map[string]any) {
	item := mapField(obj, "item")
	itemType := strings.ToLower(stringField(item, "type"))
	switch itemType {
	case "agent_message", "assistant_message", "reasoning":
		rawText := firstNonEmptyRaw(rawStringField(item, "text"), rawStringField(item, "content"))
		text := firstNonEmpty(stringField(item, "text"), stringField(item, "content"))
		ev.Delta = rawText
		ev.Summary = truncateSummary(firstNonEmpty(text, itemType))
		if itemType == "reasoning" {
			ev.Kind = EventThinking
			return
		}
		if phase := stringField(item, "phase"); evType == "item.completed" && (phase == "" || phase == "final_answer") {
			ev.response = &text
		}
		ev.Kind = EventText
	case "command_execution", "mcp_tool_call", "file_change", "tool_call":
		parseCodexToolItem(ev, evType, itemType, item)
	default:
		ev.Kind = EventProgress
		ev.Summary = truncateSummary(firstNonEmpty(stringField(item, "text"), itemType, evType))
	}
}

type claudeJSONLParser struct {
	state *claudeParserState
}

func (p claudeJSONLParser) ParseLine(stream StreamKind, line string) ParsedEvent {
	evs := p.ParseLineMulti(stream, line)
	if len(evs) == 0 {
		return textLineParser{}.ParseLine(stream, line)
	}
	return evs[0]
}

func (p claudeJSONLParser) ParseLineMulti(stream StreamKind, line string) []ParsedEvent {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "{") {
		return []ParsedEvent{textLineParser{}.ParseLine(stream, line)}
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil || obj == nil {
		ev := textLineParser{}.ParseLine(stream, line)
		ev.responseErr = errResponseMalformed
		return []ParsedEvent{ev}
	}
	evType := strings.ToLower(stringField(obj, "type"))
	if evType == "" {
		switch {
		case mapField(obj, "step_update") != nil:
			evType = "step_update"
		case mapField(obj, "init") != nil:
			evType = "init"
		case mapField(obj, "result") != nil:
			evType = "result"
		default:
			return []ParsedEvent{textLineParser{}.ParseLine(stream, line)}
		}
	}
	ev := ParsedEvent{
		Timestamp: time.Now().UTC(),
		Stream:    stream,
		Kind:      EventProgress,
		SessionID: extractSessionID(obj),
		RawLine:   line,
	}
	switch evType {
	case "system":
		subtype := stringField(obj, "subtype")
		model := stringField(obj, "model")
		ev.Model = model
		ev.Summary = truncateSummary(strings.TrimSpace(fmt.Sprintf("system:%s %s", subtype, model)))
	case "init":
		model := firstNonEmpty(stringField(obj, "model"), stringField(mapField(obj, "init"), "model"))
		ev.Model = model
		ev.Summary = truncateSummary(strings.TrimSpace(fmt.Sprintf("init %s", model)))
	case "step_update":
		parseAgyStepUpdate(&ev, obj, p.state)
	case "stream_event":
		parseClaudeStreamEvent(&ev, obj)
	case "assistant":
		return parseClaudeAssistantEvents(ev, obj, p.state)
	case "user":
		return parseClaudeUserEvents(ev, obj, p.state)
	case "result":
		resObj := mapField(obj, "result")
		ev.Done = true
		ev.Model = firstNonEmpty(extractEventModel(obj), extractEventModel(resObj))
		ev.Usage = extractTokenUsage(obj)
		if ev.Usage == nil && resObj != nil {
			ev.Usage = extractTokenUsage(resObj)
		}
		if ev.Usage != nil {
			ev.Usage.Cumulative = true
			ev.Usage.Model = firstNonEmpty(ev.Usage.Model, ev.Model)
		}
		if boolField(obj, "is_error") || strings.EqualFold(stringField(obj, "subtype"), "error") || boolField(resObj, "is_error") || strings.EqualFold(stringField(resObj, "status"), "error") {
			ev.Kind = EventError
			ev.IsError = true
			ev.Summary = truncateSummary(extractErrorMessage(obj, "claude result error"))
		} else {
			ev.Kind = EventResult
			text := firstNonEmpty(stringField(obj, "result"), stringField(resObj, "response"))
			ev.response = &text
			ev.Summary = truncateSummary(firstNonEmpty(text, formatUsageSummary("result", ev.Usage)))
		}
	case "error":
		ev.Kind = EventError
		ev.IsError = true
		ev.Summary = truncateSummary(extractErrorMessage(obj, "claude error"))
	default:
		ev.Summary = truncateSummary(firstNonEmpty(stringField(obj, "message"), evType))
	}
	return []ParsedEvent{ev}
}

func extractSessionID(obj map[string]any) string {
	if obj == nil {
		return ""
	}
	if id := firstNonEmpty(
		stringField(obj, "conversation_id"),
		stringField(obj, "conversationId"),
		stringField(obj, "session_id"),
		stringField(obj, "sessionId"),
		stringField(obj, "thread_id"),
		stringField(obj, "threadId"),
	); id != "" {
		return id
	}
	if step := mapField(obj, "step_update"); step != nil {
		if id := firstNonEmpty(
			stringField(step, "conversation_id"),
			stringField(step, "conversationId"),
			stringField(step, "session_id"),
			stringField(step, "sessionId"),
		); id != "" {
			return id
		}
	}
	if initObj := mapField(obj, "init"); initObj != nil {
		if id := firstNonEmpty(
			stringField(initObj, "session_id"),
			stringField(initObj, "sessionId"),
			stringField(initObj, "conversation_id"),
		); id != "" {
			return id
		}
	}
	if resObj := mapField(obj, "result"); resObj != nil {
		if id := firstNonEmpty(
			stringField(resObj, "conversation_id"),
			stringField(resObj, "conversationId"),
			stringField(resObj, "session_id"),
			stringField(resObj, "sessionId"),
		); id != "" {
			return id
		}
	}
	if thread := mapField(obj, "thread"); thread != nil {
		if id := firstNonEmpty(
			stringField(thread, "thread_id"),
			stringField(thread, "id"),
		); id != "" {
			return id
		}
	}
	return ""
}

func formatUsageSummary(prefix string, u *TokenUsage) string {
	if u == nil {
		return prefix
	}
	if u.CostUSD > 0 {
		return fmt.Sprintf("%s (in=%d out=%d cost=$%.4f)", prefix, u.InputTokens, u.OutputTokens, u.CostUSD)
	}
	return fmt.Sprintf("%s (in=%d out=%d)", prefix, u.InputTokens, u.OutputTokens)
}

func extractErrorMessage(obj map[string]any, fallback string) string {
	if errObj := mapField(obj, "error"); errObj != nil {
		if msg := stringField(errObj, "message"); msg != "" {
			return msg
		}
	}
	return firstNonEmpty(stringField(obj, "error"), stringField(obj, "message"), stringField(obj, "result"), fallback)
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if s, ok := m[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func mapField(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	sub, _ := m[key].(map[string]any)
	return sub
}

func sliceField(m map[string]any, key string) []any {
	if m == nil {
		return nil
	}
	s, _ := m[key].([]any)
	return s
}

func boolField(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	b, _ := m[key].(bool)
	return b
}

func intField(m map[string]any, key string) (int64, bool) {
	if m == nil {
		return 0, false
	}
	switch v := m[key].(type) {
	case float64:
		return int64(v), true
	case int64:
		return v, true
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	default:
		return 0, false
	}
}

func floatField(m map[string]any, keys ...string) (float64, bool) {
	if m == nil {
		return 0, false
	}
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return v, true
		case json.Number:
			f, err := v.Float64()
			if err == nil {
				return f, true
			}
		}
	}
	return 0, false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func truncateSummary(s string) string {
	runes := []rune(s)
	if len(runes) <= maxSummaryRunes {
		return s
	}
	return string(runes[:maxSummaryRunes]) + "..."
}
