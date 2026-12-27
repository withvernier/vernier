package coordinator

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"vernier/internal/coordinator/acp"
)

const (
	RunLedgerSchemaVersion, MaxRunLedgerBytes, MaxCompactionBriefBytes  = 1, 4096, 2048
	LedgerCoverageFull, LedgerCoveragePartialNoReads                    = "full", "partial_no_reads"
	LedgerCoverageNone                                                  = "none"
	RotLevelNone, RotLevelWarn, RotLevelCompact, RotLevelAbort          = "none", "warn", "compact", "abort"
	RotCodeEditThrashing, RotCodeEditFailLoop, RotCodeDeniedLoop        = "edit_thrashing", "edit_fail_loop", "denied_loop"
	RotCodeIdenticalLoop, RotCodeBlindEditBurst, RotCodeContextPressure = "identical_tool_loop", "blind_edit_burst", "context_pressure"
)

// RotState captures the latest evaluated Context Rot metrics inside RunLedgerSnapshot.
type RotState struct {
	Level            string `json:"level,omitempty"`
	Code             string `json:"code,omitempty"`
	Advice           string `json:"advice,omitempty"`
	IdenticalLoops   int    `json:"identical_loops,omitempty"`
	LoopPattern      string `json:"loop_pattern,omitempty"`
	LoopPatternCount int    `json:"loop_pattern_count,omitempty"`
	StepInputTokens  int64  `json:"step_input_tokens,omitempty"`
	ContextWindowPct int    `json:"context_window_pct,omitempty"`
}

// RotDecision is the deterministic outcome of RotDetector evaluation.
type RotDecision struct {
	Level  string `json:"level"`
	Code   string `json:"code,omitempty"`
	Advice string `json:"advice,omitempty"`
}

// RotConfig configures deterministic thresholds for Context Rot detection.
type RotConfig struct {
	ContextWindowTokens                                int64
	EditThrashWarn, EditThrashCompact                  int
	EditFailWarn, EditFailCompact                      int
	DeniedWarn, DeniedCompact, DeniedAbort             int
	IdenticalWarn, IdenticalCompact, BlindEditWarn     int
	LoopPatternWarn, LoopPatternCompact                int
	ContextWarnPct, ContextCompactPct, ContextAbortPct int
}

// DefaultRotConfig returns the standard deterministic thresholds for RotDetector.
func DefaultRotConfig() RotConfig {
	return RotConfig{
		EditThrashWarn: 4, EditThrashCompact: 6, EditFailWarn: 2, EditFailCompact: 3,
		DeniedWarn: 3, DeniedCompact: 5, DeniedAbort: 7, IdenticalWarn: 3, IdenticalCompact: 5,
		BlindEditWarn: 2, LoopPatternWarn: 2, LoopPatternCompact: 3,
		ContextWarnPct: 65, ContextCompactPct: 80, ContextAbortPct: 95,
	}
}

func (c RotConfig) withDefaults() RotConfig {
	d := DefaultRotConfig()
	pick := func(v, def int) int { return cmp.Or(max(v, 0), def) }
	return RotConfig{
		ContextWindowTokens: c.ContextWindowTokens,
		EditThrashWarn:      pick(c.EditThrashWarn, d.EditThrashWarn), EditThrashCompact: pick(c.EditThrashCompact, d.EditThrashCompact),
		EditFailWarn: pick(c.EditFailWarn, d.EditFailWarn), EditFailCompact: pick(c.EditFailCompact, d.EditFailCompact),
		DeniedWarn: pick(c.DeniedWarn, d.DeniedWarn), DeniedCompact: pick(c.DeniedCompact, d.DeniedCompact), DeniedAbort: pick(c.DeniedAbort, d.DeniedAbort),
		IdenticalWarn: pick(c.IdenticalWarn, d.IdenticalWarn), IdenticalCompact: pick(c.IdenticalCompact, d.IdenticalCompact),
		BlindEditWarn:   pick(c.BlindEditWarn, d.BlindEditWarn),
		LoopPatternWarn: pick(c.LoopPatternWarn, d.LoopPatternWarn), LoopPatternCompact: pick(c.LoopPatternCompact, d.LoopPatternCompact),
		ContextWarnPct: pick(c.ContextWarnPct, d.ContextWarnPct), ContextCompactPct: pick(c.ContextCompactPct, d.ContextCompactPct), ContextAbortPct: pick(c.ContextAbortPct, d.ContextAbortPct),
	}
}

// RunLedgerSnapshot is a compact (<= 4 KiB), PII-free operational summary of a run.
type RunLedgerSnapshot struct {
	SchemaVersion      int            `json:"schema_version"`
	Coverage           string         `json:"coverage"`
	ToolCallsTotal     int            `json:"tool_calls_total"`
	ToolErrorsTotal    int            `json:"tool_errors_total"`
	FilesRead          int            `json:"files_read"`
	FilesWritten       int            `json:"files_written"`
	WriteOps           int            `json:"write_ops"`
	BlindEdits         *int           `json:"blind_edits"`
	DeniedActions      int            `json:"denied_actions"`
	DenyReasons        map[string]int `json:"deny_reasons,omitempty"`
	TestRuns           int            `json:"test_runs"`
	TestRunsPassed     int            `json:"test_runs_passed"`
	TestRunsFailed     int            `json:"test_runs_failed"`
	EditFailLoops      int            `json:"edit_fail_loops"`
	EditsAfterLastTest int            `json:"edits_after_last_test"`
	MaxSameFileEdits   int            `json:"max_same_file_edits"`
	Rot                RotState       `json:"rot"`
}

// MarshalCompactJSON serializes the snapshot to JSON guaranteed to fit within MaxRunLedgerBytes.
func (s RunLedgerSnapshot) MarshalCompactJSON() ([]byte, error) {
	s.SchemaVersion = cmp.Or(s.SchemaVersion, RunLedgerSchemaVersion)
	raw, err := json.Marshal(s)
	if err != nil || len(raw) <= MaxRunLedgerBytes {
		return raw, err
	}
	for _, lim := range []struct{ reasons, advice int }{{8, 200}, {3, 80}} {
		s.Rot.Advice = truncateUTF8Bytes(s.Rot.Advice, lim.advice)
		if len(s.DenyReasons) > lim.reasons {
			s.DenyReasons = topDenyReasons(s.DenyReasons, lim.reasons)
		}
		if raw, err = json.Marshal(s); err != nil || len(raw) <= MaxRunLedgerBytes {
			return raw, err
		}
	}
	return raw, err
}

// RunLedgerOptions configures a RunLedgerAccumulator.
type RunLedgerOptions struct {
	Parser, WorktreeDir string
	ExistsFn            func(path string) bool
	ContextWindowTokens int64
	RotConfig           RotConfig
}

type ledgerCallState struct {
	action, toolName, command                                  string
	paths, writtenPaths, blindPaths                            []string
	countedCall, countedEffect, countedSig, ended, countedDeny bool
}

// RunLedgerAccumulator tracks thread-safe, PII-free tool, test, edit, and Context Rot metrics.
type RunLedgerAccumulator struct {
	mu                                                   sync.Mutex
	coverage, worktreeDir, lastToolSig, loopPattern      string
	lastWrittenPath                                      string
	existsFn                                             func(path string) bool
	rotCfg                                               RotConfig
	toolCallsTotal, toolErrorsTotal                      int
	writeOps, blindEdits, deniedActions                  int
	testRuns, testRunsPassed, testRunsFail               int
	editFailLoops, consecutiveEditFailLoops              int
	editsAfterLastTest, maxSameFileEdits                 int
	identicalStreak, loopPatternCount                    int
	loopDetector                                         *acp.LoopDetector
	stepInputTokens                                      int64
	madeProgressSinceUsage, progressOnStep, unflushedWrt bool
	readSet                                              map[string]bool
	writesByFile, denyReasons                            map[string]int
	calls                                                map[string]*ledgerCallState
}

// NewRunLedgerAccumulator constructs a thread-safe RunLedgerAccumulator.
func NewRunLedgerAccumulator(opts RunLedgerOptions) *RunLedgerAccumulator {
	cfg := opts.RotConfig
	cfg.ContextWindowTokens = cmp.Or(cfg.ContextWindowTokens, opts.ContextWindowTokens)
	worktree := strings.TrimSpace(opts.WorktreeDir)
	if abs, err := filepath.Abs(worktree); worktree != "" && err == nil {
		worktree = abs
	}
	if opts.ExistsFn == nil {
		opts.ExistsFn = func(p string) bool { return defaultFileExists(worktree, p) }
	}
	return &RunLedgerAccumulator{
		coverage: inferLedgerCoverage(opts.Parser), worktreeDir: worktree, existsFn: opts.ExistsFn,
		rotCfg: cfg.withDefaults(), loopDetector: acp.NewLoopDetector(0, 0), readSet: make(map[string]bool),
		writesByFile: make(map[string]int), denyReasons: make(map[string]int), calls: make(map[string]*ledgerCallState),
	}
}

func inferLedgerCoverage(parser string) string {
	switch strings.ToLower(strings.TrimSpace(parser)) {
	case "", ParserClaudeJSONL, "claude", "agy", ParserACP:
		return LedgerCoverageFull
	case ParserCodexJSONL, "codex":
		return LedgerCoveragePartialNoReads
	default:
		return LedgerCoverageNone
	}
}

// Observe ingests a single normalized ParsedEvent into the run ledger.
func (a *RunLedgerAccumulator) Observe(ev ParsedEvent) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if ev.Usage != nil && !ev.Usage.Cumulative && !ev.Done && ev.Kind != EventResult {
		if stepIn := stepInputSize(*ev.Usage); stepIn > 0 {
			a.stepInputTokens, a.progressOnStep, a.madeProgressSinceUsage = stepIn, a.madeProgressSinceUsage, false
		}
	}
	if ev.Tool != nil || ev.Kind == EventToolStart || ev.Kind == EventToolEnd {
		a.observeToolLocked(ev)
	}
}

func (a *RunLedgerAccumulator) observeToolLocked(ev ParsedEvent) {
	te := ev.Tool
	if te == nil {
		te = &ToolEvent{Action: normalizeToolAction(ev.ToolName), ToolName: ev.ToolName}
	}
	call := a.mergeCallStateLocked(te, ev.ToolName)
	eligible := ev.Kind == EventToolStart || ev.Kind == EventToolEnd || te.Denied
	if !call.countedCall && eligible {
		a.toolCallsTotal, call.countedCall = a.toolCallsTotal+1, true
	}
	if te.Denied && !call.countedDeny {
		call.countedDeny, a.deniedActions = true, a.deniedActions+1
		a.denyReasons[firstNonEmpty(te.DenyCode, "denied")]++
		a.revertDeniedWriteLocked(call)
	}
	a.recordIdenticalSigLocked(call, eligible)
	if !call.countedDeny && !call.countedEffect {
		a.applyCallEffectLocked(call, ev.Kind)
	}
	if ev.Kind == EventToolEnd && !call.ended {
		call.ended = true
		failed := ev.IsError || (te.ExitCode != nil && *te.ExitCode != 0)
		if failed {
			a.toolErrorsTotal++
			if ev.IsError || call.action == "write" {
				a.revertDeniedWriteLocked(call)
			}
		}
		if !call.countedDeny && call.action == "exec" && IsTestCommand(call.command) {
			a.recordTestRunLocked(failed)
		}
		a.recordLoopPatternLocked(call, te, failed)
	}
}

func (a *RunLedgerAccumulator) recordLoopPatternLocked(call *ledgerCallState, te *ToolEvent, failed bool) {
	if a.loopDetector == nil {
		return
	}
	if call.action != "write" && a.unflushedWrt {
		a.loopDetector.Record("write", a.lastWrittenPath, "success")
		a.unflushedWrt = false
	}
	kind, target := a.loopCallKeyLocked(call)
	if kind == "" || target == "" {
		return
	}
	if call.action == "write" && !failed && !te.Denied {
		a.unflushedWrt = false
	}
	st := a.loopDetector.Record(kind, target, loopCallOutcome(call, te, failed))
	if st.Pattern != "" {
		a.loopPattern, a.loopPatternCount = string(st.Pattern), st.Count
		return
	}
	a.loopPattern, a.loopPatternCount = "", 0
	if st.LoopDetected {
		a.identicalStreak = max(a.identicalStreak, st.Count)
	} else if te.Loop != nil && te.Loop.Detected && te.Loop.Pattern() != "" {
		a.loopPattern, a.loopPatternCount = string(te.Loop.Pattern()), max(a.loopPatternCount+1, a.rotCfg.LoopPatternWarn)
	}
}

func (a *RunLedgerAccumulator) loopCallKeyLocked(call *ledgerCallState) (string, string) {
	if call.action == "exec" {
		return "execute", loopExecTarget(call.command)
	}
	if call.action != "read" && call.action != "write" && call.action != "search" {
		return "", ""
	}
	norm := make([]string, 0, len(call.paths))
	for _, raw := range call.paths {
		if p := normalizeLedgerPath(a.worktreeDir, raw); p != "" {
			norm = append(norm, p)
		}
	}
	slices.Sort(norm)
	return call.action, strings.Join(slices.Compact(norm), ",")
}

func loopCallOutcome(call *ledgerCallState, te *ToolEvent, failed bool) string {
	switch {
	case te.Denied:
		code := firstNonEmpty(te.DenyCode, "denied")
		if code == "write_scope_denied" || code == acp.ReasonPathOutsideScope {
			code = acp.ReasonPathOutsideScope
		}
		return "rejected:" + code
	case !failed:
		return "success"
	case te.Failure != nil:
		return "env_blocked:" + string(te.Failure.Kind)
	case te.FailureDigest != nil:
		names := slices.Clone(te.FailureDigest.FailedTests)
		slices.Sort(names)
		return "test_failed:" + te.FailureDigest.FailureKind + ":" + firstNonEmpty(strings.Join(names, ","), te.FailureDigest.ErrorAnchor, te.FailureDigest.FailureKind)
	}
	prefix := "error:"
	if call.action == "exec" && IsTestCommand(call.command) {
		prefix = "test_failed:"
	}
	if te.ExitCode != nil {
		return fmt.Sprintf("%sexit_%d", prefix, *te.ExitCode)
	}
	return prefix + "error"
}

func (a *RunLedgerAccumulator) mergeCallStateLocked(te *ToolEvent, fallbackName string) *ledgerCallState {
	callID := strings.TrimSpace(te.CallID)
	call := a.calls[callID]
	if callID == "" || call == nil {
		call = &ledgerCallState{}
		if callID != "" {
			a.calls[callID] = call
		}
	}
	call.toolName = cmp.Or(call.toolName, firstNonEmpty(te.ToolName, fallbackName))
	if te.Action != "" && (call.action == "" || call.action == "other") {
		call.action = te.Action
	}
	call.action = cmp.Or(call.action, normalizeToolAction(call.toolName))
	if len(te.Paths) > 0 && len(call.paths) == 0 {
		call.paths = slices.Clone(te.Paths)
	}
	call.command = cmp.Or(call.command, strings.TrimSpace(te.Command))
	return call
}

func (a *RunLedgerAccumulator) recordIdenticalSigLocked(call *ledgerCallState, eligible bool) {
	if call.countedSig || !eligible || (call.toolName == "" && len(call.paths) == 0 && call.command == "") || (call.action != "other" && len(call.paths) == 0 && call.command == "") {
		return
	}
	call.countedSig = true
	sig := call.action + ":" + strings.ToLower(call.toolName) + ":" + strings.Join(call.paths, ",") + ":" + strings.Join(strings.Fields(call.command), " ")
	if sig == a.lastToolSig {
		a.identicalStreak++
	} else {
		a.lastToolSig, a.identicalStreak = sig, 1
	}
}

func (a *RunLedgerAccumulator) applyCallEffectLocked(call *ledgerCallState, kind EventKind) {
	if kind != EventToolStart && kind != EventToolEnd {
		return
	}
	switch {
	case call.action == "read" && len(call.paths) > 0:
		a.addReadPathsLocked(call.paths)
		call.countedEffect = true
	case call.action == "write" && len(call.paths) > 0:
		a.recordWritesLocked(call, call.paths)
		call.countedEffect = true
	case call.action == "exec" && call.command != "":
		reads, writes := ClassifyShellCommand(call.command)
		a.addReadPathsLocked(reads)
		a.recordWritesLocked(call, writes)
		call.countedEffect = true
	}
}

func (a *RunLedgerAccumulator) addReadPathsLocked(rawPaths []string) {
	for _, raw := range rawPaths {
		if p := normalizeLedgerPath(a.worktreeDir, raw); p != "" {
			a.readSet[p] = true
		}
	}
}

func (a *RunLedgerAccumulator) recordWritesLocked(call *ledgerCallState, rawPaths []string) {
	for _, raw := range rawPaths {
		p := normalizeLedgerPath(a.worktreeDir, raw)
		if p == "" {
			continue
		}
		if a.coverage == LedgerCoverageFull && !a.readSet[p] && a.writesByFile[p] == 0 && a.existsFn(p) {
			a.blindEdits, call.blindPaths = a.blindEdits+1, append(call.blindPaths, p)
		}
		a.writesByFile[p]++
		a.writeOps, a.editsAfterLastTest, a.madeProgressSinceUsage, a.unflushedWrt, a.lastWrittenPath = a.writeOps+1, a.editsAfterLastTest+1, true, true, p
		call.writtenPaths, a.maxSameFileEdits = append(call.writtenPaths, p), max(a.maxSameFileEdits, a.writesByFile[p])
	}
}

func (a *RunLedgerAccumulator) revertDeniedWriteLocked(call *ledgerCallState) {
	if len(call.writtenPaths) == 0 {
		return
	}
	for _, p := range call.writtenPaths {
		decrementOrDelete(a.writesByFile, p)
		a.writeOps, a.editsAfterLastTest = max(a.writeOps-1, 0), max(a.editsAfterLastTest-1, 0)
	}
	a.blindEdits, a.unflushedWrt = max(a.blindEdits-len(call.blindPaths), 0), false
	call.writtenPaths, call.blindPaths, a.maxSameFileEdits = nil, nil, 0
	for _, cnt := range a.writesByFile {
		a.maxSameFileEdits = max(a.maxSameFileEdits, cnt)
	}
}

func (a *RunLedgerAccumulator) recordTestRunLocked(failed bool) {
	a.testRuns++
	if failed {
		a.testRunsFail++
		if a.editsAfterLastTest > 0 {
			a.editFailLoops, a.consecutiveEditFailLoops = a.editFailLoops+1, a.consecutiveEditFailLoops+1
		}
	} else {
		a.testRunsPassed, a.consecutiveEditFailLoops, a.madeProgressSinceUsage = a.testRunsPassed+1, 0, true
	}
	a.editsAfterLastTest = 0
}

// Snapshot returns a compact, PII-free copy of the current run ledger state.
func (a *RunLedgerAccumulator) Snapshot() RunLedgerSnapshot {
	if a == nil {
		return RunLedgerSnapshot{SchemaVersion: RunLedgerSchemaVersion, Coverage: LedgerCoverageNone}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var blindPtr *int
	if a.coverage == LedgerCoverageFull {
		v := a.blindEdits
		blindPtr = &v
	}
	dec := a.evaluateRotLocked(a.rotCfg)
	return RunLedgerSnapshot{
		SchemaVersion: RunLedgerSchemaVersion, Coverage: a.coverage,
		ToolCallsTotal: a.toolCallsTotal, ToolErrorsTotal: a.toolErrorsTotal,
		FilesRead: len(a.readSet), FilesWritten: len(a.writesByFile), WriteOps: a.writeOps,
		BlindEdits: blindPtr, DeniedActions: a.deniedActions, DenyReasons: maps.Clone(a.denyReasons),
		TestRuns: a.testRuns, TestRunsPassed: a.testRunsPassed, TestRunsFailed: a.testRunsFail,
		EditFailLoops: a.editFailLoops, EditsAfterLastTest: a.editsAfterLastTest, MaxSameFileEdits: a.maxSameFileEdits,
		Rot: RotState{
			Level: dec.Level, Code: dec.Code, Advice: dec.Advice,
			IdenticalLoops: a.identicalStreak, LoopPattern: a.loopPattern, LoopPatternCount: a.loopPatternCount,
			StepInputTokens: a.stepInputTokens, ContextWindowPct: contextPct(a.stepInputTokens, a.rotCfg.ContextWindowTokens),
		},
	}
}

// EvaluateRot evaluates deterministic Context Rot thresholds against the live accumulator state.
func (a *RunLedgerAccumulator) EvaluateRot(cfg RotConfig) RotDecision {
	if a == nil {
		return RotDecision{Level: RotLevelNone}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	cfg.ContextWindowTokens = cmp.Or(cfg.ContextWindowTokens, a.rotCfg.ContextWindowTokens)
	return a.evaluateRotLocked(cfg.withDefaults())
}

// RotDetector evaluates deterministic Context Rot rules on a RunLedgerSnapshot.
type RotDetector struct{ Config RotConfig }

// Evaluate runs deterministic Context Rot checks against a RunLedgerSnapshot.
func (d RotDetector) Evaluate(snap RunLedgerSnapshot) RotDecision {
	blind := 0
	if snap.BlindEdits != nil {
		blind = *snap.BlindEdits
	}
	return evaluateRotSignals(rotInputs{
		snap.MaxSameFileEdits, snap.EditFailLoops, snap.DeniedActions, snap.Rot.IdenticalLoops, blind,
		snap.Rot.LoopPatternCount, snap.Rot.LoopPattern,
		snap.BlindEdits != nil, snap.WriteOps > 0 || snap.TestRunsPassed > 0, snap.Rot.StepInputTokens,
	}, d.Config.withDefaults())
}

type rotInputs struct {
	maxSameFileEdits, editFailStreak, deniedActions, identicalLoops, blindEdits, loopPatternCount int
	loopPattern                                                                                   string
	hasBlindMetric, hasProgress                                                                   bool
	stepInputTokens                                                                               int64
}

func (a *RunLedgerAccumulator) evaluateRotLocked(cfg RotConfig) RotDecision {
	return evaluateRotSignals(rotInputs{
		a.maxSameFileEdits, a.consecutiveEditFailLoops, a.deniedActions, a.identicalStreak, a.blindEdits,
		a.loopPatternCount, a.loopPattern,
		a.coverage == LedgerCoverageFull, a.madeProgressSinceUsage || a.progressOnStep, a.stepInputTokens,
	}, cfg)
}

func rotLevelFor(val, warn, compact, abort int) string {
	if abort > 0 && val >= abort {
		return RotLevelAbort
	}
	if compact > 0 && val >= compact {
		return RotLevelCompact
	}
	if warn > 0 && val >= warn {
		return RotLevelWarn
	}
	return RotLevelNone
}

func evaluateRotSignals(in rotInputs, cfg RotConfig) RotDecision {
	best := RotDecision{Level: RotLevelNone}
	sev := map[string]int{RotLevelNone: 0, RotLevelWarn: 1, RotLevelCompact: 2, RotLevelAbort: 3}
	check := func(val, w, c, ab int, code, msg string) {
		if lvl := rotLevelFor(val, w, c, ab); sev[lvl] > sev[best.Level] {
			best = RotDecision{Level: lvl, Code: code, Advice: fmt.Sprintf("%s: "+msg, lvl, val)}
		}
	}
	check(in.deniedActions, cfg.DeniedWarn, cfg.DeniedCompact, cfg.DeniedAbort, RotCodeDeniedLoop, "%d denied tool actions")
	abortPct := cfg.ContextAbortPct
	if in.hasProgress {
		abortPct = 0
	}
	check(contextPct(in.stepInputTokens, cfg.ContextWindowTokens), cfg.ContextWarnPct, cfg.ContextCompactPct, abortPct, RotCodeContextPressure, "context window at %d%%")
	check(in.editFailStreak, cfg.EditFailWarn, cfg.EditFailCompact, 0, RotCodeEditFailLoop, "%d consecutive edit-test failure cycles")
	if in.loopPattern != "" {
		check(in.loopPatternCount, cfg.LoopPatternWarn, cfg.LoopPatternCompact, 0, in.loopPattern, in.loopPattern+" repeated %d times")
	}
	check(in.identicalLoops, cfg.IdenticalWarn, cfg.IdenticalCompact, 0, RotCodeIdenticalLoop, "identical tool call repeated %d times")
	check(in.maxSameFileEdits, cfg.EditThrashWarn, cfg.EditThrashCompact, 0, RotCodeEditThrashing, "same file edited %d times")
	if in.hasBlindMetric {
		check(in.blindEdits, cfg.BlindEditWarn, 0, 0, RotCodeBlindEditBurst, "%d blind edits to unread files")
	}
	return best
}

func contextPct(stepInput, window int64) int {
	if stepInput <= 0 || window <= 0 {
		return 0
	}
	return int((stepInput * 100) / window)
}

// BuildCompactionBrief formats a deterministic (<= 2 KiB) handoff summary for restarting a worker.
func BuildCompactionBrief(reason, diffStat string, snap RunLedgerSnapshot) string {
	var b strings.Builder
	b.WriteString("## Compaction Brief\n")
	if r := strings.TrimSpace(reason); r != "" {
		fmt.Fprintf(&b, "Reason: %s\n", truncateUTF8Bytes(r, 240))
	}
	if snap.Rot.Level != "" && snap.Rot.Level != RotLevelNone {
		fmt.Fprintf(&b, "Rot: %s (%s)", snap.Rot.Level, snap.Rot.Code)
		if snap.Rot.Advice != "" {
			fmt.Fprintf(&b, " - %s", truncateUTF8Bytes(snap.Rot.Advice, 200))
		}
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "Ledger: coverage=%s tools=%d errors=%d reads=%d writes=%d/%d tests=%d(pass=%d,fail=%d) loops=%d max_file_edits=%d",
		firstNonEmpty(snap.Coverage, LedgerCoverageNone), snap.ToolCallsTotal, snap.ToolErrorsTotal, snap.FilesRead,
		snap.FilesWritten, snap.WriteOps, snap.TestRuns, snap.TestRunsPassed, snap.TestRunsFailed, snap.EditFailLoops, snap.MaxSameFileEdits)
	if snap.BlindEdits != nil {
		fmt.Fprintf(&b, " blind_edits=%d", *snap.BlindEdits)
	}
	if snap.DeniedActions > 0 {
		fmt.Fprintf(&b, " denied=%d", snap.DeniedActions)
	}
	b.WriteByte('\n')
	if len(snap.DenyReasons) > 0 {
		parts := make([]string, 0, len(snap.DenyReasons))
		for _, k := range slices.Sorted(maps.Keys(snap.DenyReasons)) {
			parts = append(parts, fmt.Sprintf("%s=%d", k, snap.DenyReasons[k]))
		}
		fmt.Fprintf(&b, "DenyReasons: %s\n", truncateUTF8Bytes(strings.Join(parts, ", "), 240))
	}
	if ds := strings.TrimSpace(diffStat); ds != "" && MaxCompactionBriefBytes-b.Len()-14 > 0 {
		fmt.Fprintf(&b, "DiffStat:\n%s\n", truncateUTF8Bytes(ds, MaxCompactionBriefBytes-b.Len()-14))
	}
	return truncateUTF8Bytes(strings.TrimSpace(b.String()), MaxCompactionBriefBytes)
}

func normalizeLedgerPath(worktreeDir, raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	cleaned := filepath.Clean(p)
	if worktreeDir != "" && filepath.IsAbs(cleaned) {
		if rel, err := filepath.Rel(worktreeDir, cleaned); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			cleaned = rel
		}
	}
	return filepath.ToSlash(strings.TrimPrefix(cleaned, "./"))
}

func defaultFileExists(worktreeDir, normPath string) bool {
	target := filepath.FromSlash(normPath)
	if worktreeDir != "" && !filepath.IsAbs(target) {
		target = filepath.Join(worktreeDir, target)
	}
	info, err := os.Stat(target)
	return err == nil && !info.IsDir()
}

func topDenyReasons(reasons map[string]int, limit int) map[string]int {
	keys := slices.SortedFunc(maps.Keys(reasons), func(a, b string) int { return cmp.Or(cmp.Compare(reasons[b], reasons[a]), cmp.Compare(a, b)) })
	out := make(map[string]int, min(len(keys), limit))
	for _, k := range keys[:min(len(keys), limit)] {
		out[k] = reasons[k]
	}
	return out
}
