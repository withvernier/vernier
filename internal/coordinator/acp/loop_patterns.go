package acp

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// LoopPattern identifies a repeat supported by evidence in the recent call window.
type LoopPattern string

const (
	LoopPatternRead        LoopPattern = "read_loop"
	LoopPatternTestFlake   LoopPattern = "test_flake_loop"
	LoopPatternEnvBlocked  LoopPattern = "env_blocked_loop"
	LoopPatternScopeBounce LoopPattern = "scope_bounce"
)

// LoopRemediationCode identifies the action associated with a pattern.
type LoopRemediationCode string

const (
	LoopRemediationChangeReadStrategy LoopRemediationCode = "change_read_strategy"
	LoopRemediationDiagnoseTest       LoopRemediationCode = "diagnose_test_failure"
	LoopRemediationRepairEnvironment  LoopRemediationCode = "repair_environment"
	LoopRemediationStayInScope        LoopRemediationCode = "stay_in_scope"
)

const (
	maxLoopEvidenceBytes = 4096
	maxReadCycleLength   = 6
)

type loopObservation struct {
	class, key, outcome string
	pattern             LoopPattern
	permission          bool
}

func loopToolClass(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "read":
		return "read"
	case "search", "think", "fetch":
		return "inspect"
	case "execute", "shell", "bash", "terminal", "command":
		return "execute"
	case "edit", "delete", "move", "write", "create", "patch", "apply_patch", "remove", "rename":
		return "write"
	default:
		return ""
	}
}

func newLoopObservation(class, key, command, outcome string, permission bool) loopObservation {
	if len(key) > maxLoopEvidenceBytes || len(outcome) > maxLoopEvidenceBytes {
		return loopObservation{}
	}
	obs := loopObservation{class: class, key: strings.TrimSpace(key), outcome: strings.TrimSpace(outcome), permission: permission}
	if obs.key == "" {
		return obs
	}
	switch {
	case (class == "write" || class == "read" || class == "inspect") &&
		(obs.outcome == ReasonPathOutsideScope || obs.outcome == "rejected:"+ReasonPathOutsideScope):
		obs.pattern = LoopPatternScopeBounce
	case class == "execute":
		obs.pattern = executionLoopPattern(command, obs.outcome)
	}
	return obs
}

// Execution replay accepts classified outcomes with a diagnostic after
// "test_failed:" or "env_blocked:". Common explicit tool errors are also
// recognized. A bare exit code or status does not identify a failure.
func executionLoopPattern(command, outcome string) LoopPattern {
	diagnostic := strings.TrimSpace(strings.TrimPrefix(strings.ToLower(outcome), "error:"))
	if payload, ok := strings.CutPrefix(diagnostic, "env_blocked:"); ok && strings.TrimSpace(payload) != "" {
		return LoopPatternEnvBlocked
	}
	for _, marker := range []string{
		"command not found", "executable file not found", "no space left on device",
		"read-only file system", "temporary failure in name resolution", "network is unreachable",
	} {
		if diagnostic == marker || strings.HasSuffix(diagnostic, ": "+marker) {
			return LoopPatternEnvBlocked
		}
	}
	if !isTestInvocation(command) {
		return ""
	}
	if payload, ok := strings.CutPrefix(diagnostic, "test_failed:"); ok && strings.TrimSpace(payload) != "" {
		return LoopPatternTestFlake
	}
	if strings.HasPrefix(diagnostic, "--- fail: ") || strings.HasPrefix(diagnostic, "assertionerror: ") {
		return LoopPatternTestFlake
	}
	return ""
}

func isTestInvocation(command string) bool {
	args := strings.Fields(command)
	if len(args) == 0 {
		return false
	}
	switch filepath.Base(args[0]) {
	case "pytest":
		return true
	case "go", "bun", "npm", "pnpm", "yarn", "cargo":
		return len(args) >= 2 && args[1] == "test"
	case "python", "python3":
		return len(args) >= 3 && args[1] == "-m" && args[2] == "pytest"
	}
	return false
}

func (d *LoopDetector) recordPatternLocked(obs loopObservation) LoopStatus {
	if d.windowSize == 0 {
		return LoopStatus{}
	}
	if len(d.patternWindow) == d.windowSize {
		copy(d.patternWindow, d.patternWindow[1:])
		d.patternWindow[len(d.patternWindow)-1] = obs
	} else {
		d.patternWindow = append(d.patternWindow, obs)
	}
	if obs.isRead() {
		if count := repeatedReadCycles(d.patternWindow); count >= 2 {
			return patternStatus(LoopPatternRead, LoopRemediationChangeReadStrategy, count)
		}
	}
	if obs.pattern == "" {
		return LoopStatus{}
	}
	count := matchingAttempts(d.patternWindow, obs)
	if count < 2 {
		return LoopStatus{}
	}
	switch obs.pattern {
	case LoopPatternTestFlake:
		return patternStatus(obs.pattern, LoopRemediationDiagnoseTest, count)
	case LoopPatternEnvBlocked:
		return patternStatus(obs.pattern, LoopRemediationRepairEnvironment, count)
	case LoopPatternScopeBounce:
		return patternStatus(obs.pattern, LoopRemediationStayInScope, count)
	}
	return LoopStatus{}
}

func patternStatus(pattern LoopPattern, code LoopRemediationCode, count int) LoopStatus {
	return LoopStatus{
		LoopDetected: true, Count: count, Signature: string(pattern), Pattern: pattern, RemediationCode: code,
		Reason: fmt.Sprintf("%s repeated %d times", pattern, count),
	}
}

func (obs loopObservation) isRead() bool {
	return obs.class == "read" && obs.key != "" && successfulLoopOutcome(obs.outcome)
}

func successfulLoopOutcome(outcome string) bool {
	return slices.Contains([]string{"allowed", "allow_once", "ok", "success", "completed"}, strings.ToLower(outcome))
}

func repeatedReadCycles(window []loopObservation) int {
	// Match a suffix with at least two distinct reads. The existing detector
	// handles single-target repeats.
	for size := 2; size <= min(len(window)/2, maxReadCycleLength); size++ {
		cycle := window[len(window)-size:]
		if !slices.ContainsFunc(cycle, func(obs loopObservation) bool { return obs.key != cycle[0].key }) {
			continue
		}
		count := 1
		for end := len(window) - size; end >= size; end -= size {
			if !sameReadCycle(cycle, window[end-size:end]) {
				break
			}
			count++
		}
		if count > 1 {
			return count
		}
	}
	return 0
}

func sameReadCycle(cycle, candidate []loopObservation) bool {
	for i, obs := range cycle {
		if !obs.isRead() || !candidate[i].isRead() || obs.key != candidate[i].key {
			return false
		}
	}
	return true
}

func matchingAttempts(window []loopObservation, obs loopObservation) int {
	count := 1
	for i := len(window) - 2; i >= 0; i-- {
		prev := window[i]
		switch {
		case prev.class == obs.class && prev.key == obs.key && prev.pattern == obs.pattern && prev.outcome == obs.outcome:
			count++
		case (prev.class == "read" || prev.class == "inspect") && successfulLoopOutcome(prev.outcome):
			// Inspection between attempts does not repair the failure.
		case obs.class == "execute" && prev.class == "execute" && prev.key == obs.key &&
			prev.permission && prev.outcome == "allowed":
			// A grant for this command is evidence of neither success nor failure.
		default:
			return count
		}
	}
	return count
}

func (g *Gatekeeper) permissionObservation(tc *PermissionToolCall, class, toolKind string, dec PermissionDecision, outcome string) loopObservation {
	if class == "execute" {
		return g.executionObservation(tc, outcome, true)
	}
	if class == "read" && toolKind != "read" {
		class = "inspect"
	}
	var key []byte
	switch {
	case dec.Reason == ReasonPathOutsideScope && len(dec.Paths) > 0:
		key, _ = json.Marshal(dec.Paths)
	case class == "read" && dec.Allowed && len(dec.Paths) > 0 && len(tc.RawInput) <= maxLoopEvidenceBytes:
		// Read ranges can be specified by location lines or in tool input.
		key, _ = json.Marshal(struct {
			Paths     []string
			Locations []ToolCallLocation
			Input     json.RawMessage `json:",omitempty"`
		}{dec.Paths, tc.Locations, tc.RawInput})
	}
	return newLoopObservation(class, string(key), "", outcome, true)
}

func (g *Gatekeeper) executionObservation(tc *PermissionToolCall, outcome string, permission bool) loopObservation {
	command, cwd := tc.extractCommand()
	if cwd != "" {
		var ok bool
		cwd, ok = normalizePathInRoot(g.worktreeRoot, cwd)
		if !ok {
			return loopObservation{}
		}
	}
	command = strings.TrimSpace(command)
	if command == "" || len(command)+len(cwd) > maxLoopEvidenceBytes {
		return loopObservation{}
	}
	key, _ := json.Marshal([2]string{cwd, command})
	return newLoopObservation("execute", string(key), command, outcome, permission)
}

// RecordExecutionOutcome replays an observed command result through the
// Gatekeeper's pattern window. The legacy repeat rule counts permission
// evaluations independently of command results.
func (g *Gatekeeper) RecordExecutionOutcome(tc PermissionToolCall, outcome string) LoopStatus {
	if class, _ := g.classifyTool(&tc); class != "execute" {
		return LoopStatus{}
	}
	obs := g.executionObservation(&tc, outcome, false)
	g.loop.mu.Lock()
	defer g.loop.mu.Unlock()
	return g.loop.recordPatternLocked(obs)
}
