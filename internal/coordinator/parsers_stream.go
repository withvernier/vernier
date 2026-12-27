package coordinator

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

func parseClaudeStreamEvent(ev *ParsedEvent, obj map[string]any) {
	event := mapField(obj, "event")
	innerType := strings.ToLower(stringField(event, "type"))
	switch innerType {
	case "content_block_delta":
		delta := mapField(event, "delta")
		switch strings.ToLower(stringField(delta, "type")) {
		case "text_delta":
			ev.Kind, ev.Delta = EventDelta, rawStringField(delta, "text")
			ev.Summary = truncateSummary(ev.Delta)
			return
		case "thinking_delta":
			ev.Kind, ev.Delta = EventThinking, rawStringField(delta, "thinking")
			ev.Summary = truncateSummary(ev.Delta)
			return
		}
	case "content_block_start":
		cb := mapField(event, "content_block")
		if strings.EqualFold(stringField(cb, "type"), "tool_use") {
			ev.Kind, ev.ToolName = EventToolStart, stringField(cb, "name")
			ev.Tool = &ToolEvent{CallID: stringField(cb, "id"), Action: normalizeToolAction(ev.ToolName), ToolName: ev.ToolName}
			ev.Summary = truncateSummary("tool: " + firstNonEmpty(ev.ToolName, "unknown"))
			return
		}
	case "message_start":
		msg := mapField(event, "message")
		ev.Model = firstNonEmpty(stringField(msg, "model"), stringField(obj, "model"))
		if ev.Usage = extractTokenUsage(msg); ev.Usage != nil {
			ev.Usage.MessageID, ev.Usage.Cumulative, ev.Usage.Model = stringField(msg, "id"), false, firstNonEmpty(ev.Usage.Model, ev.Model)
		}
	}
	ev.Kind = EventProgress
	ev.Summary = truncateSummary(firstNonEmpty(innerType, "stream_event"))
}

func parseAgyStepUpdate(ev *ParsedEvent, obj map[string]any, state *claudeParserState) {
	nested := mapField(obj, "step_update")
	su := nested
	if su == nil {
		su = obj
	}
	ev.Model = firstNonEmpty(ev.Model, extractEventModel(su), extractEventModel(obj))
	stepIdx, hasStepIdx := firstIntField(su, "step_index", "stepIndex", "index")
	if !hasStepIdx && nested != nil {
		stepIdx, hasStepIdx = firstIntField(obj, "step_index", "stepIndex", "index")
	}
	ev.Usage = extractTokenUsage(su)
	if ev.Usage == nil && nested != nil {
		ev.Usage = extractTokenUsage(obj)
	}
	if ev.Usage != nil {
		if hasStepIdx {
			ev.Usage.MessageID = fmt.Sprintf("step:%d", stepIdx)
		} else if sid := firstNonEmpty(stringField(su, "step_id"), stringField(su, "id")); sid != "" {
			ev.Usage.MessageID = "step:" + sid
		}
		ev.Usage.Cumulative, ev.Usage.Model = false, firstNonEmpty(ev.Usage.Model, ev.Model)
	}
	stepType := strings.ToLower(firstNonEmpty(stringField(su, "step_type"), stringField(su, "stepType")))
	if stepType == "tool" {
		parseAgyToolStep(ev, su, stepIdx, hasStepIdx, state)
		return
	}
	step := firstNonEmpty(stringField(obj, "status"), stringField(obj, "step"), stringField(su, "status"), stringField(su, "step"), stringField(su, "state"), stepType)
	ev.Summary = truncateSummary(strings.TrimSpace(fmt.Sprintf("step_update %s", step)))
}

func parseAgyToolStep(ev *ParsedEvent, su map[string]any, stepIdx int64, hasStepIdx bool, state *claudeParserState) {
	toolInfo := firstMapField(su, "tool_info", "toolInfo")
	toolName := firstNonEmpty(stringField(su, "tool_name"), stringField(su, "toolName"), stringField(toolInfo, "tool_name"), stringField(toolInfo, "name"))
	callID := firstNonEmpty(stringField(su, "tool_call_id"), stringField(su, "call_id"), stringField(toolInfo, "call_id"), stringField(toolInfo, "id"))
	if callID == "" && hasStepIdx {
		callID = fmt.Sprintf("step:%d", stepIdx)
	}
	params := firstMapField(toolInfo, "parameters", "args", "input")
	if params == nil {
		params = firstMapField(su, "parameters", "args", "input")
	}
	stateStr := strings.ToUpper(firstNonEmpty(stringField(su, "state"), stringField(su, "status")))
	te := &ToolEvent{
		CallID: callID, Action: normalizeToolAction(toolName), ToolName: toolName,
		Paths: extractToolPathsFromMap(params), Command: extractToolCommandFromMap(params),
	}
	switch stateStr {
	case "ACTIVE", "RUNNING", "PENDING", "STARTED":
		ev.Kind = EventToolStart
		state.rememberCommand(callID, te.Command)
	case "DONE", "COMPLETED", "SUCCESS":
		ev.Kind = EventToolEnd
	case "ERROR", "FAILED", "CANCELLED", "DENIED", "REJECTED":
		ev.Kind, ev.IsError = EventToolEnd, true
	default:
		ev.Kind = EventProgress
	}
	result := mapField(toolInfo, "result")
	rawOutput := firstNonEmptyRaw(rawStringField(toolInfo, "output"), rawStringField(result, "output"), rawStringField(su, "output"), rawStringField(toolInfo, "error"), rawStringField(su, "error"))
	cmd := te.Command
	if ev.Kind == EventToolEnd {
		cmd = firstNonEmpty(cmd, state.popCommand(callID))
		if te.Command == "" {
			te.Command = cmd
		}
	}
	if code, ok := extractAgyExitCode(su, toolInfo, result); ok {
		c := int(code)
		te.ExitCode = &c
	} else if ev.Kind == EventToolEnd && (te.Action == "exec" || cmd != "") {
		if code, ok := extractCommandExitCode(rawOutput); ok {
			c := int(code)
			te.ExitCode = &c
		}
	}
	if te.ExitCode != nil && *te.ExitCode != 0 {
		ev.IsError = true
	}
	if ev.Kind == EventToolEnd && detectVrnEvalFailure(cmd, rawOutput) {
		ev.IsError = true
	}
	errText := firstNonEmpty(stringField(su, "error"), stringField(toolInfo, "error"), stringField(toolInfo, "output"), stringField(result, "output"))
	if stateStr == "DENIED" || stateStr == "REJECTED" {
		te.Denied, te.DenyCode = true, strings.ToLower(stateStr)
	} else if denied, denyCode := detectToolDeny(ev.IsError, errText); denied {
		te.Denied, te.DenyCode = true, denyCode
	}
	if ev.Kind == EventToolEnd && ev.IsError && !te.Denied && IsTestCommand(cmd) {
		te.FailureDigest = ExtractTestFailureDigest(rawOutput, te.ExitCode)
	}
	ev.ToolName, ev.Tool = toolName, te
	ev.classifyToolFailure(rawOutput, su, toolInfo, result)
	ev.Summary = truncateSummary(strings.TrimSpace("tool: " + firstNonEmpty(toolName, stateStr, "tool")))
}

var reAgyCommandExitCode = regexp.MustCompile(`(?i)^command exited with code (-?\d+)\.?$`)

func extractAgyExitCode(su, toolInfo, result map[string]any) (int64, bool) {
	for _, m := range []map[string]any{toolInfo, su, result} {
		if code, ok := firstIntField(m, "exit_code", "exitCode"); ok {
			return code, true
		}
	}
	return 0, false
}

func extractCommandExitCode(output string) (int64, bool) {
	seen := 0
	for line := range strings.SplitSeq(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.EqualFold(trimmed, "command output:") || seen >= 16 {
			return 0, false
		}
		if m := reAgyCommandExitCode.FindStringSubmatch(trimmed); len(m) == 2 {
			if code, err := strconv.ParseInt(m[1], 10, 64); err == nil {
				return code, true
			}
		}
		seen++
	}
	return 0, false
}

func isVrnEvaluateCommand(cmd string) bool {
	for _, seg := range shellSegments(cmd) {
		tokens := stripLeadingEnv(seg)
		if len(tokens) >= 3 && strings.ToLower(filepath.Base(tokens[0])) == "vrn" &&
			tokens[1] == "agent" && (tokens[2] == "eval" || tokens[2] == "evaluate") {
			return true
		}
	}
	return false
}

func detectVrnEvalFailure(cmd, output string) bool {
	if !isVrnEvaluateCommand(cmd) || strings.TrimSpace(output) == "" {
		return false
	}
	body := output
	if idx := strings.Index(strings.ToLower(body), "command output:"); idx >= 0 {
		body = body[idx+len("command output:"):]
	}
	start, end := strings.IndexByte(body, '{'), strings.LastIndexByte(body, '}')
	if start < 0 || end <= start {
		return false
	}
	var rep struct {
		Passed         *bool  `json:"passed"`
		DirtyAfterEval bool   `json:"dirty_after_eval"`
		Checks         []any  `json:"checks"`
		TreeSHA        string `json:"tree_sha"`
		EvidenceSHA256 string `json:"evidence_sha256"`
	}
	if json.Unmarshal([]byte(body[start:end+1]), &rep) != nil || rep.Passed == nil {
		return false
	}
	if rep.TreeSHA == "" && rep.EvidenceSHA256 == "" && len(rep.Checks) == 0 {
		return false
	}
	return !*rep.Passed || rep.DirtyAfterEval
}

func parseCodexToolItem(ev *ParsedEvent, evType, itemType string, item map[string]any) {
	ev.ToolName = firstNonEmpty(stringField(item, "tool"), stringField(item, "name"), itemType)
	te := &ToolEvent{CallID: stringField(item, "id"), Action: normalizeToolAction(ev.ToolName), ToolName: ev.ToolName}
	switch itemType {
	case "command_execution":
		te.Action, te.Command = "exec", stringField(item, "command")
	case "file_change":
		te.Action, te.Paths = "write", extractCodexFileChangePaths(item)
	default:
		if args := firstMapField(item, "arguments", "input", "parameters"); args != nil {
			te.Paths, te.Command = extractToolPathsFromMap(args), extractToolCommandFromMap(args)
		} else if p := stringField(item, "path"); p != "" {
			te.Paths = []string{p}
		}
	}
	firstPath := ""
	if len(te.Paths) > 0 {
		firstPath = te.Paths[0]
	}
	detail := firstNonEmpty(te.Command, firstPath, stringField(item, "path"), stringField(item, "server"), ev.ToolName)
	ev.Tool = te
	switch evType {
	case "item.completed":
		ev.Kind = EventToolEnd
		if code, ok := intField(item, "exit_code"); ok {
			c := int(code)
			te.ExitCode = &c
		}
		nonZero := te.ExitCode != nil && *te.ExitCode != 0
		rawOut := firstNonEmptyRaw(rawStringField(item, "aggregated_output"), rawStringField(item, "error"))
		ev.IsError = nonZero || strings.EqualFold(stringField(item, "status"), "failed") || detectVrnEvalFailure(te.Command, rawOut)
		if ev.IsError {
			te.Denied, te.DenyCode = detectToolDeny(true, firstNonEmpty(stringField(item, "aggregated_output"), stringField(item, "error")))
			if !te.Denied && IsTestCommand(te.Command) {
				te.FailureDigest = ExtractTestFailureDigest(rawOut, te.ExitCode)
			}
			ev.classifyToolFailure(rawOut, item)
		}
		if nonZero {
			ev.Summary = truncateSummary(fmt.Sprintf("%s failed (exit=%d)", detail, *te.ExitCode))
			return
		}
	case "item.updated":
		ev.Kind = EventProgress
	default:
		ev.Kind = EventToolStart
	}
	ev.Summary = truncateSummary(detail)
}

func extractCodexFileChangePaths(item map[string]any) []string {
	var paths []string
	seen := make(map[string]bool)
	add := func(raw string) {
		if p := strings.TrimSpace(raw); p != "" && !seen[p] {
			seen[p], paths = true, append(paths, p)
		}
	}
	for _, entry := range sliceField(item, "changes") {
		if m, ok := entry.(map[string]any); ok {
			add(stringField(m, "path"))
		}
	}
	add(stringField(item, "path"))
	return paths
}

func normalizeToolAction(toolName string) string {
	norm := strings.ToLower(strings.TrimSpace(toolName))
	if norm == "" {
		return "other"
	}
	switch norm {
	case "read_file", "view_file", "view_file_outline", "view_code_item", "read", "notebookread", "list_dir", "list_files", "ls", "fetch", "webfetch":
		return "read"
	case "edit_file", "write_file", "write_to_file", "replace_file_content", "multi_replace_file_content", "edit", "write", "multiedit", "notebookedit", "file_change", "patch", "apply_patch", "delete", "move", "create":
		return "write"
	case "run_command", "bash", "command_execution", "execute", "shell", "terminal", "command", "send_command_input":
		return "exec"
	case "grep_search", "find_by_name", "grep", "glob", "search", "websearch", "find", "codebase_search":
		return "search"
	default:
		return "other"
	}
}

func extractToolPathsFromMap(m map[string]any) []string {
	if len(m) == 0 {
		return nil
	}
	keys := []string{
		"Path", "path", "TargetFile", "target_file", "AbsolutePath", "absolute_path",
		"file_path", "filePath", "FilePath", "notebook_path", "file", "target",
		"target_path", "targetPath", "SearchPath", "search_path", "DirectoryPath", "directory_path",
		"source", "src", "dest", "destination", "from", "to", "old_path", "new_path",
		"paths", "Paths", "files", "Files", "targets",
	}
	seen := make(map[string]bool)
	var out []string
	add := func(raw string) {
		p := strings.TrimSpace(raw)
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			add(v)
		case []any:
			for _, elem := range v {
				if s, ok := elem.(string); ok {
					add(s)
				}
			}
		}
	}
	return out
}

func extractToolCommandFromMap(m map[string]any) string {
	if len(m) == 0 {
		return ""
	}
	for _, k := range []string{"CommandLine", "command_line", "command", "Command", "cmd", "Cmd", "script"} {
		if s := stringField(m, k); s != "" {
			return s
		}
	}
	return ""
}

func extractToolResultText(bm map[string]any) string {
	if s := stringField(bm, "content"); s != "" {
		return s
	}
	var parts []string
	for _, elem := range sliceField(bm, "content") {
		if m, ok := elem.(map[string]any); ok {
			if t := stringField(m, "text"); t != "" {
				parts = append(parts, t)
			}
		}
	}
	return strings.Join(parts, " ")
}

var explicitDenyRuleCodes = []string{
	"write_scope_denied", "phase_read_only", "protected_contract_path", "harness_perimeter_denied",
	"secret_read_denied", "secret_content_denied", "chief_read_only", "dynamic_command",
	"invalid_command", "path_outside_scope", "shell_write_blocked", loopDetectedCode, "unknown_tool_blocked",
}

func detectToolDeny(isError bool, text string) (bool, string) {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false, ""
	}
	for _, code := range explicitDenyRuleCodes {
		if strings.Contains(lower, code) {
			return true, code
		}
	}
	hookPhrases := []string{"denied by hook", "hook denied", "blocked by hook", "pretooluse hook", "операция отклонена политикой хука", "отклонена политикой хука"}
	if slices.ContainsFunc(hookPhrases, func(p string) bool { return strings.Contains(lower, p) }) {
		return true, "hook_denied"
	}
	if isError && slices.ContainsFunc([]string{"permission denied", "access denied", "not allowed", "disallowed", "operation not permitted"}, func(p string) bool { return strings.Contains(lower, p) }) {
		return true, "permission_denied"
	}
	return false, ""
}

// IsTestCommand deterministically classifies whether a shell command executes a test suite.
func IsTestCommand(cmd string) bool {
	for _, seg := range shellSegments(cmd) {
		if tokens := stripLeadingEnv(seg); len(tokens) > 0 && isTestSegment(tokens) {
			return true
		}
	}
	return false
}

func isTestSegment(tokens []string) bool {
	bin, args := strings.ToLower(filepath.Base(tokens[0])), tokens[1:]
	switch bin {
	case "go", "bun", "cargo":
		return len(args) > 0 && args[0] == "test"
	case "npm", "pnpm", "yarn":
		return (len(args) > 0 && slices.Contains([]string{"test", "t", "vitest", "jest"}, args[0])) ||
			(len(args) > 1 && args[0] == "run" && (args[1] == "test" || strings.HasPrefix(args[1], "test:")))
	case "npx", "bunx":
		return len(args) > 0 && (args[0] == "vitest" || args[0] == "jest")
	case "vitest", "jest", "pytest":
		return true
	case "python", "python3":
		return len(args) >= 2 && args[0] == "-m" && args[1] == "pytest"
	case "uv":
		return len(args) >= 2 && args[0] == "run" && args[1] == "pytest"
	case "gradle", "gradlew":
		return slices.ContainsFunc(args, func(a string) bool {
			return !strings.HasPrefix(a, "-") && slices.Contains([]string{"test", "check", "integrationtest"}, strings.ToLower(a[strings.LastIndex(a, ":")+1:]))
		})
	case "mvn", "mvnw":
		return slices.ContainsFunc(args, func(a string) bool { return a == "test" || a == "verify" })
	case "vrn":
		return len(args) >= 2 && args[0] == "agent" && (args[1] == "eval" || args[1] == "evaluate")
	default:
		return false
	}
}

func loopExecTarget(cmd string) string {
	norm := strings.Join(strings.Fields(cmd), " ")
	if norm == "" || !IsTestCommand(norm) {
		return norm
	}
	segs := shellSegments(norm)
	for _, seg := range segs {
		tokens := stripLeadingEnv(seg)
		if len(tokens) == 0 || !isTestSegment(tokens) {
			continue
		}
		bin := strings.ToLower(filepath.Base(tokens[0]))
		acpKnown := bin == "pytest" ||
			(slices.Contains([]string{"go", "bun", "npm", "pnpm", "yarn", "cargo"}, bin) && len(tokens) >= 2 && tokens[1] == "test") ||
			((bin == "python" || bin == "python3") && len(tokens) >= 3 && tokens[1] == "-m" && tokens[2] == "pytest")
		if acpKnown && len(segs) == 1 {
			return strings.Join(tokens, " ")
		}
		return "go test " + norm
	}
	return norm
}

// ClassifyShellCommand extracts approximate file read and write targets from a shell command.
func ClassifyShellCommand(cmd string) (reads, writes []string) {
	rSeen, wSeen := make(map[string]bool), make(map[string]bool)
	add := func(dst *[]string, seen map[string]bool, p string) {
		if p != "" && p != "/dev/null" && !strings.HasPrefix(p, "-") && !strings.HasPrefix(p, "&") && !seen[p] {
			seen[p] = true
			*dst = append(*dst, p)
		}
	}
	for _, seg := range shellSegments(cmd) {
		tokens, redirs := extractShellRedirections(stripLeadingEnv(seg))
		for _, r := range redirs {
			add(&writes, wSeen, r)
		}
		if len(tokens) < 2 {
			continue
		}
		bin, args := strings.ToLower(filepath.Base(tokens[0])), tokens[1:]
		pos := positionalArgs(args)
		switch bin {
		case "cat", "head", "tail", "less", "more", "nl":
			for _, a := range pos {
				add(&reads, rSeen, a)
			}
		case "sed":
			if slices.ContainsFunc(args, func(a string) bool { return a == "-i" || strings.HasPrefix(a, "-i") }) && len(pos) > 0 {
				add(&writes, wSeen, pos[len(pos)-1])
			} else if len(pos) > 1 {
				add(&reads, rSeen, pos[len(pos)-1])
			}
		case "tee", "touch", "rm":
			for _, a := range pos {
				add(&writes, wSeen, a)
			}
		case "cp", "mv":
			if len(pos) >= 2 {
				add(&writes, wSeen, pos[len(pos)-1])
			}
		}
	}
	return reads, writes
}

func shellSegments(cmd string) [][]string {
	var segs [][]string
	var cur []string
	var tok strings.Builder
	var quote byte
	flush := func(endSeg bool) {
		if tok.Len() > 0 {
			cur = append(cur, tok.String())
			tok.Reset()
		}
		if endSeg && len(cur) > 0 {
			segs, cur = append(segs, cur), nil
		}
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			} else {
				tok.WriteByte(c)
			}
			continue
		}
		switch {
		case c == '\'' || c == '"':
			quote = c
		case c == ' ' || c == '\t':
			flush(false)
		case c == '$' && i+1 < len(cmd) && cmd[i+1] == '(':
			flush(true)
			i++
		case c == ')':
			flush(true)
		case c == ';' || c == '\n' || c == '|' || (c == '&' && i+1 < len(cmd) && cmd[i+1] == '&'):
			flush(true)
			if (c == '|' || c == '&') && i+1 < len(cmd) && cmd[i+1] == c {
				i++
			}
		default:
			tok.WriteByte(c)
		}
	}
	flush(true)
	return segs
}

func stripLeadingEnv(tokens []string) []string {
	i := 0
	if i < len(tokens) && filepath.Base(tokens[i]) == "env" {
		i++
	}
	for i < len(tokens) && strings.IndexByte(tokens[i], '=') > 0 && !strings.HasPrefix(tokens[i], "-") {
		i++
	}
	return tokens[i:]
}

func extractShellRedirections(tokens []string) (clean, targets []string) {
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if slices.Contains([]string{">", ">>", "1>", "1>>", "2>", "2>>"}, tok) && i+1 < len(tokens) {
			targets = append(targets, tokens[i+1])
			i++
			continue
		}
		if idx := strings.Index(tok, ">"); idx >= 0 && (idx == 0 || tok[:idx] == "1" || tok[:idx] == "2") {
			if rest := strings.TrimLeft(tok[idx:], ">"); rest != "" {
				targets = append(targets, rest)
			}
			continue
		}
		clean = append(clean, tok)
	}
	return clean, targets
}

func positionalArgs(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		if slices.Contains([]string{"-n", "-c", "-e", "-f"}, args[i]) {
			i++
		} else if !strings.HasPrefix(args[i], "-") {
			out = append(out, args[i])
		}
	}
	return out
}

func rawStringField(m map[string]any, key string) string {
	if s, ok := m[key].(string); m != nil && ok {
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
