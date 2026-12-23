package coordinator

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"
	"sync"

	"vernier/internal/coordinator/acp"
)

type acpCallKey struct{ session, id string }

type acpObservedCall struct {
	input                    acp.SessionUpdateDetail
	started, ended, recorded bool
}

type acpPermissionKey struct {
	call acpCallKey
	tool [sha256.Size]byte
}

type acpCallEvidence struct {
	root      string
	onRawLine func(StreamKind, string)
	onEvent   func(ParsedEvent)

	mu    sync.Mutex
	calls map[acpCallKey]*acpObservedCall
	// Result observations share a session window and never enter the
	// Gatekeeper instance used to authorize permission requests.
	sessions map[string]*acp.Gatekeeper

	permissionMu sync.Mutex
	permissions  map[acpPermissionKey]string
}

func newACPCallEvidence(opts StartProcessOptions) *acpCallEvidence {
	return &acpCallEvidence{
		root: opts.WorkDir, onRawLine: opts.OnRawLine, onEvent: opts.OnEvent,
		calls: make(map[acpCallKey]*acpObservedCall), sessions: make(map[string]*acp.Gatekeeper),
		permissions: make(map[acpPermissionKey]string),
	}
}

func (e *acpCallEvidence) emit(ev ParsedEvent) {
	if e.onEvent != nil {
		e.onEvent(ev)
	}
}

// Deduplicate requests for the same call and tool payload. A changed payload
// must pass Gatekeeper again, even if the agent reused a call ID.
func (e *acpCallEvidence) permissionHandler(gk *acp.Gatekeeper) acp.PermissionHandler {
	return func(ctx context.Context, req acp.PermissionRequest) (acp.PermissionResponse, error) {
		if req.ToolCall == nil || strings.TrimSpace(req.ToolCall.ToolCallID) == "" {
			return gk.PermissionHandler()(ctx, req)
		}
		key := acpCallKey{strings.TrimSpace(req.SessionID), strings.TrimSpace(req.ToolCall.ToolCallID)}
		tool := *req.ToolCall
		tool.ToolCallID, tool.Status = key.id, ""
		payload, err := json.Marshal(tool)
		if err != nil {
			return gk.PermissionHandler()(ctx, req)
		}
		permission := acpPermissionKey{key, sha256.Sum256(payload)}
		e.permissionMu.Lock()
		defer e.permissionMu.Unlock()
		kind, seen := e.permissions[permission]
		if !seen {
			e.mu.Lock()
			call := e.call(key)
			if !call.ended {
				call.merge(acp.SessionUpdateDetail{
					Title: tool.Title, Kind: tool.Kind, Locations: tool.Locations, RawInput: tool.RawInput,
				})
			}
			e.mu.Unlock()
			kind = gk.EvaluatePermission(req).Kind
			e.permissions[permission] = kind
		}
		for _, opt := range req.Options {
			if strings.EqualFold(strings.TrimSpace(opt.Kind), kind) && strings.TrimSpace(opt.OptionID) != "" {
				return acp.SelectedPermission(opt.OptionID), nil
			}
		}
		return acp.CancelledPermission(), nil
	}
}

func (e *acpCallEvidence) call(key acpCallKey) *acpObservedCall {
	call := e.calls[key]
	if call == nil {
		call = &acpObservedCall{input: acp.SessionUpdateDetail{ToolCallID: key.id}}
		e.calls[key] = call
	}
	return call
}

func (e *acpCallEvidence) onDecision(entry acp.AuditEntry) {
	ev := gatekeeperDecisionEvent(entry)
	key := acpCallKey{ev.SessionID, strings.TrimSpace(entry.ToolCallID)}
	if key.id != "" {
		e.mu.Lock()
		call := e.call(key)
		if !call.ended {
			if entry.ToolKind != "" {
				call.input.Kind = entry.ToolKind
			}
			if !entry.Allowed {
				e.record(key.session, call, ev.Tool, "rejected:"+entry.Reason)
				call.end()
			}
		}
		e.mu.Unlock()
	}
	if e.onRawLine != nil {
		e.onRawLine(StreamStderr, ev.Summary)
	}
	e.emit(ev)
}

func (call *acpObservedCall) merge(detail acp.SessionUpdateDetail) {
	call.input.Title = firstNonEmpty(detail.Title, call.input.Title)
	if detail.Kind != "" && (detail.Kind != "other" || call.input.Kind == "") {
		call.input.Kind = detail.Kind
	}
	call.input.Locations = appendACPLocations(call.input.Locations, detail.Locations)
	var patch map[string]json.RawMessage
	if json.Unmarshal(detail.RawInput, &patch) != nil || len(patch) == 0 {
		return
	}
	current := make(map[string]json.RawMessage)
	_ = json.Unmarshal(call.input.RawInput, &current)
	for name, value := range patch {
		if string(value) != "null" {
			current[name] = value
		}
	}
	call.input.RawInput, _ = json.Marshal(current)
}

func appendACPLocations(locations, more []acp.ToolCallLocation) []acp.ToolCallLocation {
	for _, loc := range more {
		if !slices.Contains(locations, loc) {
			locations = append(locations, loc)
		}
	}
	return locations
}

func (call *acpObservedCall) end() {
	call.ended = true
	call.input = acp.SessionUpdateDetail{}
}

func (e *acpCallEvidence) observeUpdate(ev *ParsedEvent, detail acp.SessionUpdateDetail, raw json.RawMessage) bool {
	key := acpCallKey{ev.SessionID, strings.TrimSpace(detail.ToolCallID)}
	e.mu.Lock()
	defer e.mu.Unlock()
	call := &acpObservedCall{}
	if key.id != "" {
		call = e.call(key)
	}
	if call.ended {
		return false
	}
	call.merge(detail)
	result := decodeACPResult(raw)
	call.input.Locations = appendACPLocations(call.input.Locations, result.edits)

	status := strings.ToLower(strings.TrimSpace(detail.Status))
	switch status {
	case "completed", "done", "success":
		ev.Kind = EventToolEnd
	case "failed", "error", "cancelled", "canceled", "rejected":
		ev.Kind, ev.IsError = EventToolEnd, true
	default:
		if strings.EqualFold(strings.TrimSpace(detail.SessionUpdate), "tool_call") {
			if call.started && len(result.edits) == 0 {
				return false
			}
			if !call.started {
				call.started = true
				ev.Kind = EventToolStart
			}
		}
	}
	ev.Tool = buildACPToolEvent(call.input, status)
	ev.ToolName = ev.Tool.ToolName
	ev.Summary = truncateSummary(firstNonEmpty(detail.Title, status, call.input.Title, call.input.Kind, key.id, detail.SessionUpdate))
	if ev.Kind == EventToolEnd {
		outcome := result.outcome(ev, status)
		if key.id != "" {
			e.record(key.session, call, ev.Tool, outcome)
			call.end()
		}
	} else if key.id != "" && ev.Tool.Action == "write" && len(result.edits) > 0 {
		e.record(key.session, call, ev.Tool, "success")
	}
	return true
}

func (e *acpCallEvidence) record(session string, call *acpObservedCall, tool *ToolEvent, outcome string) {
	if call.recorded {
		return
	}
	call.recorded = true
	observer := e.sessions[session]
	if observer == nil {
		observer = acp.NewGatekeeper(acp.DefaultGatekeeperPolicy(e.root))
		e.sessions[session] = observer
	}
	var loop acp.LoopStatus
	switch tool.Action {
	case "exec":
		var input map[string]any
		_ = json.Unmarshal(call.input.RawInput, &input)
		rawInput, _ := json.Marshal(map[string]string{
			"command": tool.Command, "cwd": firstNonEmpty(stringField(input, "cwd"), stringField(input, "workdir"), stringField(input, "dir")),
		})
		loop = observer.RecordExecutionOutcome(acp.PermissionToolCall{Kind: "execute", RawInput: rawInput}, outcome)
	default:
		paths := slices.Clone(tool.Paths)
		slices.Sort(paths)
		var target string
		if len(paths) > 0 {
			key, _ := json.Marshal(paths)
			target = string(key)
		}
		if tool.Action == "read" && outcome == "success" && target != "" {
			// Read ranges belong to the target when the result proves the read completed.
			key, _ := json.Marshal([]any{paths, call.input.Locations, call.input.RawInput})
			target = string(key)
		}
		class := tool.Action
		if loopKind := strings.ToLower(strings.TrimSpace(call.input.Kind)); loopKind == "fetch" || loopKind == "think" {
			class = loopKind
		}
		loop = observer.LoopDetector().Record(class, target, outcome)
	}
	if loop.Pattern != "" {
		tool.Loop = &ToolLoop{Detected: true, Reason: string(loop.Pattern)}
	}
}

type acpResultEvidence struct {
	exitCode *int
	output   string
	sources  []map[string]any
	edits    []acp.ToolCallLocation
}

func decodeACPResult(raw json.RawMessage) acpResultEvidence {
	var update map[string]any
	_ = json.Unmarshal(raw, &update)
	result := mapField(update, "rawOutput")
	sources := []map[string]any{result, update}
	var evidence acpResultEvidence
	var output []string
	for _, source := range sources {
		for _, key := range []string{"exitCode", "exit_code"} {
			if value, ok := source[key].(float64); evidence.exitCode == nil && ok && value == float64(int(value)) {
				code := int(value)
				evidence.exitCode = &code
			}
		}
		for _, key := range []string{"stderr", "stdout", "output", "aggregated_output"} {
			if text := rawStringField(source, key); text != "" {
				output = append(output, text)
			}
		}
	}
	if text := rawStringField(update, "rawOutput"); text != "" {
		output = append(output, text)
	}
	for _, block := range sliceField(update, "content") {
		item, _ := block.(map[string]any)
		switch stringField(item, "type") {
		case "content":
			content := mapField(item, "content")
			if stringField(content, "type") == "text" {
				output = append(output, rawStringField(content, "text"))
			}
		case "diff":
			if path := stringField(item, "path"); path != "" && rawStringField(item, "newText") != rawStringField(item, "oldText") {
				evidence.edits = append(evidence.edits, acp.ToolCallLocation{Path: path})
			}
		}
	}
	evidence.output, evidence.sources = strings.Join(output, "\n"), sources
	return evidence
}

func (r acpResultEvidence) outcome(ev *ParsedEvent, status string) string {
	ev.Tool.ExitCode = r.exitCode
	if r.exitCode != nil && *r.exitCode != 0 {
		ev.IsError = true
	}
	switch {
	case ev.Tool.Denied:
		return "rejected:" + ev.Tool.DenyCode
	case !ev.IsError:
		return "success"
	case status == "cancelled" || status == "canceled" || ev.Tool.Action != "exec":
		return "unknown"
	}
	ev.classifyToolFailure(r.output, r.sources...)
	if failure := ev.Tool.Failure; failure != nil {
		return "env_blocked:" + string(failure.Kind)
	}
	var diagnostics []string
	for _, source := range r.sources {
		errorObj := mapField(source, "error")
		diagnostics = append(diagnostics, rawStringField(errorObj, "message"), rawStringField(source, "error"))
	}
	diagnostics = append(diagnostics, r.output)
	output := strings.Join(diagnostics, "\n")
	if IsTestCommand(ev.Tool.Command) {
		digest := ExtractTestFailureDigest(output, r.exitCode)
		if digest.FailureKind != FailureKindExitNonZero || len(digest.FailedTests) > 0 {
			ev.Tool.FailureDigest = digest
			names := slices.Clone(digest.FailedTests)
			slices.Sort(names)
			signature := firstNonEmpty(strings.Join(names, ","), digest.ErrorAnchor)
			return "test_failed:" + digest.FailureKind + ":" + signature
		}
	}
	for line := range strings.SplitSeq(sliceTailUTF8(output, maxFailureTailBytes), "\n") {
		diagnostic := strings.TrimSpace(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(line)), "error:"))
		for _, prefix := range []string{"env_blocked:", "test_failed:"} {
			if detail, ok := strings.CutPrefix(diagnostic, prefix); ok && strings.TrimSpace(detail) != "" {
				return prefix + formatAnchor(detail)
			}
		}
		for _, marker := range []string{"no space left on device", "read-only file system", "temporary failure in name resolution", "network is unreachable"} {
			if diagnostic == marker || strings.HasSuffix(diagnostic, ": "+marker) {
				return "env_blocked:" + marker
			}
		}
	}
	return "unknown"
}

func (loop ToolLoop) Pattern() acp.LoopPattern {
	switch pattern := acp.LoopPattern(loop.Reason); pattern {
	case acp.LoopPatternRead, acp.LoopPatternTestFlake, acp.LoopPatternEnvBlocked, acp.LoopPatternScopeBounce:
		return pattern
	default:
		return ""
	}
}

func (loop ToolLoop) RemediationCode() acp.LoopRemediationCode {
	switch loop.Pattern() {
	case acp.LoopPatternRead:
		return acp.LoopRemediationChangeReadStrategy
	case acp.LoopPatternTestFlake:
		return acp.LoopRemediationDiagnoseTest
	case acp.LoopPatternEnvBlocked:
		return acp.LoopRemediationRepairEnvironment
	case acp.LoopPatternScopeBounce:
		return acp.LoopRemediationStayInScope
	default:
		return ""
	}
}

func (loop ToolLoop) MarshalJSON() ([]byte, error) {
	type basicLoop ToolLoop
	return json.Marshal(struct {
		basicLoop
		Pattern         acp.LoopPattern         `json:"pattern,omitempty"`
		RemediationCode acp.LoopRemediationCode `json:"remediation_code,omitempty"`
	}{basicLoop(loop), loop.Pattern(), loop.RemediationCode()})
}
