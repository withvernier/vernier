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
	ContextWarnPct, ContextCompactPct, ContextAbortPct int
}

// DefaultRotConfig returns the standard deterministic thresholds for RotDetector.
func DefaultRotConfig() RotConfig {
	return RotConfig{
		EditThrashWarn: 4, EditThrashCompact: 6, EditFailWarn: 2, EditFailCompact: 3,
		DeniedWarn: 3, DeniedCompact: 5, DeniedAbort: 7, IdenticalWarn: 3, IdenticalCompact: 5,
		BlindEditWarn: 2, ContextWarnPct: 65, ContextCompactPct: 80, ContextAbortPct: 95,
	}
}

func (c RotConfig) withDefaults() RotConfig {
	d := DefaultRotConfig()
	return RotConfig{
		ContextWindowTokens: c.ContextWindowTokens,
		EditThrashWarn:      cmp.Or(max(c.EditThrashWarn, 0), d.EditThrashWarn),
		EditThrashCompact:   cmp.Or(max(c.EditThrashCompact, 0), d.EditThrashCompact),
		EditFailWarn:        cmp.Or(max(c.EditFailWarn, 0), d.EditFailWarn),
		EditFailCompact:     cmp.Or(max(c.EditFailCompact, 0), d.EditFailCompact),
		DeniedWarn:          cmp.Or(max(c.DeniedWarn, 0), d.DeniedWarn),
		DeniedCompact:       cmp.Or(max(c.DeniedCompact, 0), d.DeniedCompact),
		DeniedAbort:         cmp.Or(max(c.DeniedAbort, 0), d.DeniedAbort),
		IdenticalWarn:       cmp.Or(max(c.IdenticalWarn, 0), d.IdenticalWarn),
		IdenticalCompact:    cmp.Or(max(c.IdenticalCompact, 0), d.IdenticalCompact),
		BlindEditWarn:       cmp.Or(max(c.BlindEditWarn, 0), d.BlindEditWarn),
		ContextWarnPct:      cmp.Or(max(c.ContextWarnPct, 0), d.ContextWarnPct),
		ContextCompactPct:   cmp.Or(max(c.ContextCompactPct, 0), d.ContextCompactPct),
		ContextAbortPct:     cmp.Or(max(c.ContextAbortPct, 0), d.ContextAbortPct),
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
	mu                                      sync.Mutex
	coverage, worktreeDir, lastToolSig      string
	existsFn                                func(path string) bool
	rotCfg                                  RotConfig
	toolCallsTotal, toolErrorsTotal         int
	writeOps, blindEdits, deniedActions     int
	testRuns, testRunsPassed, testRunsFail  int
	editFailLoops, consecutiveEditFailLoops int
	editsAfterLastTest, maxSameFileEdits    int
	identicalStreak                         int
	stepInputTokens                         int64
	madeProgressSinceUsage, progressOnStep  bool
	readSet                                 map[string]bool
	writesByFile, denyReasons               map[string]int
	calls                                   map[string]*ledgerCallState
}

// NewRunLedgerAccumulator constructs a thread-safe RunLedgerAccumulator.
func NewRunLedgerAccumulator(opts RunLedgerOptions) *RunLedgerAccumulator {
	cfg := opts.RotConfig
	if cfg.ContextWindowTokens <= 0 {
		cfg.ContextWindowTokens = opts.ContextWindowTokens
	}
	worktree := strings.TrimSpace(opts.WorktreeDir)
	if abs, err := filepath.Abs(worktree); worktree != "" && err == nil {
		worktree = abs
	}
	existsFn := opts.ExistsFn
	if existsFn == nil {
		existsFn = func(p string) bool { return defaultFileExists(worktree, p) }
	}
	return &RunLedgerAccumulator{
		coverage: inferLedgerCoverage(opts.Parser), worktreeDir: worktree, existsFn: existsFn,
		rotCfg: cfg.withDefaults(), readSet: make(map[string]bool),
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
		a.toolCallsTotal++
		call.countedCall = true
	}
	if te.Denied && !call.countedDeny {
		call.countedDeny = true
		a.deniedActions++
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
	}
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
	if call.toolName == "" {
		call.toolName = firstNonEmpty(te.ToolName, fallbackName)
	}
	if te.Action != "" && (call.action == "" || call.action == "other") {
		call.action = te.Action
	}
	call.action = cmp.Or(call.action, normalizeToolAction(call.toolName))
	if len(te.Paths) > 0 && len(call.paths) == 0 {
		call.paths = slices.Clone(te.Paths)
	}
	if call.command == "" {
		call.command = strings.TrimSpace(te.Command)
	}
	return call
}

func (a *RunLedgerAccumulator) recordIdenticalSigLocked(call *ledgerCallState, eligible bool) {
	if call.countedSig || !eligible || (call.toolName == "" && len(call.paths) == 0 && call.command == "") {
		return
	}
	if call.action != "other" && len(call.paths) == 0 && call.command == "" {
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
	switch call.action {
	case "read":
		if len(call.paths) > 0 {
			a.addReadPathsLocked(call.paths)
			call.countedEffect = true
		}
	case "write":
		if len(call.paths) > 0 {
			a.recordWritesLocked(call, call.paths)
			call.countedEffect = true
		}
	case "exec":
		if call.command != "" {
			reads, writes := ClassifyShellCommand(call.command)
			a.addReadPathsLocked(reads)
			a.recordWritesLocked(call, writes)
			call.countedEffect = true
		}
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
			a.blindEdits++
			call.blindPaths = append(call.blindPaths, p)
		}
		a.writesByFile[p]++
		a.writeOps++
		a.editsAfterLastTest++
		a.madeProgressSinceUsage = true
		call.writtenPaths = append(call.writtenPaths, p)
		a.maxSameFileEdits = max(a.maxSameFileEdits, a.writesByFile[p])
	}
}

func (a *RunLedgerAccumulator) revertDeniedWriteLocked(call *ledgerCallState) {
	if len(call.writtenPaths) == 0 {
		return
	}
	for _, p := range call.writtenPaths {
		if a.writesByFile[p] > 1 {
			a.writesByFile[p]--
		} else {
			delete(a.writesByFile, p)
		}
		a.writeOps, a.editsAfterLastTest = max(a.writeOps-1, 0), max(a.editsAfterLastTest-1, 0)
	}
	a.blindEdits = max(a.blindEdits-len(call.blindPaths), 0)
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
			a.editFailLoops++
			a.consecutiveEditFailLoops++
		}
	} else {
		a.testRunsPassed++
		a.consecutiveEditFailLoops = 0
		a.madeProgressSinceUsage = true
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
	var reasons map[string]int
	if len(a.denyReasons) > 0 {
		reasons = maps.Clone(a.denyReasons)
	}
	dec := a.evaluateRotLocked(a.rotCfg)
	return RunLedgerSnapshot{
		SchemaVersion: RunLedgerSchemaVersion, Coverage: a.coverage,
		ToolCallsTotal: a.toolCallsTotal, ToolErrorsTotal: a.toolErrorsTotal,
		FilesRead: len(a.readSet), FilesWritten: len(a.writesByFile), WriteOps: a.writeOps,
		BlindEdits: blindPtr, DeniedActions: a.deniedActions, DenyReasons: reasons,
		TestRuns: a.testRuns, TestRunsPassed: a.testRunsPassed, TestRunsFailed: a.testRunsFail,
		EditFailLoops: a.editFailLoops, EditsAfterLastTest: a.editsAfterLastTest, MaxSameFileEdits: a.maxSameFileEdits,
		Rot: RotState{
			Level: dec.Level, Code: dec.Code, Advice: dec.Advice,
			IdenticalLoops: a.identicalStreak, StepInputTokens: a.stepInputTokens,
			ContextWindowPct: contextPct(a.stepInputTokens, a.rotCfg.ContextWindowTokens),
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
	if cfg.ContextWindowTokens <= 0 {
		cfg.ContextWindowTokens = a.rotCfg.ContextWindowTokens
	}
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
		snap.BlindEdits != nil, snap.WriteOps > 0 || snap.TestRunsPassed > 0, snap.Rot.StepInputTokens,
	}, d.Config.withDefaults())
}

type rotInputs struct {
	maxSameFileEdits, editFailStreak, deniedActions, identicalLoops, blindEdits int
	hasBlindMetric, hasProgress                                                 bool
	stepInputTokens                                                             int64
}

func (a *RunLedgerAccumulator) evaluateRotLocked(cfg RotConfig) RotDecision {
	return evaluateRotSignals(rotInputs{
		a.maxSameFileEdits, a.consecutiveEditFailLoops, a.deniedActions, a.identicalStreak, a.blindEdits,
		a.coverage == LedgerCoverageFull, a.madeProgressSinceUsage || a.progressOnStep, a.stepInputTokens,
	}, cfg)
}

func rotLevelFor(val, warn, compact, abort int) string {
	switch {
	case abort > 0 && val >= abort:
		return RotLevelAbort
	case compact > 0 && val >= compact:
		return RotLevelCompact
	case warn > 0 && val >= warn:
		return RotLevelWarn
	default:
		return RotLevelNone
	}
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
		var parts []string
		for _, k := range slices.Sorted(maps.Keys(snap.DenyReasons)) {
			parts = append(parts, fmt.Sprintf("%s=%d", k, snap.DenyReasons[k]))
		}
		fmt.Fprintf(&b, "DenyReasons: %s\n", truncateUTF8Bytes(strings.Join(parts, ", "), 240))
	}
	if ds := strings.TrimSpace(diffStat); ds != "" {
		if budget := MaxCompactionBriefBytes - b.Len() - 14; budget > 0 {
			fmt.Fprintf(&b, "DiffStat:\n%s\n", truncateUTF8Bytes(ds, budget))
		}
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
	keys := slices.SortedFunc(maps.Keys(reasons), func(a, b string) int {
		if reasons[a] != reasons[b] {
			return cmp.Compare(reasons[b], reasons[a])
		}
		return cmp.Compare(a, b)
	})
	out := make(map[string]int, min(len(keys), limit))
	for _, k := range keys[:min(len(keys), limit)] {
		out[k] = reasons[k]
	}
	return out
}
