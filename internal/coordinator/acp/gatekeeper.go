package acp

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bmatcuk/doublestar/v4"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

const (
	DefaultMaxIdenticalCalls = 3
	DefaultLoopWindow        = 12
	defaultMaxAuditEntries   = 1024

	ReasonReadOnly          = "read_only"
	ReasonPathInScope       = "path_in_scope"
	ReasonShellReadOnly     = "shell_read_only"
	ReasonShellAllowed      = "shell_allowed"
	ReasonPathOutsideScope  = "path_outside_scope"
	ReasonShellWriteBlocked = "shell_write_blocked"
	ReasonLoopDetected      = "loop_detected"
	ReasonMissingToolCall   = "missing_tool_call"
	ReasonUnknownToolDenied = "unknown_tool_blocked"
)

// GatekeeperPolicy configures write-time path scope, shell write protection, and loop detection.
type GatekeeperPolicy struct {
	WorktreeRoot                  string
	AllowedPaths, ReadOnlyTools   []string
	MaxIdenticalCalls, LoopWindow int
	DenyShellWrites               bool
	OnDecision                    func(AuditEntry)
}

// DefaultGatekeeperPolicy returns a fail-closed policy rooted at worktreeRoot.
func DefaultGatekeeperPolicy(worktreeRoot string, allowedPaths ...string) GatekeeperPolicy {
	return GatekeeperPolicy{
		WorktreeRoot: worktreeRoot, AllowedPaths: slices.Clone(allowedPaths),
		ReadOnlyTools: []string{"read", "search", "think", "fetch"}, MaxIdenticalCalls: DefaultMaxIdenticalCalls, LoopWindow: DefaultLoopWindow, DenyShellWrites: true,
	}
}

// PermissionDecision captures the outcome of Gatekeeper.EvaluatePermission.
type PermissionDecision struct {
	Allowed, LoopDetected            bool
	Kind, OptionID, Reason, ToolKind string
	Command, LoopReason              string
	Paths                            []string
	LoopPattern                      LoopPattern
	RemediationCode                  LoopRemediationCode
}

// AuditEntry records a single permission evaluation for audit and diagnostics.
type AuditEntry struct {
	Timestamp       time.Time           `json:"timestamp"`
	SessionID       string              `json:"sessionId,omitempty"`
	ToolCallID      string              `json:"toolCallId,omitempty"`
	ToolKind        string              `json:"toolKind"`
	Title           string              `json:"title,omitempty"`
	Paths           []string            `json:"paths,omitempty"`
	Command         string              `json:"command,omitempty"`
	Allowed         bool                `json:"allowed"`
	Decision        string              `json:"decision"`
	Reason          string              `json:"reason"`
	LoopDetected    bool                `json:"loopDetected,omitempty"`
	LoopPattern     LoopPattern         `json:"loopPattern,omitempty"`
	RemediationCode LoopRemediationCode `json:"remediationCode,omitempty"`
}

// LoopCall represents a normalized tool invocation stored in LoopDetector.
type LoopCall struct{ ToolKind, Target, Outcome string }

// LoopStatus reports whether a call triggered loop detection.
type LoopStatus struct {
	LoopDetected      bool
	Count             int
	Signature, Reason string
	Pattern           LoopPattern
	RemediationCode   LoopRemediationCode
}

// LoopDetector tracks a thread-safe sliding window of recent tool calls.
type LoopDetector struct {
	mu                            sync.Mutex
	maxIdenticalCalls, windowSize int
	window                        []LoopCall
	patternWindow                 []loopObservation
}

// NewLoopDetector constructs a LoopDetector with positive defaults.
func NewLoopDetector(maxIdenticalCalls, windowSize int) *LoopDetector {
	if maxIdenticalCalls <= 0 {
		maxIdenticalCalls = DefaultMaxIdenticalCalls
	}
	if windowSize <= 0 {
		windowSize = DefaultLoopWindow
	}
	return &LoopDetector{maxIdenticalCalls: maxIdenticalCalls, windowSize: windowSize}
}

// Record checks a tool call against the recent window. Replay can use
// "test_failed:<diagnostic>" and "env_blocked:<diagnostic>" for classified failures.
func (d *LoopDetector) Record(toolKind, target, outcome string) LoopStatus {
	class := loopToolClass(toolKind)
	return d.record(toolKind, target, outcome, newLoopObservation(class, target, target, outcome, false))
}

func (d *LoopDetector) record(toolKind, target, outcome string, observation loopObservation) LoopStatus {
	entry := LoopCall{
		ToolKind: strings.ToLower(strings.TrimSpace(toolKind)),
		Target:   normalizeSpaces(target),
		Outcome:  strings.ToLower(strings.TrimSpace(outcome)),
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.window = append(d.window, entry)
	if len(d.window) > d.windowSize {
		d.window = d.window[len(d.window)-d.windowSize:]
	}
	pattern := d.recordPatternLocked(observation)
	legacy := d.identicalCallStatus(entry)
	if pattern.LoopDetected && !legacy.LoopDetected {
		return pattern
	}
	legacy.Pattern, legacy.RemediationCode = pattern.Pattern, pattern.RemediationCode
	return legacy
}

func (d *LoopDetector) identicalCallStatus(entry LoopCall) LoopStatus {
	sig := entry.ToolKind + ":" + entry.Target
	consec := 0
	for i := len(d.window) - 1; i >= 0 && d.window[i].ToolKind == entry.ToolKind && d.window[i].Target == entry.Target; i-- {
		consec++
	}
	if consec >= d.maxIdenticalCalls {
		return LoopStatus{LoopDetected: true, Count: consec, Signature: sig, Reason: fmt.Sprintf("identical call %q repeated %d times consecutively", sig, consec)}
	}
	if !slices.Contains([]string{"", "ok", "allowed", "allow_once", "success", "pending"}, entry.Outcome) {
		errCount := 0
		for _, it := range d.window {
			if it == entry {
				errCount++
			}
		}
		if errCount >= d.maxIdenticalCalls {
			return LoopStatus{LoopDetected: true, Count: errCount, Signature: sig, Reason: fmt.Sprintf("identical error %q on %q repeated %d times in window", entry.Outcome, sig, errCount)}
		}
	}
	return LoopStatus{Count: consec, Signature: sig}
}

// Reset clears the recorded call window.
func (d *LoopDetector) Reset() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.window, d.patternWindow = nil, nil
}

// Gatekeeper enforces write-time path scope, shell write blocking, and loop detection.
type Gatekeeper struct {
	worktreeRoot    string
	allowedPaths    []string
	readOnlyTools   map[string]bool
	denyShellWrites bool
	onDecision      func(AuditEntry)
	loop            *LoopDetector
	auditMu         sync.Mutex
	audit           []AuditEntry
}

// NewGatekeeper constructs a fail-closed Gatekeeper from policy.
func NewGatekeeper(policy GatekeeperPolicy) *Gatekeeper {
	root := strings.TrimSpace(policy.WorktreeRoot)
	if abs, err := filepath.Abs(root); root != "" && err == nil {
		root = abs
	} else if root != "" {
		root = filepath.Clean(root)
	}
	roList := policy.ReadOnlyTools
	if len(roList) == 0 {
		roList = []string{"read", "search", "think", "fetch"}
	}
	roMap := make(map[string]bool, len(roList))
	for _, t := range roList {
		if k := strings.ToLower(strings.TrimSpace(t)); k != "" {
			roMap[k] = true
		}
	}
	return &Gatekeeper{
		worktreeRoot: root, allowedPaths: slices.Clone(policy.AllowedPaths),
		readOnlyTools: roMap, denyShellWrites: policy.DenyShellWrites,
		onDecision: policy.OnDecision, loop: NewLoopDetector(policy.MaxIdenticalCalls, policy.LoopWindow),
	}
}

// LoopDetector returns the underlying thread-safe LoopDetector instance.
func (g *Gatekeeper) LoopDetector() *LoopDetector { return g.loop }

// AuditLog returns a copy of recorded permission evaluation entries.
func (g *Gatekeeper) AuditLog() []AuditEntry {
	g.auditMu.Lock()
	defer g.auditMu.Unlock()
	return slices.Clone(g.audit)
}

// PermissionHandler returns an ACP PermissionHandler adapter backed by this Gatekeeper.
func (g *Gatekeeper) PermissionHandler() PermissionHandler {
	return func(_ context.Context, req PermissionRequest) (PermissionResponse, error) {
		if dec := g.EvaluatePermission(req); dec.OptionID != "" {
			return SelectedPermission(dec.OptionID), nil
		}
		return CancelledPermission(), nil
	}
}

// EvaluatePermission classifies req, validates path/shell boundaries, checks loop state,
// records an audit entry, and returns a fail-closed PermissionDecision.
func (g *Gatekeeper) EvaluatePermission(req PermissionRequest) PermissionDecision {
	if req.ToolCall == nil {
		return g.finalizeDecision(req, PermissionDecision{Kind: PermissionKindRejectOnce, Reason: ReasonMissingToolCall})
	}
	class, toolKind := g.classifyTool(req.ToolCall)
	var dec PermissionDecision
	var loopTarget string
	switch class {
	case "read", "write":
		dec, loopTarget = g.evaluatePaths(req.ToolCall, toolKind, class == "write")
	case "execute":
		dec, loopTarget = g.evaluateExecute(req.ToolCall, toolKind)
	default:
		dec = PermissionDecision{Kind: PermissionKindRejectOnce, Reason: ReasonUnknownToolDenied, ToolKind: toolKind}
		loopTarget = req.ToolCall.Title + ":" + string(req.ToolCall.RawInput)
	}
	outcome := "allowed"
	if !dec.Allowed {
		outcome = "rejected:" + dec.Reason
	}
	observation := g.permissionObservation(req.ToolCall, class, toolKind, dec, outcome)
	if st := g.loop.record(class, loopTarget, outcome, observation); st.LoopDetected {
		dec.Allowed, dec.Kind, dec.LoopDetected, dec.LoopReason = false, PermissionKindRejectOnce, true, st.Reason
		dec.LoopPattern, dec.RemediationCode = st.Pattern, st.RemediationCode
		if dec.Reason != ReasonPathOutsideScope {
			dec.Reason = ReasonLoopDetected
		}
	}
	return g.finalizeDecision(req, dec)
}

func (g *Gatekeeper) finalizeDecision(req PermissionRequest, dec PermissionDecision) PermissionDecision {
	for _, opt := range req.Options {
		if strings.EqualFold(strings.TrimSpace(opt.Kind), dec.Kind) && strings.TrimSpace(opt.OptionID) != "" {
			dec.OptionID = opt.OptionID
			break
		}
	}
	entry := AuditEntry{
		Timestamp: time.Now().UTC(), SessionID: req.SessionID, ToolKind: dec.ToolKind,
		Paths: slices.Clone(dec.Paths), Command: dec.Command, Allowed: dec.Allowed,
		Decision: dec.Kind, Reason: dec.Reason, LoopDetected: dec.LoopDetected,
		LoopPattern: dec.LoopPattern, RemediationCode: dec.RemediationCode,
	}
	if req.ToolCall != nil {
		entry.ToolCallID, entry.Title = req.ToolCall.ToolCallID, req.ToolCall.Title
	}
	g.auditMu.Lock()
	g.audit = append(g.audit, entry)
	if len(g.audit) > defaultMaxAuditEntries {
		g.audit = g.audit[len(g.audit)-defaultMaxAuditEntries:]
	}
	g.auditMu.Unlock()
	if g.onDecision != nil {
		g.onDecision(entry)
	}
	return dec
}

func (g *Gatekeeper) classifyTool(tc *PermissionToolCall) (string, string) {
	classify := func(tok string, infer bool) string {
		switch {
		case slices.Contains([]string{"edit", "delete", "move", "write", "create", "patch", "apply_patch"}, tok) || (infer && (tok == "remove" || tok == "rename")):
			return "write"
		case slices.Contains([]string{"execute", "shell", "bash", "terminal", "command"}, tok) || (infer && tok == "run"):
			return "execute"
		case g.readOnlyTools[tok]:
			return "read"
		default:
			return ""
		}
	}
	rawKind := strings.ToLower(strings.TrimSpace(tc.Kind))
	if rawKind != "" && rawKind != "other" {
		if c := classify(rawKind, false); c != "" {
			return c, rawKind
		}
		return "unknown", rawKind
	}
	for _, tok := range strings.Fields(strings.ToLower(tc.Title)) {
		if t := strings.Trim(tok, ":,()[]"); classify(t, true) != "" {
			return classify(t, true), t
		}
	}
	return "unknown", rawKind
}

func (g *Gatekeeper) evaluatePaths(tc *PermissionToolCall, toolKind string, mutating bool) (PermissionDecision, string) {
	rawPaths := tc.extractPaths(!mutating && toolKind == "fetch")
	if mutating && len(rawPaths) == 0 {
		return PermissionDecision{Kind: PermissionKindRejectOnce, Reason: ReasonPathOutsideScope, ToolKind: toolKind}, normalizeSpaces(tc.Title + " " + string(tc.RawInput))
	}
	norm := make([]string, 0, len(rawPaths))
	for _, p := range rawPaths {
		rel, ok := normalizePathInRoot(g.worktreeRoot, p)
		if !ok || (mutating && !pathMatchesAllowed(rel, g.allowedPaths)) {
			return PermissionDecision{Kind: PermissionKindRejectOnce, Reason: ReasonPathOutsideScope, ToolKind: toolKind, Paths: rawPaths}, strings.Join(rawPaths, ",")
		}
		norm = append(norm, rel)
	}
	target := strings.Join(norm, ",")
	if target == "" {
		target = normalizeSpaces(tc.Title + " " + string(tc.RawInput))
	}
	reason := ReasonReadOnly
	if mutating {
		reason = ReasonPathInScope
	}
	return PermissionDecision{Allowed: true, Kind: PermissionKindAllowOnce, Reason: reason, ToolKind: toolKind, Paths: norm}, target
}

func (g *Gatekeeper) evaluateExecute(tc *PermissionToolCall, toolKind string) (PermissionDecision, string) {
	cmdStr, cwd := tc.extractCommand()
	cmdNorm := normalizeSpaces(cmdStr)
	_, cwdOK := normalizePathInRoot(g.worktreeRoot, cwd)
	if cmdNorm == "" || (cwd != "" && !cwdOK) {
		return PermissionDecision{Kind: PermissionKindRejectOnce, Reason: ReasonShellWriteBlocked, ToolKind: toolKind, Command: cmdNorm}, cmdNorm
	}
	file, ok := parseShellFile(cmdStr)
	if !ok || shellFileEscapesWorktree(file, g.worktreeRoot) || (g.denyShellWrites && (len(file.Stmts) != 1 || !isReadOnlyStmt(file.Stmts[0]))) {
		return PermissionDecision{Kind: PermissionKindRejectOnce, Reason: ReasonShellWriteBlocked, ToolKind: toolKind, Command: cmdNorm}, cmdNorm
	}
	reason := ReasonShellAllowed
	if g.denyShellWrites {
		reason = ReasonShellReadOnly
	}
	return PermissionDecision{Allowed: true, Kind: PermissionKindAllowOnce, Reason: reason, ToolKind: toolKind, Command: cmdNorm}, cmdNorm
}

func normalizeSpaces(s string) string { return strings.Join(strings.Fields(strings.TrimSpace(s)), " ") }

func normalizePathInRoot(worktreeRoot, rawPath string) (string, bool) {
	p := strings.TrimSpace(rawPath)
	if p == "" || strings.ContainsRune(p, '\x00') {
		return "", false
	}
	if worktreeRoot == "" {
		cleaned := filepath.ToSlash(filepath.Clean(p))
		return cleaned, !filepath.IsAbs(p) && cleaned != ".." && !strings.HasPrefix(cleaned, "../")
	}
	target := filepath.Clean(p)
	if !filepath.IsAbs(p) {
		if target == ".." || strings.HasPrefix(target, ".."+string(filepath.Separator)) {
			return "", false
		}
		target = filepath.Join(worktreeRoot, target)
	}
	rel, err := filepath.Rel(worktreeRoot, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(filepath.Clean(rel)), true
}

func pathMatchesAllowed(relSlash string, allowedPaths []string) bool {
	protected := ""
	for _, p := range []string{".git", "openspec/specs"} {
		if relSlash == p || strings.HasPrefix(relSlash, p+"/") {
			protected = p
		}
	}
	for _, raw := range allowedPaths {
		pat := strings.TrimSpace(raw)
		if pat == "" {
			continue
		}
		isDir := strings.HasSuffix(pat, "/")
		trimmed := strings.TrimSuffix(path.Clean(filepath.ToSlash(strings.TrimPrefix(pat, "./"))), "/")
		if protected != "" && trimmed != protected && !strings.HasPrefix(trimmed, protected+"/") {
			continue
		}
		if isDir {
			if relSlash == trimmed || strings.HasPrefix(relSlash, trimmed+"/") {
				return true
			}
		} else if relSlash == trimmed {
			return true
		} else if strings.ContainsAny(trimmed, "*?[{") {
			if ok, err := doublestar.Match(trimmed, relSlash); err == nil && ok {
				return true
			}
		}
	}
	return false
}

func parseShellFile(raw string) (*syntax.File, bool) {
	if strings.TrimSpace(raw) == "" || strings.ContainsRune(raw, 0) {
		return nil, false
	}
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(raw), "")
	return file, err == nil && file != nil && len(file.Stmts) > 0
}

func shellFileEscapesWorktree(file *syntax.File, worktreeRoot string) bool {
	escaped := false
	syntax.Walk(file, func(n syntax.Node) bool {
		if escaped || n == nil {
			return false
		}
		switch node := n.(type) {
		case *syntax.CallExpr:
			if worktreeRoot != "" && isEscapingCD(node.Args) {
				escaped = true
			}
		case *syntax.Word:
			if token, ok := decodeShellWord(node, false); !ok || tokenEscapesWorktree(token, worktreeRoot) {
				escaped = true
			}
		}
		return !escaped
	})
	return escaped
}

func isEscapingCD(args []*syntax.Word) bool {
	if len(args) == 0 {
		return false
	}
	bin, ok := decodeShellWord(args[0], true)
	if !ok || bin != "cd" {
		return false
	}
	if len(args) == 1 {
		return true
	}
	arg, ok := decodeShellWord(args[1], true)
	return !ok || arg == "-"
}

func tokenEscapesWorktree(token, worktreeRoot string) bool {
	clean := strings.TrimSpace(token)
	_, val, _ := strings.Cut(clean, "=")
	for _, c := range []string{clean, val} {
		if c == "" || c == "/dev/null" {
			continue
		}
		if slices.Contains(strings.Split(filepath.ToSlash(c), "/"), "..") || c == "~" || strings.HasPrefix(c, "~/") {
			return true
		}
		if strings.HasPrefix(c, "/") && worktreeRoot != "" {
			if _, inRoot := normalizePathInRoot(worktreeRoot, c); !inRoot {
				return true
			}
		}
	}
	return false
}

func isReadOnlyStmt(stmt *syntax.Stmt) bool {
	if stmt == nil || stmt.Cmd == nil || stmt.Background || stmt.Coprocess || len(stmt.Redirs) > 0 {
		return false
	}
	switch cmd := stmt.Cmd.(type) {
	case *syntax.CallExpr:
		if len(cmd.Assigns) > 0 || len(cmd.Args) == 0 {
			return false
		}
		tokens := make([]string, 0, len(cmd.Args))
		for _, w := range cmd.Args {
			tok, ok := decodeShellWord(w, true)
			if !ok {
				return false
			}
			tokens = append(tokens, tok)
		}
		return isReadOnlyStage(filepath.Base(tokens[0]), tokens[1:])
	case *syntax.BinaryCmd:
		return cmd.Op == syntax.Pipe && isReadOnlyStmt(cmd.X) && isReadOnlyStmt(cmd.Y)
	default:
		return false
	}
}

func decodeShellWord(w *syntax.Word, strictStatic bool) (string, bool) {
	if w == nil || len(w.Parts) == 0 {
		return "", !strictStatic
	}
	var b strings.Builder
	if !appendShellWordParts(&b, w.Parts, false, strictStatic) {
		return "", false
	}
	return b.String(), true
}

func appendShellWordParts(b *strings.Builder, parts []syntax.WordPart, inDouble, strictStatic bool) bool {
	for _, part := range parts {
		switch p := part.(type) {
		case *syntax.Lit:
			val, err := expandShellLit(p, inDouble)
			if err != nil {
				return false
			}
			b.WriteString(val)
		case *syntax.SglQuoted:
			val := p.Value
			if p.Dollar {
				var err error
				if val, err = expand.Literal(nil, &syntax.Word{Parts: []syntax.WordPart{p}}); err != nil {
					return false
				}
			}
			b.WriteString(val)
		case *syntax.DblQuoted:
			if !appendShellWordParts(b, p.Parts, true, strictStatic) {
				return false
			}
		default:
			if strictStatic {
				return false
			}
			if pe, ok := p.(*syntax.ParamExp); ok && pe.Param != nil && pe.Param.Value == "HOME" {
				b.WriteByte('~')
			} else {
				b.WriteByte('$')
			}
		}
	}
	return true
}

func expandShellLit(lit *syntax.Lit, inDouble bool) (string, error) {
	if inDouble {
		return expand.Literal(nil, &syntax.Word{Parts: []syntax.WordPart{&syntax.DblQuoted{Parts: []syntax.WordPart{lit}}}})
	}
	if strings.HasPrefix(lit.Value, "~") {
		rest, err := expand.Literal(nil, &syntax.Word{Parts: []syntax.WordPart{&syntax.Lit{Value: lit.Value[1:]}}})
		return "~" + rest, err
	}
	return expand.Literal(nil, &syntax.Word{Parts: []syntax.WordPart{lit}})
}

func isReadOnlyStage(bin string, args []string) bool {
	hasFlag := func(list, bad []string) bool {
		return slices.ContainsFunc(list, func(a string) bool { return slices.Contains(bad, a) })
	}
	switch bin {
	case "git":
		i := 0
		for i < len(args) && strings.HasPrefix(args[i], "-") {
			if strings.HasPrefix(args[i], "-c") {
				return false
			}
			i++
			if args[i-1] == "-C" {
				i++
			}
		}
		return i < len(args) && (slices.Contains([]string{"status", "diff", "log", "show", "rev-parse", "ls-files", "grep", "describe", "shortlog", "blame"}, args[i]) ||
			(args[i] == "branch" && !hasFlag(args[i+1:], []string{"-d", "-D", "-m", "-M", "-c", "-C", "-f", "--delete", "--move", "--copy", "--force"})))
	case "go":
		return len(args) > 0 && slices.Contains([]string{"test", "vet", "list", "doc", "version", "env"}, args[0]) &&
			!slices.ContainsFunc(args[1:], func(a string) bool {
				return a == "-o" || strings.HasPrefix(a, "-o=") || strings.HasPrefix(a, "-coverprofile") || strings.HasPrefix(a, "-cpuprofile") || strings.HasPrefix(a, "-memprofile") || strings.HasPrefix(a, "-trace")
			})
	case "bun":
		return len(args) > 0 && (args[0] == "test" || args[0] == "--version")
	case "find":
		return !hasFlag(args, []string{"-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprintf", "-fls"})
	case "ls", "cat", "head", "tail", "wc", "rg", "grep", "stat", "file", "pwd", "which", "diff", "sort", "uniq", "cut", "tr", "jq", "echo", "printf":
		return true
	default:
		return false
	}
}
