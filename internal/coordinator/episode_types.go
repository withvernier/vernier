package coordinator

import (
	"cmp"
	"encoding/json"
	"slices"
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
