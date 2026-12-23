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
	if cmdNorm == "" || (cwd != "" && !cwdOK) || shellEscapesWorktree(cmdNorm, g.worktreeRoot) || (g.denyShellWrites && !isReadOnlyShellCommand(cmdNorm)) {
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
		if (isDir && (relSlash == trimmed || strings.HasPrefix(relSlash, trimmed+"/"))) || (!isDir && (relSlash == trimmed || (strings.ContainsAny(trimmed, "*?[") && matchSegments(strings.Split(trimmed, "/"), strings.Split(relSlash, "/"))))) {
			return true
		}
	}
	return false
}

func matchSegments(pSegs, tSegs []string) bool {
	for len(pSegs) > 0 {
		if pSegs[0] == "**" {
			for i := 0; i <= len(tSegs); i++ {
				if len(pSegs) == 1 || matchSegments(pSegs[1:], tSegs[i:]) {
					return true
				}
			}
			return false
		}
		if len(tSegs) == 0 {
			return false
		}
		if ok, err := path.Match(pSegs[0], tSegs[0]); err != nil || !ok {
			return false
		}
		pSegs, tSegs = pSegs[1:], tSegs[1:]
	}
	return len(tSegs) == 0
}

func shellEscapesWorktree(cmd, worktreeRoot string) bool {
	for _, tok := range strings.Fields(cmd) {
		clean := strings.Trim(tok, "\"'`,;()|&")
		if clean == "" || clean == "/dev/null" {
			continue
		}
		check := clean
		if _, val, ok := strings.Cut(clean, "="); ok {
			check = val
		}
		_, inRoot := normalizePathInRoot(worktreeRoot, clean)
		if slices.Contains(strings.Split(filepath.ToSlash(check), "/"), "..") || strings.HasPrefix(clean, "~/") || clean == "~" || (strings.HasPrefix(clean, "/") && worktreeRoot != "" && !inRoot) {
			return true
		}
	}
	return false
}

func isReadOnlyShellCommand(cmd string) bool {
	if slices.ContainsFunc([]string{">", ";", "&&", "||", "`", "$(", "\n", "\r", "<(", ">("}, func(op string) bool { return strings.Contains(cmd, op) }) {
		return false
	}
	for _, stage := range strings.Split(cmd, "|") {
		tokens := strings.Fields(strings.TrimSpace(stage))
		if len(tokens) == 0 || !isReadOnlyStage(filepath.Base(tokens[0]), tokens[1:]) {
			return false
		}
	}
	return true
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
