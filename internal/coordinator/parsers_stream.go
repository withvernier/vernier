package coordinator

import "strings"

func parseClaudeStreamEvent(ev *ParsedEvent, obj map[string]any) {
	event := mapField(obj, "event")
	innerType := strings.ToLower(stringField(event, "type"))
	switch innerType {
	case "content_block_delta":
		delta := mapField(event, "delta")
		switch strings.ToLower(stringField(delta, "type")) {
		case "text_delta":
			ev.Kind = EventDelta
			ev.Delta = rawStringField(delta, "text")
			ev.Summary = truncateSummary(ev.Delta)
			return
		case "thinking_delta":
			ev.Kind = EventThinking
			ev.Delta = rawStringField(delta, "thinking")
			ev.Summary = truncateSummary(ev.Delta)
			return
		}
	case "content_block_start":
		cb := mapField(event, "content_block")
		if strings.EqualFold(stringField(cb, "type"), "tool_use") {
			ev.Kind = EventToolStart
			ev.ToolName = stringField(cb, "name")
			ev.Summary = truncateSummary("tool: " + firstNonEmpty(ev.ToolName, "unknown"))
			return
		}
	case "message_start":
		msg := mapField(event, "message")
		ev.Model = firstNonEmpty(stringField(msg, "model"), stringField(obj, "model"))
		ev.Usage = extractTokenUsage(msg)
		if ev.Usage != nil {
			ev.Usage.MessageID = stringField(msg, "id")
			ev.Usage.Cumulative = false
			ev.Usage.Model = firstNonEmpty(ev.Usage.Model, ev.Model)
		}
	}
	ev.Kind = EventProgress
	ev.Summary = truncateSummary(firstNonEmpty(innerType, "stream_event"))
}

func parseClaudeAssistantEvent(ev *ParsedEvent, obj map[string]any) {
	msg := mapField(obj, "message")
	ev.Model = firstNonEmpty(stringField(msg, "model"), stringField(obj, "model"))
	ev.Usage = extractTokenUsage(msg)
	if ev.Usage != nil {
		ev.Usage.MessageID = stringField(msg, "id")
		ev.Usage.Cumulative = false
		ev.Usage.Model = firstNonEmpty(ev.Usage.Model, ev.Model)
	}
	blocks := sliceField(msg, "content")
	var texts, rawTexts []string
	for _, b := range blocks {
		bm, ok := b.(map[string]any)
		if !ok {
			continue
		}
		switch strings.ToLower(stringField(bm, "type")) {
		case "tool_use":
			ev.Kind = EventToolStart
			ev.ToolName = stringField(bm, "name")
			ev.Summary = truncateSummary("tool: " + firstNonEmpty(ev.ToolName, "unknown"))
			return
		case "text":
			if t := rawStringField(bm, "text"); t != "" {
				rawTexts = append(rawTexts, t)
				if trimmed := strings.TrimSpace(t); trimmed != "" {
					texts = append(texts, trimmed)
				}
			}
		}
	}
	ev.Kind = EventText
	ev.Delta = strings.Join(rawTexts, "")
	ev.Summary = truncateSummary(firstNonEmpty(strings.Join(texts, " "), "assistant"))
}

func parseClaudeUserEvent(ev *ParsedEvent, obj map[string]any) {
	msg := mapField(obj, "message")
	for _, b := range sliceField(msg, "content") {
		bm, ok := b.(map[string]any)
		if !ok {
			continue
		}
		if strings.EqualFold(stringField(bm, "type"), "tool_result") {
			ev.Kind = EventToolEnd
			ev.IsError = boolField(bm, "is_error")
			ev.Summary = truncateSummary(firstNonEmpty(stringField(bm, "content"), "tool_result"))
			return
		}
	}
	ev.Kind = EventProgress
	ev.Summary = "user"
}

func rawStringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}

func firstNonEmptyRaw(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
