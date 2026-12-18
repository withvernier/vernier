package hook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Harness identifies one of the supported external agent harnesses.
type Harness string

const (
	HarnessAgy    Harness = "agy"
	HarnessCodex  Harness = "codex"
	HarnessClaude Harness = "claude"
	HarnessGit    Harness = "git"
)

// EventKind identifies one of the supported lifecycle or git hook events.
type EventKind string

const (
	EventSessionStart EventKind = "session_start"
	EventBeforeTurn   EventKind = "before_turn"
	EventPreTool      EventKind = "pre_tool"
	EventPostTool     EventKind = "post_tool"
	EventStop         EventKind = "stop"
	EventGitPreCommit EventKind = "pre_commit"
	EventGitPrePush   EventKind = "pre_push"
)

// HookEvent is the normalized protocol-independent representation of an incoming hook event.
type HookEvent struct {
	Harness        Harness
	Event          EventKind
	SessionID      string
	WorkDir        string
	ToolName       string
	Command        string
	ToolPayload    string
	FilePaths      []string
	ToolSucceeded  bool
	StopHookActive bool
	InvocationNum  int
}

// LifecycleResult captures the outcome of handling a single hook event.
type LifecycleResult struct {
	Allowed       bool
	Ask           bool
	BlockStop     bool
	InvocationNum int
	Reason        string
	InjectContext []string
	CoEdits       []CoEditConflict
	StopReport    *StopGateReport
}

// FormattedOutput is the protocol-specific stdout/stderr/exit-code wire output for a harness.
type FormattedOutput struct {
	ExitCode int
	Stdout   []byte
	Stderr   string
}

// ParseHarness validates and normalizes a harness name. Only agy, codex, claude and git are supported.
func ParseHarness(raw string) (Harness, error) {
	switch Harness(strings.ToLower(strings.TrimSpace(raw))) {
	case HarnessAgy:
		return HarnessAgy, nil
	case HarnessCodex:
		return HarnessCodex, nil
	case HarnessClaude:
		return HarnessClaude, nil
	case HarnessGit:
		return HarnessGit, nil
	default:
		return "", fmt.Errorf("неподдерживаемый harness %q: поддерживаются только agy, codex, claude и git", raw)
	}
}

// ParseEventKind validates and normalizes a lifecycle or git hook event kind.
func ParseEventKind(raw string) (EventKind, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(EventSessionStart), "sessionstart":
		return EventSessionStart, nil
	case string(EventBeforeTurn), "userpromptsubmit", "beforeturn":
		return EventBeforeTurn, nil
	case string(EventPreTool), "pretooluse":
		return EventPreTool, nil
	case string(EventPostTool), "posttooluse":
		return EventPostTool, nil
	case string(EventStop):
		return EventStop, nil
	case string(EventGitPreCommit):
		return EventGitPreCommit, nil
	case string(EventGitPrePush):
		return EventGitPrePush, nil
	default:
		return "", fmt.Errorf("неподдерживаемое событие хука %q: ожидается session_start, before_turn, pre_tool, post_tool, stop, pre_commit или pre_push", raw)
	}
}

// ParseInput decodes an incoming JSON hook payload for the given harness and event kind.
func ParseInput(harness Harness, event EventKind, raw []byte) (HookEvent, error) {
	h, err := ParseHarness(string(harness))
	if err != nil {
		return HookEvent{}, err
	}
	evKind, err := ParseEventKind(string(event))
	if err != nil {
		return HookEvent{}, err
	}

	ev := HookEvent{
		Harness:       h,
		Event:         evKind,
		ToolSucceeded: true,
	}

	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		if evKind == EventPreTool {
			return HookEvent{}, fmt.Errorf("пустой stdin для события %s запрещён (fail-closed)", evKind)
		}
		return ev, nil
	}

	var payload map[string]any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&payload); err != nil {
		return HookEvent{}, fmt.Errorf("некорректный JSON события хука: %w", err)
	}
	if payload == nil {
		if evKind == EventPreTool {
			return HookEvent{}, fmt.Errorf("пустой JSON-объект для события %s запрещён (fail-closed)", evKind)
		}
		return ev, nil
	}

	ev.SessionID = firstString(payload, "conversationId", "sessionId", "session_id")
	ev.WorkDir = firstString(payload, "cwd", "workDir", "work_dir", "workspaceDir", "workspace_dir")
	ev.StopHookActive = firstBool(payload, false, "continuationActive", "stopHookActive", "stop_hook_active")
	if n, ok := lookupInt(payload, "invocationNum", "invocation_num"); ok && n >= 0 {
		ev.InvocationNum = int(n)
	}

	if succeeded, ok := lookupBool(payload, "toolSucceeded", "tool_succeeded"); ok {
		ev.ToolSucceeded = succeeded
	} else if isErr, ok := lookupBool(payload, "isError", "is_error"); ok && isErr {
		ev.ToolSucceeded = false
	} else if errText := firstString(payload, "error"); errText != "" {
		ev.ToolSucceeded = false
	} else if code, ok := lookupInt(payload, "exitCode", "exit_code"); ok && code != 0 {
		ev.ToolSucceeded = false
	} else if resp := extractObject(payload, "toolResponse", "tool_response"); resp != nil {
		if isErr, ok := lookupBool(resp, "isError", "is_error", "interrupted"); ok && isErr {
			ev.ToolSucceeded = false
		} else if errText := firstString(resp, "error"); errText != "" {
			ev.ToolSucceeded = false
		} else if code, ok := lookupInt(resp, "exitCode", "exit_code"); ok && code != 0 {
			ev.ToolSucceeded = false
		}
	}

	var toolArgs map[string]any
	if tc := extractObject(payload, "toolCall", "tool_call"); tc != nil {
		if name := firstString(tc, "name", "toolName", "tool_name"); name != "" {
			ev.ToolName = name
		}
		toolArgs = extractObject(tc, "args", "arguments", "input", "toolInput", "tool_input")
	}
	if ev.ToolName == "" {
		ev.ToolName = firstString(payload, "toolName", "tool_name", "tool")
	}
	if toolArgs == nil {
		if h == HarnessAgy {
			toolArgs = extractObject(payload, "toolInput", "tool_input", "args")
		} else {
			toolArgs = extractObject(payload, "tool_input", "toolInput", "args")
		}
	}

	ev.Command = firstString(toolArgs, "CommandLine", "command", "cmd")
	if ev.Command == "" {
		ev.Command = firstString(payload, "CommandLine", "command", "cmd")
	}

	var payloadParts []string
	if parts := collectToolPayloadParts(toolArgs); len(parts) > 0 {
		payloadParts = append(payloadParts, parts...)
	}
	if parts := collectToolPayloadParts(payload); len(parts) > 0 {
		payloadParts = append(payloadParts, parts...)
	}
	ev.ToolPayload = strings.Join(dedupeStrings(payloadParts), "\n")

	paths := collectFilePaths(toolArgs)
	paths = append(paths, collectFilePaths(payload)...)
	ev.FilePaths = dedupeStrings(paths)

	return ev, nil
}

func firstString(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return ""
}

func lookupBool(m map[string]any, keys ...string) (bool, bool) {
	if m == nil {
		return false, false
	}
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if b, ok := v.(bool); ok {
				return b, true
			}
		}
	}
	return false, false
}

func firstBool(m map[string]any, def bool, keys ...string) bool {
	if b, ok := lookupBool(m, keys...); ok {
		return b
	}
	return def
}

func lookupInt(m map[string]any, keys ...string) (int64, bool) {
	if m == nil {
		return 0, false
	}
	for _, k := range keys {
		v, ok := m[k]
		if !ok {
			continue
		}
		switch n := v.(type) {
		case json.Number:
			if i, err := n.Int64(); err == nil {
				return i, true
			}
		case float64:
			return int64(n), true
		}
	}
	return 0, false
}

func extractObject(m map[string]any, keys ...string) map[string]any {
	if m == nil {
		return nil
	}
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch obj := v.(type) {
		case map[string]any:
			return obj
		case string:
			trimmed := strings.TrimSpace(obj)
			if strings.HasPrefix(trimmed, "{") {
				var parsed map[string]any
				dec := json.NewDecoder(strings.NewReader(trimmed))
				dec.UseNumber()
				if err := dec.Decode(&parsed); err == nil && parsed != nil {
					return parsed
				}
			}
		}
	}
	return nil
}

func collectToolPayloadParts(m map[string]any) []string {
	if m == nil {
		return nil
	}
	var out []string
	stringKeys := []string{
		"content", "Content", "CodeContent",
		"new_string", "newString", "new_source", "newSource",
		"replacement", "Replacement", "ReplacementContent",
		"patch", "Patch", "diff", "Diff",
		"code", "text", "body", "Body", "lines", "Lines", "data", "Data",
	}
	for _, k := range stringKeys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
	}
	nestedSliceKeys := []string{"edits", "Edits", "ReplacementChunks", "chunks"}
	for _, k := range nestedSliceKeys {
		v, ok := m[k]
		if !ok {
			continue
		}
		items, ok := v.([]any)
		if !ok {
			continue
		}
		for _, item := range items {
			obj, ok := item.(map[string]any)
			if !ok {
				continue
			}
			out = append(out, collectToolPayloadParts(obj)...)
		}
	}
	return out
}

func collectFilePaths(m map[string]any) []string {
	if m == nil {
		return nil
	}
	var out []string
	singleKeys := []string{
		"path", "file_path", "filePath", "filepath", "notebook_path", "notebookPath",
		"target_file", "targetFile", "TargetFile", "AbsolutePath", "Path", "old_path", "new_path",
		"file", "File", "filename", "fileName",
		"source", "destination", "dest",
	}
	for _, k := range singleKeys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					out = append(out, trimmed)
				}
			}
		}
	}
	sliceKeys := []string{"paths", "file_paths", "filePaths", "files"}
	for _, k := range sliceKeys {
		v, ok := m[k]
		if !ok {
			continue
		}
		items, ok := v.([]any)
		if !ok {
			continue
		}
		for _, item := range items {
			if s, ok := item.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					out = append(out, trimmed)
				}
			}
		}
	}
	for _, k := range []string{"edits", "Edits"} {
		items, ok := m[k].([]any)
		if !ok {
			continue
		}
		for _, item := range items {
			if obj, ok := item.(map[string]any); ok {
				out = append(out, collectFilePaths(obj)...)
			}
		}
	}
	return out
}

func dedupeStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || slices.Contains(out, s) {
			continue
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
