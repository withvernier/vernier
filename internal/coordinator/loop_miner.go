package coordinator

import (
	"cmp"
	"encoding/json"
	"math"
	"slices"
	"strings"

	"vernier/internal/coordinator/acp"
)

const (
	LoopMiningSchemaVersion = 1
	loopMineMaxSequence     = 4
	loopMineMinSupport      = 2
)

// LoopMiningReport contains corpus totals and patterns supported by multiple runs.
// Its JSON contains only fixed labels and counts.
type LoopMiningReport struct {
	SchemaVersion int                   `json:"schema_version"`
	Runs          int                   `json:"runs"`
	Coverage      LoopMiningCoverage    `json:"coverage"`
	Evidence      LoopMiningEvidence    `json:"evidence"`
	Candidates    []LoopMiningCandidate `json:"candidates"`
}

// LoopMiningCoverage assigns each run to exactly one evidence class. ProviderLogs
// means no input gaps were detected during replay. TruncatedEpisodes supersedes
// the coverage declared by a truncated trace.
type LoopMiningCoverage struct {
	ProviderLogs        int `json:"provider_logs"`
	PartialProviderLogs int `json:"partial_provider_logs"`
	FullEpisodes        int `json:"full_episodes"`
	PartialEpisodes     int `json:"partial_episodes"`
	UncoveredEpisodes   int `json:"uncovered_episodes"`
	TruncatedEpisodes   int `json:"truncated_episodes"`
}

type LoopMiningEvidence struct {
	ToolCalls      int `json:"tool_calls"`
	ProviderErrors int `json:"provider_errors"`
	TurningPoints  int `json:"turning_points"`
	TestArcs       int `json:"test_arcs"`
	MalformedLines int `json:"malformed_lines"`
	IgnoredLines   int `json:"ignored_lines"`
}

// LoopMiningCandidate counts windows and explicit observations, with one support
// vote per input run. Windows may overlap. Repeat counts on turning points apply
// to their standalone occurrences.
type LoopMiningCandidate struct {
	Signature   []LoopMiningStep   `json:"signature"`
	Occurrences int                `json:"occurrences"`
	Support     int                `json:"support"`
	Coverage    LoopMiningCoverage `json:"coverage"`
}

// LoopMiningStep describes normalized evidence. SameTarget compares known
// commands or path sets with the preceding step in this signature.
type LoopMiningStep struct {
	Kind       string `json:"kind"`
	Action     string `json:"action,omitempty"`
	Outcome    string `json:"outcome,omitempty"`
	Code       string `json:"code,omitempty"`
	Subtype    string `json:"subtype,omitempty"`
	SameTarget bool   `json:"same_target,omitempty"`
}

type loopMineCoverage uint8

const (
	mineProvider loopMineCoverage = iota
	mineProviderPartial
	mineEpisodeFull
	mineEpisodePartial
	mineEpisodeNone
	mineEpisodeTruncated
)

type loopMineKey [loopMineMaxSequence]LoopMiningStep

// MineLoopPatterns replays independently supplied runs. It emits recurring
// contiguous windows of two to four observations and standalone failure or
// episode evidence. It does not execute log data or infer episodes from totals.
func MineLoopPatterns(inputs []LoopMiningInput) (LoopMiningReport, error) {
	report := LoopMiningReport{
		SchemaVersion: LoopMiningSchemaVersion,
		Runs:          len(inputs),
		Candidates:    []LoopMiningCandidate{},
	}
	candidates := make(map[loopMineKey]LoopMiningCandidate)
	for _, input := range inputs {
		run := loopMineRun{occurrences: make(map[loopMineKey]int)}
		if err := run.read(input); err != nil {
			return LoopMiningReport{}, err
		}
		report.Coverage.add(run.coverage)
		report.Evidence.add(run.counts)
		for key, occurrences := range run.occurrences {
			candidate := candidates[key]
			candidate.Occurrences = addLoopMineCount(candidate.Occurrences, occurrences)
			candidate.Support++
			candidate.Coverage.add(run.coverage)
			candidates[key] = candidate
		}
	}
	for key, candidate := range candidates {
		if candidate.Support >= loopMineMinSupport {
			for _, step := range key {
				if step.Kind == "" {
					break
				}
				candidate.Signature = append(candidate.Signature, step)
			}
			report.Candidates = append(report.Candidates, candidate)
		}
	}
	slices.SortFunc(report.Candidates, compareLoopCandidates)
	return report, nil
}

func (c *LoopMiningCoverage) add(coverage loopMineCoverage) {
	switch coverage {
	case mineProvider:
		c.ProviderLogs++
	case mineProviderPartial:
		c.PartialProviderLogs++
	case mineEpisodeFull:
		c.FullEpisodes++
	case mineEpisodePartial:
		c.PartialEpisodes++
	case mineEpisodeNone:
		c.UncoveredEpisodes++
	case mineEpisodeTruncated:
		c.TruncatedEpisodes++
	}
}

func (e *LoopMiningEvidence) add(counts LoopMiningEvidence) {
	e.ToolCalls += counts.ToolCalls
	e.ProviderErrors += counts.ProviderErrors
	e.TurningPoints += counts.TurningPoints
	e.TestArcs += counts.TestArcs
	e.MalformedLines += counts.MalformedLines
	e.IgnoredLines += counts.IgnoredLines
}

func compareLoopCandidates(a, b LoopMiningCandidate) int {
	return cmp.Or(cmp.Compare(b.Support, a.Support), cmp.Compare(b.Occurrences, a.Occurrences),
		slices.CompareFunc(a.Signature, b.Signature, compareLoopSteps))
}

func compareLoopSteps(a, b LoopMiningStep) int {
	return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Action, b.Action),
		cmp.Compare(a.Outcome, b.Outcome), cmp.Compare(a.Code, b.Code), cmp.Compare(a.Subtype, b.Subtype),
		cmp.Compare(boolOrder(a.SameTarget), boolOrder(b.SameTarget)))
}

func boolOrder(value bool) int {
	if value {
		return 1
	}
	return 0
}

func addLoopMineCount(a, b int) int {
	return a + min(b, math.MaxInt-a)
}

func (r *loopMineRun) count(key loopMineKey, occurrences int) {
	r.occurrences[key] = addLoopMineCount(r.occurrences[key], occurrences)
}

type loopMineObservation struct {
	step   LoopMiningStep
	target string
}

func (r *loopMineRun) observeWindows(observations []loopMineObservation) {
	for start := range observations {
		var key loopMineKey
		for i, cur := range observations[start:min(start+len(key), len(observations))] {
			key[i] = cur.step
			if i > 0 {
				prev := observations[start+i-1]
				key[i].SameTarget = cur.target != "" && cur.target == prev.target && cur.step.Action == prev.step.Action
				r.count(key, 1)
			}
		}
	}
}

type loopMineCall struct {
	step    LoopMiningStep
	command string
	paths   []string
	ended   bool
}

func (r *loopProviderReplay) observe(ev ParsedEvent) bool {
	if ev.Kind == EventError {
		r.calls = append(r.calls, &loopMineCall{step: LoopMiningStep{Kind: "provider_error"}})
		return true
	}
	tool := ev.Tool
	if tool == nil {
		return false
	}
	id := strings.TrimSpace(tool.CallID)
	call := r.byID[id]
	action := mineToolAction(tool.Action, firstNonEmpty(tool.ToolName, ev.ToolName))
	if call == nil {
		if ev.Kind != EventToolStart && ev.Kind != EventToolEnd && (id == "" || action == "other") {
			return false
		}
		call = &loopMineCall{step: LoopMiningStep{Kind: "tool", Action: action}}
		r.calls = append(r.calls, call)
		if id != "" {
			r.byID[id] = call
		}
	}
	if call.ended {
		return false
	}
	if call.step.Action == "other" {
		call.step.Action = action
	}
	call.command = firstNonEmpty(tool.Command, call.command)
	if len(tool.Paths) > 0 {
		call.paths = tool.Paths
	}
	if ev.Kind == EventToolEnd || tool.Denied {
		call.ended = true
		call.step.Outcome, call.step.Code = mineToolOutcome(ev, tool)
	}
	if tool.Loop != nil && tool.Loop.Detected {
		call.step.Subtype = firstNonEmpty(string(tool.Loop.Pattern()), loopDetectedCode)
	}
	return true
}

func (c *loopMineCall) observation() loopMineObservation {
	step := c.step
	var target string
	switch {
	case step.Action == "exec":
		target = c.command
		if IsTestCommand(c.command) || mineTestFailureKind(step.Code) != "" {
			step.Action = "test"
		}
	case len(c.paths) > 0:
		paths := slices.Clone(c.paths)
		slices.Sort(paths)
		raw, _ := json.Marshal(slices.Compact(paths))
		target = string(raw)
	}
	return loopMineObservation{step: step, target: target}
}

func (r *loopMineRun) finishProviderSegment(replay *loopProviderReplay) {
	observations := make([]loopMineObservation, 0, len(replay.calls))
	for _, call := range replay.calls {
		observation := call.observation()
		step := observation.step
		if step.Kind == "tool" {
			r.counts.ToolCalls++
		} else {
			r.counts.ProviderErrors++
		}
		if step.Kind == "provider_error" || step.Outcome == "denied" || step.Outcome == "failed" || step.Subtype != "" {
			r.count(loopMineKey{step}, 1)
		}
		observations = append(observations, observation)
	}
	r.observeWindows(observations)
}

func mineToolAction(action, name string) string {
	switch action {
	case "read", "write", "exec", "search":
		return action
	default:
		return normalizeToolAction(name)
	}
}

func mineToolOutcome(ev ParsedEvent, tool *ToolEvent) (string, string) {
	if tool.Denied {
		return "denied", mineDenyCode(tool.DenyCode)
	}
	if !ev.IsError && (tool.ExitCode == nil || *tool.ExitCode == 0) {
		return "success", ""
	}
	if tool.Failure != nil {
		switch tool.Failure.Kind {
		case FailureKindSandboxBlocked, FailureKindEnvironmentBlocked, FailureKindDockerBlocked:
			return "failed", string(tool.Failure.Kind)
		}
	}
	return "failed", mineFailureDigest(tool.FailureDigest)
}

func mineDenyCode(code string) string {
	if slices.Contains(explicitDenyRuleCodes, code) {
		return code
	}
	switch code {
	case "hook_denied", "permission_denied", "rejected", "denied", acp.ReasonMissingToolCall:
		return code
	default:
		return "denied"
	}
}

func mineTestFailureKind(kind string) string {
	switch kind {
	case FailureKindBuildError, FailureKindAssertion, FailureKindPanic, FailureKindTimeout, FailureKindExitNonZero:
		return kind
	default:
		return ""
	}
}

func mineFailureDigest(digest *TestFailureDigest) string {
	if digest == nil {
		return ""
	}
	return mineTestFailureKind(digest.FailureKind)
}

func episodeMineCoverage(trace EpisodeTrace) loopMineCoverage {
	if trace.Truncated {
		return mineEpisodeTruncated
	}
	switch trace.Coverage {
	case LedgerCoverageFull:
		return mineEpisodeFull
	case LedgerCoveragePartialNoReads:
		return mineEpisodePartial
	default:
		return mineEpisodeNone
	}
}

func (r *loopMineRun) observeEpisode(trace EpisodeTrace) {
	points := slices.Clone(trace.TurningPoints)
	slices.SortStableFunc(points, func(a, b TurningPoint) int { return cmp.Compare(a.Step, b.Step) })
	var segment []loopMineObservation
	lastStep := 0
	for _, point := range points {
		step := mineTurningPoint(point)
		if step.Kind != "" {
			r.counts.TurningPoints++
			if step.Kind != TPTestPass {
				r.count(loopMineKey{step}, max(point.Repeat, 1))
			}
		}
		if r.coverage != mineEpisodeFull {
			continue
		}
		if step.Kind == "" || point.Step <= 0 || point.Step-1 > lastStep {
			r.observeWindows(segment)
			segment = segment[:0]
		}
		if step.Kind != "" && point.Step > 0 {
			segment = append(segment, loopMineObservation{step: step})
		}
		lastStep = point.Step
	}
	r.observeWindows(segment)
	for _, arc := range trace.TestArcs {
		switch arc.Status {
		case ArcStatusResolved, ArcStatusUnresolved:
			r.counts.TestArcs++
			r.count(loopMineKey{{
				Kind: "test_arc", Outcome: arc.Status, Code: mineFailureDigest(arc.Failure),
				Subtype: minePivotKind(arc.PivotKind),
			}}, 1)
		}
	}
}

func mineTurningPoint(point TurningPoint) LoopMiningStep {
	step := LoopMiningStep{Kind: point.Kind}
	switch point.Kind {
	case TPTestFail:
		step.Code = mineFailureDigest(point.Failure)
	case TPPivot:
		step.Subtype = minePivotKind(point.Subtype)
	case TPHookDeny:
		step.Code = mineDenyCode(point.Code)
	case TPAbandonedEdit:
		switch point.Subtype {
		case AbandonedRevertedTracked, AbandonedDeletedNew:
			step.Subtype = point.Subtype
		}
	case TPRotTrigger:
		switch point.Subtype {
		case RotLevelWarn, RotLevelCompact, RotLevelAbort:
			step.Subtype = point.Subtype
		}
		switch point.Code {
		case RotCodeEditThrashing, RotCodeEditFailLoop, RotCodeDeniedLoop,
			RotCodeIdenticalLoop, RotCodeBlindEditBurst, RotCodeContextPressure:
			step.Code = point.Code
		}
	case TPTestPass, TPExplicitRevert, TPBlindEdit:
	default:
		return LoopMiningStep{}
	}
	return step
}

func minePivotKind(kind string) string {
	switch kind {
	case PivotFocusShift, PivotAbandonedBranch, PivotLocalFix:
		return kind
	default:
		return ""
	}
}
