package coordination

import (
	"encoding/json"
	"maps"

	"vernier/internal/coordinator"
)

func mergeRunLedgerSnapshots(priors []coordinator.RunLedgerSnapshot, cur coordinator.RunLedgerSnapshot) coordinator.RunLedgerSnapshot {
	if len(priors) == 0 {
		return cur
	}
	all := make([]coordinator.RunLedgerSnapshot, 0, len(priors)+1)
	all = append(all, priors...)
	if cur.SchemaVersion > 0 || cur.ToolCallsTotal > 0 || cur.Coverage != "" {
		all = append(all, cur)
	}
	if len(all) == 0 {
		return cur
	}
	out := coordinator.RunLedgerSnapshot{
		SchemaVersion: coordinator.RunLedgerSchemaVersion,
		Coverage:      coordinator.LedgerCoverageNone,
	}
	var blindSum int
	hasBlind := false
	reasons := make(map[string]int)
	sev := map[string]int{coordinator.RotLevelNone: 0, coordinator.RotLevelWarn: 1, coordinator.RotLevelCompact: 2, coordinator.RotLevelAbort: 3}
	for _, s := range all {
		if s.Coverage == coordinator.LedgerCoverageFull || (out.Coverage == coordinator.LedgerCoverageNone && s.Coverage != "") {
			out.Coverage = s.Coverage
		}
		out.ToolCallsTotal += s.ToolCallsTotal
		out.ToolErrorsTotal += s.ToolErrorsTotal
		out.FilesRead = max(out.FilesRead, s.FilesRead)
		out.FilesWritten = max(out.FilesWritten, s.FilesWritten)
		out.WriteOps += s.WriteOps
		if s.BlindEdits != nil {
			hasBlind = true
			blindSum += *s.BlindEdits
		}
		out.DeniedActions += s.DeniedActions
		for k, v := range s.DenyReasons {
			reasons[k] += v
		}
		out.TestRuns += s.TestRuns
		out.TestRunsPassed += s.TestRunsPassed
		out.TestRunsFailed += s.TestRunsFailed
		out.EditFailLoops += s.EditFailLoops
		out.EditsAfterLastTest = s.EditsAfterLastTest
		out.MaxSameFileEdits = max(out.MaxSameFileEdits, s.MaxSameFileEdits)
		if sev[s.Rot.Level] >= sev[out.Rot.Level] && s.Rot.Level != "" {
			out.Rot = s.Rot
		}
		if s.Rot.IdenticalLoops > out.Rot.IdenticalLoops {
			out.Rot.IdenticalLoops = s.Rot.IdenticalLoops
		}
		if s.Rot.StepInputTokens > out.Rot.StepInputTokens {
			out.Rot.StepInputTokens = s.Rot.StepInputTokens
		}
		if s.Rot.ContextWindowPct > out.Rot.ContextWindowPct {
			out.Rot.ContextWindowPct = s.Rot.ContextWindowPct
		}
	}
	if hasBlind {
		out.BlindEdits = &blindSum
	}
	if len(reasons) > 0 {
		out.DenyReasons = maps.Clone(reasons)
	}
	return out
}

// runLedgerPayload adds optional calibration evidence to the existing ledger schema.
type runLedgerPayload struct {
	coordinator.RunLedgerSnapshot
	AutoCompactions int                      `json:"auto_compactions,omitempty"`
	RotAborted      bool                     `json:"rot_aborted,omitempty"`
	RotAborts       int                      `json:"rot_aborts,omitempty"`
	RecordedTurns   *int                     `json:"recorded_turns,omitempty"`
	Episode         *episodeLedgerIndicators `json:"episode,omitempty"`
}

type episodeLedgerIndicators struct {
	SchemaVersion      int    `json:"schema_version"`
	Coverage           string `json:"coverage"`
	Truncated          bool   `json:"truncated,omitempty"`
	TotalSteps         *int   `json:"total_steps,omitempty"`
	TestRuns           *int   `json:"test_runs,omitempty"`
	TestRunsPassed     *int   `json:"test_runs_passed,omitempty"`
	TestRunsFailed     *int   `json:"test_runs_failed,omitempty"`
	EditsAfterLastTest *int   `json:"edits_after_last_test,omitempty"`
	TurningPoints      *int   `json:"turning_points,omitempty"`
	TestArcs           *int   `json:"test_arcs,omitempty"`
	AbandonedEdits     *int   `json:"abandoned_edits,omitempty"`
	FocusShifts        *int   `json:"focus_shifts,omitempty"`
	BlindEditFiles     *int   `json:"blind_edit_files,omitempty"`
}

func episodeIndicators(trace coordinator.EpisodeTrace) *episodeLedgerIndicators {
	out := &episodeLedgerIndicators{
		SchemaVersion: trace.SchemaVersion,
		Coverage:      trace.Coverage,
		Truncated:     trace.Truncated,
	}
	if trace.Coverage != coordinator.LedgerCoverageFull && trace.Coverage != coordinator.LedgerCoveragePartialNoReads {
		return out
	}
	out.TotalSteps = &trace.TotalSteps
	out.TestRuns = &trace.TestRuns
	out.TestRunsPassed = &trace.TestRunsPassed
	out.TestRunsFailed = &trace.TestRunsFailed
	out.EditsAfterLastTest = &trace.EditsAfterLastTest
	// Compaction of the trace can omit entries from these lists.
	if !trace.Truncated {
		out.TurningPoints = new(len(trace.TurningPoints))
		out.TestArcs = new(len(trace.TestArcs))
		out.AbandonedEdits = new(len(trace.AbandonedEdits))
		focusShifts := 0
		for _, arc := range trace.TestArcs {
			if arc.PivotKind == coordinator.PivotFocusShift {
				focusShifts++
			}
		}
		out.FocusShifts = &focusShifts
		if trace.Coverage == coordinator.LedgerCoverageFull {
			out.BlindEditFiles = new(len(trace.BlindEditFiles))
		}
	}
	return out
}

func (ad *ActiveDispatch) marshalWorkerRunLedgerJSON(
	snap coordinator.RunLedgerSnapshot, autoCompactions int, rotAborted bool, turns *int,
) json.RawMessage {
	payload := runLedgerPayload{RunLedgerSnapshot: snap, AutoCompactions: autoCompactions, RotAborted: rotAborted, RecordedTurns: turns}
	if trace, ok := ad.FinalizedEpisode(); ok {
		payload.Episode = episodeIndicators(trace)
	}
	return ad.withEpisodeRetrospective(payload.marshalJSON())
}

func marshalRunLedgerJSON(snap coordinator.RunLedgerSnapshot, autoCompactions int, rotAborted bool) json.RawMessage {
	return (runLedgerPayload{RunLedgerSnapshot: snap, AutoCompactions: autoCompactions, RotAborted: rotAborted}).marshalJSON()
}

func (p runLedgerPayload) marshalJSON() json.RawMessage {
	p.AutoCompactions = max(p.AutoCompactions, 0)
	if p.RotAborted {
		p.RotAborts = 1
	}
	if p.SchemaVersion == 0 && p.Coverage == "" && p.ToolCallsTotal == 0 && p.AutoCompactions == 0 &&
		!p.RotAborted && p.Rot.Level == "" && p.RecordedTurns == nil && p.Episode == nil {
		return json.RawMessage(`{}`)
	}
	if p.SchemaVersion == 0 {
		p.SchemaVersion = coordinator.RunLedgerSchemaVersion
	}
	if raw, err := json.Marshal(p); err == nil && len(raw) <= coordinator.MaxRunLedgerBytes {
		return raw
	}
	// Try the existing ledger compaction before dropping optional details.
	if compact, err := p.RunLedgerSnapshot.MarshalCompactJSON(); err == nil && len(compact) <= coordinator.MaxRunLedgerBytes {
		var snap coordinator.RunLedgerSnapshot
		if err := json.Unmarshal(compact, &snap); err == nil {
			p.RunLedgerSnapshot = snap
			if raw, err := json.Marshal(p); err == nil && len(raw) <= coordinator.MaxRunLedgerBytes {
				return raw
			}
		}
	}
	// Preserve numeric evidence when variable-length metadata consumes the budget.
	p.DenyReasons = nil
	p.Rot.Advice = ""
	raw, err := json.Marshal(p)
	if err != nil || len(raw) > coordinator.MaxRunLedgerBytes {
		return json.RawMessage(`{}`)
	}
	return raw
}
