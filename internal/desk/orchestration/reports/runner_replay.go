package reports

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
)

const (
	runnerReplayVersion = 1
	maxReplayBytes      = 32 << 20
	maxReplayCandidates = 64
)

const (
	replayComparable   = "comparable"
	replayPartial      = "partial_evidence"
	replayInsufficient = "insufficient_evidence"
)

type replayCandidate struct {
	Profile  string `json:"runner_profile"`
	SkillSHA string `json:"skill_sha"`
}

type replayBundle struct {
	SchemaVersion int               `json:"schema_version"`
	AsOf          time.Time         `json:"as_of"`
	Candidates    []replayCandidate `json:"candidates,omitempty"`
	Records       []json.RawMessage `json:"records"`
}

type replayRecord struct {
	replayCandidate
	ID            string                    `json:"id"`
	RecordedAt    time.Time                 `json:"recorded_at"`
	Workload      coord.ReliabilityWorkload `json:"workload"`
	FirstReview   *replayReview             `json:"first_review,omitempty"`
	RecordedTurns *int                      `json:"recorded_turns,omitempty"`
	Retry         *bool                     `json:"retry,omitempty"`
	Loop          *bool                     `json:"loop,omitempty"`
	Tools         *coord.ReliabilityTools   `json:"tools,omitempty"`
	WallTimeMS    *int64                    `json:"wall_time_ms,omitempty"`
	Episode       coordinator.EpisodeTrace  `json:"episode"`
}

type replayReview struct {
	At      time.Time `json:"at"`
	Outcome string    `json:"outcome"`
}

type replayCoverage struct {
	Episodes          int `json:"episodes"`
	Full              int `json:"full"`
	PartialNoReads    int `json:"partial_no_reads"`
	None              int `json:"none"`
	Truncated         int `json:"truncated"`
	Difficult         int `json:"difficult"`
	UnknownDifficulty int `json:"unknown_difficulty"`
}

type replayStratum struct {
	coord.ReliabilityCohort
	DifficultOnly bool           `json:"difficult_only"`
	Coverage      replayCoverage `json:"coverage"`
	TestFailures  int            `json:"episodes_with_failed_tests"`
	TestSamples   int            `json:"episodes_with_test_outcomes"`
}

type replayCandidateReport struct {
	replayCandidate
	Status   string          `json:"status"`
	Coverage replayCoverage  `json:"coverage"`
	Strata   []replayStratum `json:"strata"`
}

type replayDelta struct {
	Workload             coord.ReliabilityWorkload `json:"workload"`
	DifficultOnly        bool                      `json:"difficult_only"`
	FirstPassYield       *float64                  `json:"first_pass_yield"`
	MeanTurns            *float64                  `json:"mean_turns"`
	RetryIncidence       *float64                  `json:"retry_incidence"`
	LoopIncidence        *float64                  `json:"loop_incidence"`
	ToolErrorRate        *float64                  `json:"tool_error_rate"`
	MedianWallMS         *float64                  `json:"median_wall_ms"`
	TestFailureIncidence *float64                  `json:"test_failure_incidence"`
}

type replayComparison struct {
	Left         replayCandidate `json:"left"`
	Right        replayCandidate `json:"right"`
	Status       string          `json:"status"`
	Reason       string          `json:"reason,omitempty"`
	SharedStrata []replayDelta   `json:"shared_strata"`
}

type RunnerReplayReport struct {
	SchemaVersion      int                     `json:"schema_version"`
	AsOf               time.Time               `json:"as_of"`
	Status             string                  `json:"status"`
	InputRecords       int                     `json:"input_records"`
	Coverage           replayCoverage          `json:"coverage"`
	InvalidRecords     map[string]int          `json:"invalid_records"`
	DuplicateRecords   int                     `json:"duplicate_records"`
	ConflictingIDs     int                     `json:"conflicting_ids"`
	ConflictingRecords int                     `json:"conflicting_records"`
	Candidates         []replayCandidateReport `json:"candidates"`
	Comparisons        []replayComparison      `json:"comparisons"`
}

// ReplayRunnerCalibration scores saved observations in memory using the bundle's clock.
func ReplayRunnerCalibration(in io.Reader) (RunnerReplayReport, error) {
	data, err := io.ReadAll(io.LimitReader(in, maxReplayBytes+1))
	if err != nil {
		return RunnerReplayReport{}, err
	}
	if len(data) > maxReplayBytes {
		return RunnerReplayReport{}, errors.New("bundle exceeds 32 MiB")
	}
	var bundle replayBundle
	if err := decodeReplayJSON(data, &bundle); err != nil {
		return RunnerReplayReport{}, err
	}
	if bundle.SchemaVersion != runnerReplayVersion {
		return RunnerReplayReport{}, fmt.Errorf("unsupported schema_version %d", bundle.SchemaVersion)
	}
	if bundle.AsOf.IsZero() || bundle.Records == nil {
		return RunnerReplayReport{}, errors.New("as_of and a records array are required")
	}
	bundle.AsOf = bundle.AsOf.UTC()
	report := RunnerReplayReport{
		SchemaVersion: runnerReplayVersion, AsOf: bundle.AsOf, InputRecords: len(bundle.Records),
		Status: replayInsufficient, InvalidRecords: make(map[string]int),
		Comparisons: make([]replayComparison, 0),
	}
	records := report.uniqueRecords(bundle)
	candidates, err := selectReplayCandidates(bundle.Candidates, records)
	if err != nil {
		return RunnerReplayReport{}, err
	}
	report.Candidates = make([]replayCandidateReport, 0, len(candidates))
	for _, candidate := range candidates {
		report.Candidates = append(report.Candidates, summarizeReplayCandidate(candidate, records[candidate], bundle.AsOf))
	}
	for i, left := range report.Candidates {
		for _, right := range report.Candidates[i+1:] {
			comparison := compareReplayCandidates(left, right)
			report.Comparisons = append(report.Comparisons, comparison)
			switch comparison.Status {
			case replayComparable:
				report.Status = replayComparable
			case replayPartial:
				if report.Status == replayInsufficient {
					report.Status = replayPartial
				}
			}
		}
	}
	return report, nil
}

func decodeReplayJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF {
		return errors.New("expected a single JSON value")
	}
	return nil
}

func (r *RunnerReplayReport) uniqueRecords(bundle replayBundle) map[replayCandidate][]replayRecord {
	type occurrence struct {
		record   replayRecord
		count    int
		conflict bool
	}
	byID := make(map[string]occurrence)
	for _, raw := range bundle.Records {
		var record replayRecord
		if err := decodeReplayJSON(raw, &record); err != nil {
			r.InvalidRecords["invalid_record_json"]++
			continue
		}
		if reason := record.validate(bundle.AsOf); reason != "" {
			r.InvalidRecords[reason]++
			continue
		}
		entry := byID[record.ID]
		if entry.count == 0 {
			entry.record = record
		} else if !entry.conflict && !reflect.DeepEqual(entry.record, record) {
			entry.conflict = true
		}
		entry.count++
		byID[record.ID] = entry
	}

	records := make(map[replayCandidate][]replayRecord)
	for _, entry := range byID {
		if entry.conflict {
			r.ConflictingIDs++
			r.ConflictingRecords += entry.count
			continue
		}
		r.DuplicateRecords += entry.count - 1
		record := entry.record
		r.Coverage.add(record.Episode)
		records[record.replayCandidate] = append(records[record.replayCandidate], record)
	}
	return records
}

func (c *replayCandidate) normalize() bool {
	c.Profile, c.SkillSHA = strings.TrimSpace(c.Profile), strings.TrimSpace(c.SkillSHA)
	return c.Profile != "" && c.SkillSHA != ""
}

func (r *replayRecord) validate(asOf time.Time) string {
	r.ID = strings.TrimSpace(r.ID)
	r.RecordedAt = r.RecordedAt.UTC()
	w := &r.Workload
	w.Subsystem, w.Language = strings.TrimSpace(w.Subsystem), strings.TrimSpace(w.Language)
	w.TaskKind, w.DiffSize = strings.TrimSpace(w.TaskKind), strings.TrimSpace(w.DiffSize)
	if !r.replayCandidate.normalize() || r.ID == "" || r.RecordedAt.IsZero() || r.RecordedAt.After(asOf) ||
		w.Subsystem == "" || w.Language == "" || w.TaskKind == "" || w.DiffSize == "" {
		return "invalid_metadata"
	}
	if review := r.FirstReview; review != nil {
		review.At = review.At.UTC()
		if review.At.IsZero() || review.At.After(asOf) || (review.Outcome != "approve" && review.Outcome != "return") {
			return "invalid_first_review"
		}
	}
	if (r.RecordedTurns != nil && *r.RecordedTurns < 0) || (r.WallTimeMS != nil && *r.WallTimeMS < 0) {
		return "invalid_stability_metadata"
	}
	if t := r.Tools; t != nil && (t.Calls < 0 || t.Calls > math.MaxInt32 || t.Errors < 0 || t.Errors > t.Calls) {
		return "invalid_stability_metadata"
	}
	e := r.Episode
	switch e.Coverage {
	case coordinator.LedgerCoverageFull, coordinator.LedgerCoveragePartialNoReads, coordinator.LedgerCoverageNone:
	default:
		return "invalid_episode"
	}
	if e.SchemaVersion != coordinator.EpisodeSchemaVersion || e.TotalSteps < 0 || e.EditsAfterLastTest < 0 ||
		e.TestRuns < 0 || e.TestRunsFailed < 0 || e.TestRunsFailed > e.TestRuns ||
		e.TestRunsPassed < 0 || e.TestRunsPassed != e.TestRuns-e.TestRunsFailed {
		return "invalid_episode"
	}
	return ""
}

func selectReplayCandidates(requested []replayCandidate, records map[replayCandidate][]replayRecord) ([]replayCandidate, error) {
	selected := make(map[replayCandidate]bool)
	for _, candidate := range requested {
		if !candidate.normalize() {
			return nil, errors.New("each candidate requires runner_profile and skill_sha")
		}
		selected[candidate] = true
	}
	if len(selected) == 0 {
		for candidate := range records {
			selected[candidate] = true
		}
	}
	if len(selected) > maxReplayCandidates {
		return nil, fmt.Errorf("select at most %d candidates in the bundle", maxReplayCandidates)
	}
	return slices.SortedFunc(maps.Keys(selected), func(a, b replayCandidate) int {
		return cmp.Or(cmp.Compare(a.Profile, b.Profile), cmp.Compare(a.SkillSHA, b.SkillSHA))
	}), nil
}

func difficultEpisode(episode coordinator.EpisodeTrace) bool {
	if episode.TestRunsFailed > 0 || len(episode.AbandonedEdits) > 0 {
		return true
	}
	for _, arc := range episode.TestArcs {
		if arc.PivotKind == coordinator.PivotFocusShift || arc.Status == coordinator.ArcStatusUnresolved {
			return true
		}
	}
	for _, point := range episode.TurningPoints {
		switch point.Kind {
		case coordinator.TPHookDeny, coordinator.TPRotTrigger, coordinator.TPAbandonedEdit, coordinator.TPTestFail:
			return true
		case coordinator.TPPivot:
			if point.Subtype == coordinator.PivotFocusShift {
				return true
			}
		}
	}
	return false
}

func (c *replayCoverage) add(episode coordinator.EpisodeTrace) {
	c.Episodes++
	switch episode.Coverage {
	case coordinator.LedgerCoverageFull:
		c.Full++
	case coordinator.LedgerCoveragePartialNoReads:
		c.PartialNoReads++
	case coordinator.LedgerCoverageNone:
		c.None++
	}
	if episode.Truncated {
		c.Truncated++
	}
	if difficultEpisode(episode) {
		c.Difficult++
	} else if episode.Coverage != coordinator.LedgerCoverageFull || episode.Truncated {
		c.UnknownDifficulty++
	}
}

func (r replayRecord) observation() coord.ReliabilityObservation {
	row := coord.ReliabilityObservation{
		ID: r.ID, RecordedAt: r.RecordedAt, RunnerProfile: r.Profile, SkillSHA: r.SkillSHA, Workload: r.Workload,
		RecordedTurns: r.RecordedTurns, Retry: r.Retry, Loop: r.Loop, Tools: r.Tools, WallTimeMS: r.WallTimeMS,
	}
	if r.FirstReview != nil {
		row.FirstDecision = &coord.ReliabilityDecision{At: r.FirstReview.At, Approved: r.FirstReview.Outcome == "approve"}
	}
	return row
}

func summarizeReplayCandidate(candidate replayCandidate, records []replayRecord, asOf time.Time) replayCandidateReport {
	result := replayCandidateReport{replayCandidate: candidate, Status: "recorded", Strata: make([]replayStratum, 0)}
	if len(records) == 0 {
		result.Status = replayInsufficient
		return result
	}
	for _, record := range records {
		result.Coverage.add(record.Episode)
	}
	for _, difficultOnly := range []bool{false, true} {
		var observations []coord.ReliabilityObservation
		stats := make(map[coord.ReliabilityWorkload]replayStratum)
		for _, record := range records {
			if difficultOnly && !difficultEpisode(record.Episode) {
				continue
			}
			observations = append(observations, record.observation())
			stratum := stats[record.Workload]
			stratum.Coverage.add(record.Episode)
			if record.Episode.TestRuns > 0 && record.Episode.Coverage != coordinator.LedgerCoverageNone {
				stratum.TestSamples++
				if record.Episode.TestRunsFailed > 0 {
					stratum.TestFailures++
				}
			}
			stats[record.Workload] = stratum
		}
		for _, cohort := range coord.AggregateHedwigReliability(asOf, observations) {
			row := stats[cohort.Workload]
			row.ReliabilityCohort = cohort
			row.DifficultOnly = difficultOnly
			result.Strata = append(result.Strata, row)
		}
	}
	return result
}

func compareReplayCandidates(left, right replayCandidateReport) replayComparison {
	comparison := replayComparison{
		Left: left.replayCandidate, Right: right.replayCandidate,
		Status: replayInsufficient, SharedStrata: make([]replayDelta, 0),
	}
	if left.Coverage.Episodes == 0 || right.Coverage.Episodes == 0 {
		comparison.Reason = "candidate_absent"
		return comparison
	}
	type stratumKey struct {
		workload  coord.ReliabilityWorkload
		difficult bool
	}
	rightStrata := make(map[stratumKey]replayStratum, len(right.Strata))
	for _, row := range right.Strata {
		rightStrata[stratumKey{row.Workload, row.DifficultOnly}] = row
	}
	var hasYield, hasStability bool
	for _, row := range left.Strata {
		w := row.Workload
		if slices.Contains([]string{w.Subsystem, w.Language, w.TaskKind, w.DiffSize}, coord.ReliabilityUnknown) {
			continue
		}
		if peer, ok := rightStrata[stratumKey{w, row.DifficultOnly}]; ok {
			delta := compareReplayStratum(row, peer)
			comparison.SharedStrata = append(comparison.SharedStrata, delta)
			hasYield = hasYield || delta.FirstPassYield != nil
			hasStability = hasStability || delta.MeanTurns != nil || delta.RetryIncidence != nil ||
				delta.LoopIncidence != nil || delta.ToolErrorRate != nil || delta.MedianWallMS != nil ||
				delta.TestFailureIncidence != nil
		}
	}
	switch {
	case hasYield && hasStability:
		comparison.Status = replayComparable
	case hasYield || hasStability:
		comparison.Status = replayPartial
		comparison.Reason = "missing_shared_yield_or_stability"
	case len(comparison.SharedStrata) == 0:
		comparison.Reason = "no_common_workload"
	default:
		comparison.Reason = "no_shared_metric_samples"
	}
	return comparison
}

func compareReplayStratum(left, right replayStratum) replayDelta {
	delta := replayDelta{
		Workload: left.Workload, DifficultOnly: left.DifficultOnly,
		FirstPassYield: replayMetricDelta(left.FirstPassYield, right.FirstPassYield),
		MeanTurns:      replayMetricDelta(left.MeanTurns, right.MeanTurns),
		RetryIncidence: replayMetricDelta(left.RetryIncidence, right.RetryIncidence),
		LoopIncidence:  replayMetricDelta(left.LoopIncidence, right.LoopIncidence),
		ToolErrorRate:  replayMetricDelta(left.ToolErrorRate, right.ToolErrorRate),
		MedianWallMS:   replayMetricDelta(left.MedianWallMS, right.MedianWallMS),
	}
	if left.TestSamples > 0 && right.TestSamples > 0 {
		delta.TestFailureIncidence = new(float64(left.TestFailures)/float64(left.TestSamples) -
			float64(right.TestFailures)/float64(right.TestSamples))
	}
	return delta
}

func replayMetricDelta(left, right coord.ReliabilityMetric) *float64 {
	if left.RecentEquivalent == 0 || right.RecentEquivalent == 0 {
		return nil
	}
	return new(left.Value - right.Value)
}
