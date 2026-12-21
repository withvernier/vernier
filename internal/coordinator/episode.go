package coordinator

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	EpisodeSchemaVersion, MaxEpisodeTraceBytes           = 1, 8192
	TPTestFail, TPTestPass, TPPivot, TPHookDeny          = "test_fail", "test_pass", "pivot", "hook_deny"
	TPExplicitRevert, TPAbandonedEdit, TPBlindEdit       = "explicit_revert", "abandoned_edit", "blind_edit"
	TPRotTrigger                                         = "rot_trigger"
	PivotFocusShift, PivotAbandonedBranch, PivotLocalFix = "focus_shift", "abandoned_branch", "local_fix"
	ArcStatusResolved, ArcStatusUnresolved               = "resolved", "unresolved"
	AbandonedRevertedTracked, AbandonedDeletedNew        = "reverted_tracked", "deleted_new"
	PhaseExplore, PhaseEdit, PhaseVerify, PhaseRecover   = "explore", "edit", "verify", "recover"
)

// EpisodeTrace is a compact (<= 8 KiB), deterministic process reconstruction of a worker run.
type EpisodeTrace struct {
	SchemaVersion      int             `json:"schema_version"`
	Coverage           string          `json:"coverage"`
	TotalSteps         int             `json:"total_steps"`
	TestRuns           int             `json:"test_runs"`
	TestRunsPassed     int             `json:"test_runs_passed"`
	TestRunsFailed     int             `json:"test_runs_failed"`
	EditsAfterLastTest int             `json:"edits_after_last_test"`
	Phases             []PhaseSpan     `json:"phases,omitempty"`
	TurningPoints      []TurningPoint  `json:"turning_points,omitempty"`
	TestArcs           []TestFailArc   `json:"test_arcs,omitempty"`
	AbandonedEdits     []AbandonedEdit `json:"abandoned_edits,omitempty"`
	ReadFiles          []string        `json:"read_files,omitempty"`
	FinalDiffFiles     []string        `json:"final_diff_files,omitempty"`
	BlindEditFiles     []string        `json:"blind_edit_files,omitempty"`
	Truncated          bool            `json:"truncated,omitempty"`
}

// PhaseSpan summarizes one contiguous phase of worker tool activity.
type PhaseSpan struct {
	Phase     string `json:"phase"`
	StartStep int    `json:"start_step"`
	EndStep   int    `json:"end_step"`
	ToolCalls int    `json:"tool_calls"`
}

// TurningPoint marks a notable deterministic event in the worker episode.
type TurningPoint struct {
	ID        string             `json:"id"`
	Step      int                `json:"step"`
	Kind      string             `json:"kind"`
	Subtype   string             `json:"subtype,omitempty"`
	Summary   string             `json:"summary,omitempty"`
	Paths     []string           `json:"paths,omitempty"`
	Code      string             `json:"code,omitempty"`
	Repeat    int                `json:"repeat,omitempty"`
	Failure   *TestFailureDigest `json:"failure,omitempty"`
	Timestamp time.Time          `json:"timestamp,omitempty"`
}

// TestFailArc tracks a failing test run through recovery attempts until pass or run completion.
type TestFailArc struct {
	FailTP        string             `json:"fail_tp"`
	PassTP        string             `json:"pass_tp,omitempty"`
	Status        string             `json:"status"`
	PivotKind     string             `json:"pivot_kind,omitempty"`
	Failure       *TestFailureDigest `json:"failure,omitempty"`
	EditsBefore   []string           `json:"edits_before,omitempty"`
	NewReadsAfter []string           `json:"new_reads_after,omitempty"`
	EditsAfter    []string           `json:"edits_after,omitempty"`
	DeniesInArc   int                `json:"denies_in_arc,omitempty"`
	Attempts      int                `json:"attempts"`
}

// AbandonedEdit records an in-repo file edited during the run that is absent from the final diff.
type AbandonedEdit struct {
	Path        string `json:"path"`
	Kind        string `json:"kind"`
	WriteOps    int    `json:"write_ops"`
	AfterFailTP string `json:"after_fail_tp,omitempty"`
}

// EpisodeRecorderOptions configures an EpisodeRecorder.
type EpisodeRecorderOptions struct {
	Parser, WorktreeDir string
	ExistsFn            func(path string) bool
}

type episodeCallState struct {
	action, toolName, command, revertTPID                         string
	paths, writtenPaths, blindPaths, blindTPIDs                   []string
	countedCall, countedEffect, countedDeny, countedRevert, ended bool
}

type openTestArc struct {
	failTP                                        string
	failure                                       *TestFailureDigest
	editsBefore                                   []string
	editsBeforeSet, readsBeforeArc, newReadsAfter map[string]bool
	editsAfterCount                               map[string]int
	deniesInArc, attempts                         int
	explicitRevertSeen                            bool
}

// EpisodeRecorder incrementally captures turning points, test arcs, and file provenance.
type EpisodeRecorder struct {
	mu                                     sync.Mutex
	coverage, worktreeDir                  string
	lastRotLevel, lastRotCode              string
	existsFn                               func(path string) bool
	step, tpSeq                            int
	testRuns, testRunsPassed, testRunsFail int
	editsAfterLastTest                     int
	phases                                 []PhaseSpan
	turningPoints                          []TurningPoint
	completedArcs                          []TestFailArc
	activeArc                              *openTestArc
	readSet, blindEditSet                  map[string]bool
	writeOpsByFile, editsSinceTestCnt      map[string]int
	afterFailTPByFile                      map[string]string
	calls                                  map[string]*episodeCallState
}

// NewEpisodeRecorder creates a thread-safe streaming EpisodeRecorder.
func NewEpisodeRecorder(opts EpisodeRecorderOptions) *EpisodeRecorder {
	worktree := strings.TrimSpace(opts.WorktreeDir)
	if abs, err := filepath.Abs(worktree); worktree != "" && err == nil {
		worktree = abs
	}
	existsFn := opts.ExistsFn
	if existsFn == nil {
		existsFn = func(p string) bool { return defaultFileExists(worktree, p) }
	}
	return &EpisodeRecorder{
		coverage: inferLedgerCoverage(opts.Parser), worktreeDir: worktree, existsFn: existsFn,
		readSet: make(map[string]bool), blindEditSet: make(map[string]bool),
		writeOpsByFile: make(map[string]int), afterFailTPByFile: make(map[string]string),
		editsSinceTestCnt: make(map[string]int), calls: make(map[string]*episodeCallState),
	}
}

// Observe ingests a normalized ParsedEvent into the episode timeline.
func (r *EpisodeRecorder) Observe(ev ParsedEvent) {
	if r == nil || (ev.Tool == nil && ev.Kind != EventToolStart && ev.Kind != EventToolEnd) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.observeToolLocked(ev)
}

// ObserveRot records a Context Rot decision transition as a rot_trigger turning point.
func (r *EpisodeRecorder) ObserveRot(dec RotDecision) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	level, code := strings.TrimSpace(dec.Level), strings.TrimSpace(dec.Code)
	if level == "" || level == RotLevelNone {
		r.lastRotLevel, r.lastRotCode = "", ""
		return
	}
	if level == r.lastRotLevel && code == r.lastRotCode {
		return
	}
	r.lastRotLevel, r.lastRotCode, r.step = level, code, r.step+1
	r.appendTPLocked(TurningPoint{
		Step: r.step, Kind: TPRotTrigger, Subtype: level, Code: code, Repeat: 1,
		Summary: truncateUTF8Bytes(firstNonEmpty(dec.Advice, fmt.Sprintf("%s: %s", level, code)), 160),
	})
}

func (r *EpisodeRecorder) observeToolLocked(ev ParsedEvent) {
	te := ev.Tool
	if te == nil {
		te = &ToolEvent{Action: normalizeToolAction(ev.ToolName), ToolName: ev.ToolName}
	}
	call := r.mergeCallLocked(te, ev.ToolName)
	if !call.countedCall && (ev.Kind == EventToolStart || ev.Kind == EventToolEnd || te.Denied) {
		call.countedCall, r.step = true, r.step+1
		r.recordPhaseLocked(call)
	}
	if te.Denied && !call.countedDeny {
		call.countedDeny = true
		r.revertCallLocked(call)
		r.recordHookDenyLocked(te, ev.Timestamp)
	}
	if !call.countedDeny && !call.countedEffect && (ev.Kind == EventToolStart || ev.Kind == EventToolEnd) {
		r.applyCallEffectLocked(call, ev.Timestamp)
	}
	if ev.Kind == EventToolEnd && !call.ended {
		call.ended = true
		failed := ev.IsError || (te.ExitCode != nil && *te.ExitCode != 0)
		if failed && (ev.IsError || call.action == "write") {
			r.revertCallLocked(call)
		}
		if !call.countedDeny && call.action == "exec" && IsTestCommand(call.command) {
			r.testRuns++
			if failed {
				r.recordTestFailureLocked(te.FailureDigest, call.command, ev.Timestamp)
			} else {
				r.recordTestPassLocked(call.command, ev.Timestamp)
			}
			r.editsAfterLastTest = 0
			clear(r.editsSinceTestCnt)
		}
	}
}

func (r *EpisodeRecorder) mergeCallLocked(te *ToolEvent, fallbackName string) *episodeCallState {
	callID := strings.TrimSpace(te.CallID)
	call := r.calls[callID]
	if callID == "" || call == nil {
		call = &episodeCallState{}
		if callID != "" {
			r.calls[callID] = call
		}
	}
	call.toolName = firstNonEmpty(call.toolName, te.ToolName, fallbackName)
	if te.Action != "" && (call.action == "" || call.action == "other") {
		call.action = te.Action
	}
	call.action = cmp.Or(call.action, normalizeToolAction(call.toolName))
	if len(te.Paths) > 0 && len(call.paths) == 0 {
		call.paths = slices.Clone(te.Paths)
	}
	call.command = firstNonEmpty(call.command, te.Command)
	return call
}

func (r *EpisodeRecorder) recordPhaseLocked(call *episodeCallState) {
	phase := PhaseExplore
	switch {
	case call.action == "exec" && IsTestCommand(call.command):
		phase = PhaseVerify
	case r.activeArc != nil && (call.action == "write" || (call.action == "exec" && len(ExtractGitRevertTargets(call.command)) > 0)):
		phase = PhaseRecover
	case call.action == "write":
		phase = PhaseEdit
	}
	if n := len(r.phases); n > 0 && r.phases[n-1].Phase == phase {
		r.phases[n-1].EndStep, r.phases[n-1].ToolCalls = r.step, r.phases[n-1].ToolCalls+1
		return
	}
	r.phases = append(r.phases, PhaseSpan{Phase: phase, StartStep: r.step, EndStep: r.step, ToolCalls: 1})
}

func (r *EpisodeRecorder) applyCallEffectLocked(call *episodeCallState, ts time.Time) {
	switch call.action {
	case "read":
		if len(call.paths) > 0 {
			r.addReadsLocked(call.paths)
			call.countedEffect = true
		}
	case "write":
		if len(call.paths) > 0 {
			r.addWritesLocked(call, call.paths, ts)
			call.countedEffect = true
		}
	case "exec":
		if call.command != "" {
			reads, writes := ClassifyShellCommand(call.command)
			r.addReadsLocked(reads)
			r.addWritesLocked(call, writes, ts)
			r.checkExplicitRevertLocked(call, ts)
			call.countedEffect = true
		}
	}
}

func (r *EpisodeRecorder) addReadsLocked(rawPaths []string) {
	for _, raw := range rawPaths {
		if p, ok := normalizeInRepoPath(r.worktreeDir, raw); ok {
			r.readSet[p] = true
			if r.activeArc != nil && !r.activeArc.readsBeforeArc[p] {
				r.activeArc.newReadsAfter[p] = true
			}
		}
	}
}

func (r *EpisodeRecorder) addWritesLocked(call *episodeCallState, rawPaths []string, ts time.Time) {
	for _, raw := range rawPaths {
		p, ok := normalizeInRepoPath(r.worktreeDir, raw)
		if !ok {
			continue
		}
		if r.coverage == LedgerCoverageFull && !r.readSet[p] && r.writeOpsByFile[p] == 0 && r.existsFn(p) {
			r.blindEditSet[p] = true
			call.blindPaths = append(call.blindPaths, p)
			call.blindTPIDs = append(call.blindTPIDs, r.appendTPLocked(TurningPoint{
				Step: r.step, Kind: TPBlindEdit, Paths: []string{p},
				Summary: truncateUTF8Bytes("blind edit: "+p, 160), Timestamp: ts,
			}))
		}
		r.writeOpsByFile[p]++
		r.editsAfterLastTest++
		r.editsSinceTestCnt[p]++
		call.writtenPaths = append(call.writtenPaths, p)
		if r.activeArc != nil {
			r.activeArc.editsAfterCount[p]++
			r.afterFailTPByFile[p] = r.activeArc.failTP
		}
	}
}

func (r *EpisodeRecorder) revertCallLocked(call *episodeCallState) {
	for _, p := range call.writtenPaths {
		decrementOrDelete(r.writeOpsByFile, p)
		if r.writeOpsByFile[p] == 0 {
			delete(r.afterFailTPByFile, p)
		}
		decrementOrDelete(r.editsSinceTestCnt, p)
		r.editsAfterLastTest = max(r.editsAfterLastTest-1, 0)
		if r.activeArc != nil {
			decrementOrDelete(r.activeArc.editsAfterCount, p)
		}
	}
	for _, bp := range call.blindPaths {
		if r.writeOpsByFile[bp] == 0 {
			delete(r.blindEditSet, bp)
		}
	}
	dropIDs := call.blindTPIDs
	if call.revertTPID != "" {
		dropIDs = append(slices.Clone(dropIDs), call.revertTPID)
	}
	if len(dropIDs) > 0 {
		drop := make(map[string]bool, len(dropIDs))
		for _, id := range dropIDs {
			drop[id] = true
		}
		r.turningPoints = slices.DeleteFunc(r.turningPoints, func(tp TurningPoint) bool { return drop[tp.ID] })
	}
	call.writtenPaths, call.blindPaths, call.blindTPIDs, call.revertTPID = nil, nil, nil, ""
}

func (r *EpisodeRecorder) checkExplicitRevertLocked(call *episodeCallState, ts time.Time) {
	if call.countedRevert {
		return
	}
	targets := ExtractGitRevertTargets(call.command)
	if len(targets) == 0 {
		return
	}
	call.countedRevert = true
	var normTargets []string
	for _, t := range targets {
		if t == "." {
			normTargets = append(normTargets, ".")
		} else if p, ok := normalizeInRepoPath(r.worktreeDir, t); ok {
			normTargets = append(normTargets, p)
		}
	}
	if len(normTargets) == 0 {
		normTargets = []string{"."}
	}
	call.revertTPID = r.appendTPLocked(TurningPoint{
		Step: r.step, Kind: TPExplicitRevert, Paths: normTargets,
		Summary: truncateUTF8Bytes("git revert: "+strings.Join(normTargets, ", "), 160), Timestamp: ts,
	})
	if r.activeArc != nil {
		r.activeArc.explicitRevertSeen = true
	}
}

func (r *EpisodeRecorder) recordHookDenyLocked(te *ToolEvent, ts time.Time) {
	if r.activeArc != nil {
		r.activeArc.deniesInArc++
	}
	code := firstNonEmpty(te.DenyCode, "denied")
	if n := len(r.turningPoints); n > 0 && r.turningPoints[n-1].Kind == TPHookDeny && r.turningPoints[n-1].Code == code {
		last := &r.turningPoints[n-1]
		last.Repeat, last.Step = last.Repeat+1, r.step
		if !ts.IsZero() {
			last.Timestamp = ts
		}
		return
	}
	r.appendTPLocked(TurningPoint{
		Step: r.step, Kind: TPHookDeny, Code: code, Repeat: 1,
		Summary: truncateUTF8Bytes("hook deny: "+code, 160), Timestamp: ts,
	})
}

func (r *EpisodeRecorder) recordTestFailureLocked(digest *TestFailureDigest, cmd string, ts time.Time) {
	r.testRunsFail++
	dCopy := cloneFailureDigest(digest)
	summary := firstNonEmpty("test failed: "+cmd, "test failed")
	if dCopy != nil && dCopy.ErrorAnchor != "" {
		summary = dCopy.ErrorAnchor
	}
	tpID := r.appendTPLocked(TurningPoint{
		Step: r.step, Kind: TPTestFail, Summary: truncateUTF8Bytes(summary, 160), Failure: dCopy, Timestamp: ts,
	})
	if r.activeArc != nil {
		r.activeArc.attempts++
		if dCopy != nil {
			r.activeArc.failure = dCopy
		}
		return
	}
	editsBefore := sortedKeys(r.editsSinceTestCnt)
	editsBeforeSet := make(map[string]bool, len(editsBefore))
	for _, p := range editsBefore {
		editsBeforeSet[p] = true
	}
	r.activeArc = &openTestArc{
		failTP: tpID, failure: dCopy, editsBefore: editsBefore, editsBeforeSet: editsBeforeSet,
		readsBeforeArc: maps.Clone(r.readSet), newReadsAfter: make(map[string]bool),
		editsAfterCount: make(map[string]int), attempts: 1,
	}
}

func (r *EpisodeRecorder) recordTestPassLocked(cmd string, ts time.Time) {
	r.testRunsPassed++
	passSummary := truncateUTF8Bytes(firstNonEmpty("test passed: "+cmd, "test passed"), 160)
	if r.activeArc == nil {
		r.appendTPLocked(TurningPoint{Step: r.step, Kind: TPTestPass, Summary: passSummary, Timestamp: ts})
		return
	}
	pivotKind := classifyArcPivot(r.activeArc)
	r.appendTPLocked(TurningPoint{
		Step: r.step, Kind: TPPivot, Subtype: pivotKind,
		Summary: fmt.Sprintf("pivot (%s) resolving %s", pivotKind, r.activeArc.failTP), Timestamp: ts,
	})
	passID := r.appendTPLocked(TurningPoint{Step: r.step, Kind: TPTestPass, Summary: passSummary, Timestamp: ts})
	r.completedArcs = append(r.completedArcs, finalizeOpenArc(r.activeArc, passID, ArcStatusResolved, pivotKind))
	r.activeArc = nil
}

func classifyArcPivot(arc *openTestArc) string {
	if arc.explicitRevertSeen {
		return PivotAbandonedBranch
	}
	if len(arc.newReadsAfter) > 0 {
		return PivotFocusShift
	}
	for p := range arc.editsAfterCount {
		if !arc.editsBeforeSet[p] {
			return PivotFocusShift
		}
	}
	return PivotLocalFix
}

func finalizeOpenArc(arc *openTestArc, passTP, status, pivotKind string) TestFailArc {
	return TestFailArc{
		FailTP: arc.failTP, PassTP: passTP, Status: status, PivotKind: pivotKind,
		Failure: cloneFailureDigest(arc.failure), EditsBefore: slices.Clone(arc.editsBefore),
		NewReadsAfter: sortedKeys(arc.newReadsAfter), EditsAfter: sortedKeys(arc.editsAfterCount),
		DeniesInArc: arc.deniesInArc, Attempts: arc.attempts,
	}
}

func (r *EpisodeRecorder) appendTPLocked(tp TurningPoint) string {
	r.tpSeq++
	tp.ID = fmt.Sprintf("tp-%d", r.tpSeq)
	r.turningPoints = append(r.turningPoints, tp)
	return tp.ID
}

// Finalize produces a bounded (<= 8 KiB) EpisodeTrace cross-checked against the final Git diff.
func (r *EpisodeRecorder) Finalize(finalDiffFiles []string, baseExists func(string) bool) EpisodeTrace {
	if r == nil {
		return EpisodeTrace{SchemaVersion: EpisodeSchemaVersion, Coverage: LedgerCoverageNone}
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	diffSet := make(map[string]bool, len(finalDiffFiles))
	for _, raw := range finalDiffFiles {
		if p, ok := normalizeInRepoPath(r.worktreeDir, raw); ok {
			diffSet[p] = true
		}
	}
	tps, nextSeq := slices.Clone(r.turningPoints), r.tpSeq
	var abandoned []AbandonedEdit
	for _, p := range sortedKeys(r.writeOpsByFile) {
		ops := r.writeOpsByFile[p]
		if ops <= 0 || diffSet[p] {
			continue
		}
		kind := AbandonedDeletedNew
		if baseExists != nil && baseExists(p) {
			kind = AbandonedRevertedTracked
		}
		abandoned = append(abandoned, AbandonedEdit{Path: p, Kind: kind, WriteOps: ops, AfterFailTP: r.afterFailTPByFile[p]})
		nextSeq++
		tps = append(tps, TurningPoint{
			ID: fmt.Sprintf("tp-%d", nextSeq), Step: r.step, Kind: TPAbandonedEdit, Subtype: kind,
			Paths: []string{p}, Summary: truncateUTF8Bytes(fmt.Sprintf("abandoned edit (%s): %s", kind, p), 160),
		})
	}
	arcs := slices.Clone(r.completedArcs)
	if r.activeArc != nil {
		pivotKind := ""
		if r.activeArc.explicitRevertSeen {
			pivotKind = PivotAbandonedBranch
		}
		arcs = append(arcs, finalizeOpenArc(r.activeArc, "", ArcStatusUnresolved, pivotKind))
	}
	var blindFiles []string
	if r.coverage == LedgerCoverageFull {
		blindFiles = sortedKeys(r.blindEditSet)
	}
	return compactEpisodeTrace(EpisodeTrace{
		SchemaVersion: EpisodeSchemaVersion, Coverage: r.coverage, TotalSteps: r.step,
		TestRuns: r.testRuns, TestRunsPassed: r.testRunsPassed, TestRunsFailed: r.testRunsFail,
		EditsAfterLastTest: r.editsAfterLastTest, Phases: slices.Clone(r.phases),
		TurningPoints: tps, TestArcs: arcs, AbandonedEdits: abandoned,
		ReadFiles: sortedKeys(r.readSet), FinalDiffFiles: sortedKeys(diffSet), BlindEditFiles: blindFiles,
	})
}

// MarshalCompactJSON serializes EpisodeTrace guaranteed to fit within MaxEpisodeTraceBytes.
func (t EpisodeTrace) MarshalCompactJSON() ([]byte, error) {
	t.SchemaVersion = cmp.Or(t.SchemaVersion, EpisodeSchemaVersion)
	return json.Marshal(compactEpisodeTrace(t))
}

func compactEpisodeTrace(t EpisodeTrace) EpisodeTrace {
	t.SchemaVersion = cmp.Or(t.SchemaVersion, EpisodeSchemaVersion)
	fits := func(cur EpisodeTrace) bool {
		raw, err := json.Marshal(cur)
		return err == nil && len(raw) <= MaxEpisodeTraceBytes
	}
	if fits(t) {
		return t
	}
	t.Truncated = true
	trimTraceDetails(&t, 80, 3, 5)
	if fits(t) {
		return t
	}
	for _, lim := range [][2]int{{40, 40}, {20, 20}, {10, 15}} {
		t.ReadFiles, t.FinalDiffFiles, t.BlindEditFiles = capSlice(t.ReadFiles, lim[0]), capSlice(t.FinalDiffFiles, lim[1]), capSlice(t.BlindEditFiles, lim[1])
		if fits(t) {
			return t
		}
	}
	t.Phases = nil
	for i := range t.TurningPoints {
		t.TurningPoints[i].Failure, t.TurningPoints[i].Timestamp = nil, time.Time{}
	}
	if fits(t) {
		return t
	}
	for _, lim := range [][3]int{{24, 5, 10}, {12, 3, 6}, {6, 1, 3}} {
		if len(t.TurningPoints) > lim[0] {
			head := lim[0] / 2
			t.TurningPoints = append(slices.Clone(t.TurningPoints[:head]), t.TurningPoints[len(t.TurningPoints)-(lim[0]-head):]...)
		}
		if len(t.TestArcs) > lim[1] {
			t.TestArcs = t.TestArcs[len(t.TestArcs)-lim[1]:]
		}
		t.AbandonedEdits = capSlice(t.AbandonedEdits, lim[2])
		if fits(t) {
			return t
		}
	}
	return EpisodeTrace{
		SchemaVersion: t.SchemaVersion, Coverage: t.Coverage, TotalSteps: t.TotalSteps,
		TestRuns: t.TestRuns, TestRunsPassed: t.TestRunsPassed, TestRunsFailed: t.TestRunsFailed,
		EditsAfterLastTest: t.EditsAfterLastTest, Truncated: true,
	}
}

func trimTraceDetails(t *EpisodeTrace, textMax, pathMax, listMax int) {
	trimDigest := func(d *TestFailureDigest) *TestFailureDigest {
		if d == nil {
			return nil
		}
		f := cloneFailureDigest(d)
		f.ErrorAnchor = truncateUTF8Bytes(f.ErrorAnchor, textMax)
		return f
	}
	for i := range t.TurningPoints {
		tp := &t.TurningPoints[i]
		tp.Summary, tp.Paths, tp.Failure = truncateUTF8Bytes(tp.Summary, textMax), capSlice(tp.Paths, pathMax), trimDigest(tp.Failure)
	}
	for i := range t.TestArcs {
		a := &t.TestArcs[i]
		a.EditsBefore, a.NewReadsAfter, a.EditsAfter, a.Failure = capSlice(a.EditsBefore, listMax), capSlice(a.NewReadsAfter, listMax), capSlice(a.EditsAfter, listMax), trimDigest(a.Failure)
	}
}

func sortedKeys[V any](m map[string]V) []string {
	if len(m) == 0 {
		return nil
	}
	return slices.Sorted(maps.Keys(m))
}
