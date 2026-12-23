package coordinator

import (
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	FailureKindBuildError  = "build_error"
	FailureKindAssertion   = "assertion"
	FailureKindPanic       = "panic"
	FailureKindTimeout     = "timeout"
	FailureKindExitNonZero = "exit_nonzero"

	maxFailureTailBytes   = 16 * 1024
	maxFailureTests       = 5
	maxFailurePackages    = 5
	maxFailureAnchorBytes = 160
	maxTrackedCommands    = 256
)

// TestFailureDigest summarizes the failure tail of a failed test command without storing raw logs.
type TestFailureDigest struct {
	FailureKind string   `json:"failure_kind"`
	ExitCode    *int     `json:"exit_code,omitempty"`
	Packages    []string `json:"packages,omitempty"`
	FailedTests []string `json:"failed_tests,omitempty"`
	ErrorAnchor string   `json:"error_anchor,omitempty"`
}

func cloneFailureDigest(src *TestFailureDigest) *TestFailureDigest {
	if src == nil {
		return nil
	}
	out := &TestFailureDigest{
		FailureKind: src.FailureKind,
		Packages:    slices.Clone(src.Packages),
		FailedTests: slices.Clone(src.FailedTests),
		ErrorAnchor: src.ErrorAnchor,
	}
	if src.ExitCode != nil {
		c := *src.ExitCode
		out.ExitCode = &c
	}
	return out
}

type claudeParserState struct {
	mu          sync.Mutex
	cmdByCallID map[string]string
	order       []string
}

func newClaudeParserState() *claudeParserState {
	return &claudeParserState{cmdByCallID: make(map[string]string)}
}

func (s *claudeParserState) rememberCommand(callID, cmd string) {
	if s == nil {
		return
	}
	id, c := strings.TrimSpace(callID), strings.TrimSpace(cmd)
	if id == "" || c == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.cmdByCallID[id]; !exists {
		if len(s.order) >= maxTrackedCommands {
			delete(s.cmdByCallID, s.order[0])
			s.order = s.order[1:]
		}
		s.order = append(s.order, id)
	}
	s.cmdByCallID[id] = c
}

func (s *claudeParserState) popCommand(callID string) string {
	if s == nil {
		return ""
	}
	id := strings.TrimSpace(callID)
	if id == "" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cmd := s.cmdByCallID[id]
	delete(s.cmdByCallID, id)
	return cmd
}

func parseClaudeAssistantEvents(base ParsedEvent, obj map[string]any, state *claudeParserState) []ParsedEvent {
	msg := mapField(obj, "message")
	base.Model = firstNonEmpty(stringField(msg, "model"), stringField(obj, "model"))
	usage := extractTokenUsage(msg)
	if usage != nil {
		usage.MessageID = stringField(msg, "id")
		usage.Cumulative = false
		usage.Model = firstNonEmpty(usage.Model, base.Model)
	}
	blocks := sliceField(msg, "content")
	var toolEvents []ParsedEvent
	var texts, rawTexts []string
	for _, b := range blocks {
		bm, ok := b.(map[string]any)
		if !ok {
			continue
		}
		switch strings.ToLower(stringField(bm, "type")) {
		case "tool_use":
			ev := base
			if len(toolEvents) == 0 {
				ev.Usage = usage
			} else {
				ev.RawLine = ""
			}
			ev.Kind = EventToolStart
			ev.ToolName = stringField(bm, "name")
			input := mapField(bm, "input")
			callID := stringField(bm, "id")
			cmd := extractToolCommandFromMap(input)
			ev.Tool = &ToolEvent{
				CallID:   callID,
				Action:   normalizeToolAction(ev.ToolName),
				ToolName: ev.ToolName,
				Paths:    extractToolPathsFromMap(input),
				Command:  cmd,
			}
			state.rememberCommand(callID, cmd)
			ev.Summary = truncateSummary("tool: " + firstNonEmpty(ev.ToolName, "unknown"))
			toolEvents = append(toolEvents, ev)
		case "text":
			if t := rawStringField(bm, "text"); t != "" {
				rawTexts = append(rawTexts, t)
				if trimmed := strings.TrimSpace(t); trimmed != "" {
					texts = append(texts, trimmed)
				}
			}
		}
	}
	if len(toolEvents) > 0 {
		return toolEvents
	}
	base.Usage = usage
	base.Kind = EventText
	base.Delta = strings.Join(rawTexts, "")
	base.Summary = truncateSummary(firstNonEmpty(strings.Join(texts, " "), "assistant"))
	return []ParsedEvent{base}
}

func parseClaudeUserEvents(base ParsedEvent, obj map[string]any, state *claudeParserState) []ParsedEvent {
	msg := mapField(obj, "message")
	var out []ParsedEvent
	for _, b := range sliceField(msg, "content") {
		bm, ok := b.(map[string]any)
		if !ok || !strings.EqualFold(stringField(bm, "type"), "tool_result") {
			continue
		}
		ev := base
		if len(out) > 0 {
			ev.RawLine = ""
		}
		ev.Kind = EventToolEnd
		ev.IsError = boolField(bm, "is_error")
		rawText := extractToolResultRawText(bm)
		contentText := extractToolResultText(bm)
		denied, denyCode := detectToolDeny(ev.IsError, contentText)
		callID := stringField(bm, "tool_use_id")
		cmd := state.popCommand(callID)
		te := &ToolEvent{
			CallID:   callID,
			Denied:   denied,
			DenyCode: denyCode,
		}
		if ev.IsError && !denied && IsTestCommand(cmd) {
			te.FailureDigest = ExtractTestFailureDigest(rawText, nil)
		}
		ev.Tool = te
		ev.classifyToolFailure(rawText, bm)
		ev.Summary = truncateSummary(firstNonEmpty(contentText, "tool_result"))
		out = append(out, ev)
	}
	if len(out) > 0 {
		return out
	}
	base.Kind = EventProgress
	base.Summary = "user"
	return []ParsedEvent{base}
}

func extractToolResultRawText(bm map[string]any) string {
	if s := rawStringField(bm, "content"); s != "" {
		return s
	}
	var parts []string
	for _, elem := range sliceField(bm, "content") {
		if m, ok := elem.(map[string]any); ok {
			if t := rawStringField(m, "text"); t != "" {
				parts = append(parts, t)
			}
		}
	}
	return strings.Join(parts, "\n")
}

var (
	reGoFailTest  = regexp.MustCompile(`^\s*---\s+FAIL:\s+([A-Za-z0-9_./-]+)`)
	reGoFailPkg   = regexp.MustCompile(`^FAIL\s+([^\s\[]+)`)
	reGoBuildPkg  = regexp.MustCompile(`^#\s+([^\s]+)$`)
	rePytestFail  = regexp.MustCompile(`^FAILED\s+([^\s]+)`)
	reCargoFail   = regexp.MustCompile(`^test\s+([A-Za-z0-9_:.-]+)\s+\.\.\.\s+FAILED$`)
	reJSFailMark  = regexp.MustCompile(`^\s*(?:✕|×|●)\s+(.+)$`)
	reExitStatus  = regexp.MustCompile(`(?i)\bexit\s+(?:status|code)\s+(\d+)\b`)
	reCompilerLoc = regexp.MustCompile(`^[A-Za-z0-9_./-]+\.(?:go|ts|tsx|js|jsx|py|rs|java):\d+(?::\d+)?:`)
)

// ExtractTestFailureDigest extracts a bounded failure summary from the last 16 KiB of test output.
func ExtractTestFailureDigest(output string, exitCode *int) *TestFailureDigest {
	tail := sliceTailUTF8(output, maxFailureTailBytes)
	digest := &TestFailureDigest{FailureKind: FailureKindExitNonZero}
	if exitCode != nil {
		c := *exitCode
		digest.ExitCode = &c
	} else if m := reExitStatus.FindStringSubmatch(tail); len(m) == 2 {
		if c, err := strconv.Atoi(m[1]); err == nil {
			digest.ExitCode = &c
		}
	}
	if strings.TrimSpace(tail) == "" {
		return digest
	}

	var pkgs, tests []string
	pkgSeen, testSeen := make(map[string]bool), make(map[string]bool)
	var timeoutLine, panicLine, buildLine, assertLine, fallbackLine string

	lines := strings.Split(tail, "\n")
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		collectFailureMatches(line, &pkgs, pkgSeen, &tests, testSeen)
		timeoutLine, panicLine, buildLine, assertLine = classifyFailureLine(line, timeoutLine, panicLine, buildLine, assertLine)
		if !isBoilerplateExitLine(line) {
			fallbackLine = line
		}
	}

	digest.Packages = pkgs
	digest.FailedTests = tests
	digest.FailureKind, digest.ErrorAnchor = resolveFailureKindAndAnchor(timeoutLine, panicLine, buildLine, assertLine, fallbackLine, tests)
	return digest
}

func collectFailureMatches(line string, pkgs *[]string, pkgSeen map[string]bool, tests *[]string, testSeen map[string]bool) {
	if m := reGoFailPkg.FindStringSubmatch(line); len(m) == 2 {
		appendBoundedUnique(pkgs, pkgSeen, m[1], maxFailurePackages)
	} else if m := reGoBuildPkg.FindStringSubmatch(line); len(m) == 2 && strings.Contains(m[1], "/") {
		appendBoundedUnique(pkgs, pkgSeen, m[1], maxFailurePackages)
	}
	if m := reGoFailTest.FindStringSubmatch(line); len(m) == 2 {
		appendBoundedUnique(tests, testSeen, m[1], maxFailureTests)
	} else if m := rePytestFail.FindStringSubmatch(line); len(m) == 2 {
		appendBoundedUnique(tests, testSeen, m[1], maxFailureTests)
	} else if m := reCargoFail.FindStringSubmatch(line); len(m) == 2 {
		appendBoundedUnique(tests, testSeen, m[1], maxFailureTests)
	} else if m := reJSFailMark.FindStringSubmatch(line); len(m) == 2 {
		appendBoundedUnique(tests, testSeen, strings.TrimSpace(m[1]), maxFailureTests)
	}
}

func classifyFailureLine(line, timeoutLine, panicLine, buildLine, assertLine string) (string, string, string, string) {
	lower := strings.ToLower(line)
	if timeoutLine == "" && isTimeoutLine(lower) {
		timeoutLine = line
	}
	if panicLine == "" && isPanicLine(lower) {
		panicLine = line
	}
	if buildLine == "" && isBuildErrorLine(line, lower) {
		buildLine = line
	}
	if assertLine == "" && isAssertionLine(line, lower) {
		assertLine = line
	}
	return timeoutLine, panicLine, buildLine, assertLine
}

func isTimeoutLine(lower string) bool {
	return strings.Contains(lower, "test timed out after") ||
		strings.Contains(lower, "context deadline exceeded") ||
		strings.Contains(lower, "timeout exceeded") ||
		strings.Contains(lower, "timed out waiting")
}

func isPanicLine(lower string) bool {
	return strings.HasPrefix(lower, "panic:") ||
		strings.Contains(lower, " panic:") ||
		strings.HasPrefix(lower, "fatal error:") ||
		strings.Contains(lower, "runtime error:") ||
		strings.Contains(lower, "nil pointer dereference")
}

func isBuildErrorLine(line, lower string) bool {
	return strings.Contains(lower, "[build failed]") ||
		strings.Contains(lower, "[setup failed]") ||
		strings.Contains(lower, "cannot find package") ||
		strings.Contains(lower, "syntax error:") ||
		strings.Contains(lower, "compilation failed") ||
		strings.Contains(lower, "failed to compile") ||
		strings.Contains(lower, "error ts") ||
		strings.Contains(lower, "syntaxerror:") ||
		(reCompilerLoc.MatchString(line) && (strings.Contains(lower, "undefined:") || strings.Contains(lower, "cannot ") || strings.Contains(lower, "expected ") || strings.Contains(lower, "not enough arguments") || strings.Contains(lower, "too many arguments") || strings.Contains(lower, "does not implement")))
}

func isAssertionLine(line, lower string) bool {
	if reGoFailTest.MatchString(line) {
		return true
	}
	return strings.Contains(lower, "assertionerror") ||
		strings.Contains(lower, "expected ") ||
		strings.Contains(lower, "want ") ||
		(strings.Contains(lower, "_test.go:") && !strings.HasPrefix(lower, "ok "))
}

func resolveFailureKindAndAnchor(timeoutLine, panicLine, buildLine, assertLine, fallbackLine string, tests []string) (string, string) {
	switch {
	case timeoutLine != "":
		return FailureKindTimeout, formatAnchor(timeoutLine)
	case panicLine != "":
		return FailureKindPanic, formatAnchor(panicLine)
	case buildLine != "":
		return FailureKindBuildError, formatAnchor(buildLine)
	case assertLine != "" || len(tests) > 0:
		anchor := assertLine
		if anchor == "" {
			anchor = fallbackLine
		}
		return FailureKindAssertion, formatAnchor(anchor)
	default:
		return FailureKindExitNonZero, formatAnchor(fallbackLine)
	}
}

func formatAnchor(line string) string {
	clean := strings.Join(strings.Fields(strings.TrimSpace(line)), " ")
	return truncateUTF8Bytes(clean, maxFailureAnchorBytes)
}

func isBoilerplateExitLine(line string) bool {
	lower := strings.ToLower(strings.TrimSpace(line))
	return lower == "fail" || strings.HasPrefix(lower, "exit status ")
}

func sliceTailUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func appendBoundedUnique(dst *[]string, seen map[string]bool, val string, limit int) {
	v := strings.TrimSpace(val)
	if v == "" || seen[v] || len(*dst) >= limit {
		return
	}
	seen[v] = true
	*dst = append(*dst, v)
}

// ExtractGitRevertTargets detects explicit Git worktree revert commands
// (git restore, git checkout --, git reset --hard) and returns affected targets.
func ExtractGitRevertTargets(cmd string) []string {
	var out []string
	seen := make(map[string]bool)
	add := func(target string) {
		t := strings.TrimSpace(target)
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	for _, seg := range shellSegments(cmd) {
		tokens := stripLeadingEnv(seg)
		sub, args, ok := parseGitSubcommand(tokens)
		if !ok {
			continue
		}
		for _, target := range extractRevertTargetsForSubcommand(sub, args) {
			add(target)
		}
	}
	return out
}

func parseGitSubcommand(tokens []string) (string, []string, bool) {
	if len(tokens) < 2 || strings.ToLower(filepath.Base(tokens[0])) != "git" {
		return "", nil, false
	}
	i := 1
	for i < len(tokens) {
		tok := tokens[i]
		if !strings.HasPrefix(tok, "-") {
			return strings.ToLower(tok), tokens[i+1:], true
		}
		if slices.Contains([]string{"-C", "-c", "--git-dir", "--work-tree", "--namespace"}, tok) {
			i += 2
			continue
		}
		i++
	}
	return "", nil, false
}

func extractRevertTargetsForSubcommand(sub string, args []string) []string {
	switch sub {
	case "restore":
		return extractGitRestoreTargets(args)
	case "checkout":
		return extractGitCheckoutTargets(args)
	case "reset":
		if slices.Contains(args, "--hard") {
			return []string{"."}
		}
	}
	return nil
}

func extractGitRestoreTargets(args []string) []string {
	var stagedOnly, worktreeFlag, afterDash bool
	var targets []string
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if afterDash {
			targets = append(targets, tok)
			continue
		}
		if tok == "--" {
			afterDash = true
			continue
		}
		if tok == "--staged" || tok == "-S" {
			stagedOnly = true
			continue
		}
		if tok == "--worktree" || tok == "-W" {
			worktreeFlag = true
			continue
		}
		if tok == "-s" || tok == "--source" {
			i++
			continue
		}
		if strings.HasPrefix(tok, "-") {
			continue
		}
		targets = append(targets, tok)
	}
	if stagedOnly && !worktreeFlag {
		return nil
	}
	return targets
}

func extractGitCheckoutTargets(args []string) []string {
	idx := slices.Index(args, "--")
	if idx < 0 || idx+1 >= len(args) {
		return nil
	}
	return args[idx+1:]
}

func normalizeInRepoPath(worktreeDir, raw string) (string, bool) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", false
	}
	cleaned := filepath.Clean(p)
	if worktreeDir != "" && filepath.IsAbs(cleaned) {
		rel, err := filepath.Rel(worktreeDir, cleaned)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", false
		}
		cleaned = rel
	}
	if filepath.IsAbs(cleaned) {
		return "", false
	}
	slashed := filepath.ToSlash(strings.TrimPrefix(cleaned, "./"))
	if slashed == "" || slashed == "." || slashed == ".." || strings.HasPrefix(slashed, "../") || slashed == ".git" || strings.HasPrefix(slashed, ".git/") {
		return "", false
	}
	return slashed, true
}

func capSlice[T any](s []T, limit int) []T {
	if len(s) <= limit {
		return s
	}
	return s[:limit]
}

func decrementOrDelete(m map[string]int, key string) {
	if m[key] > 1 {
		m[key]--
	} else {
		delete(m, key)
	}
}
