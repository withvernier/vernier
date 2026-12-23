package coord

import (
	"cmp"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"
)

const (
	HedwigReliabilityHalfLife   = 30 * 24 * time.Hour
	HedwigMinRecentDecidedParts = 8
)

// ReliabilityObservation is one worker run with a stable ID. Optional fields
// distinguish unavailable measurements from recorded zeros and false values.
// Callers select the project and skill revision before aggregating.
type ReliabilityObservation struct {
	ID            string               `json:"id"`
	RecordedAt    time.Time            `json:"recorded_at"`
	Workload      ReliabilityWorkload  `json:"workload"`
	RunnerProfile string               `json:"runner_profile"`
	SkillSHA      string               `json:"skill_sha,omitempty"`
	FirstDecision *ReliabilityDecision `json:"first_decision,omitempty"`
	RecordedTurns *int                 `json:"recorded_turns,omitempty"`
	Retry         *bool                `json:"retry,omitempty"`
	Loop          *bool                `json:"loop,omitempty"`
	Tools         *ReliabilityTools    `json:"tools,omitempty"`
	WallTimeMS    *int64               `json:"wall_time_ms,omitempty"`
}

// ReliabilityDecision belongs only to the run linked to the part's first
// decided review. Later runs for that part can contribute stability measurements.
type ReliabilityDecision struct {
	At       time.Time `json:"at"`
	Approved bool      `json:"approved"`
}

// ReliabilityTools reports tool calls and errors from the same coverage.
type ReliabilityTools struct {
	Calls  int64 `json:"calls"`
	Errors int64 `json:"errors"`
}

// ReliabilityMetric has a raw denominator and its decayed equivalent. Ratios
// range from 0 to 1. A zero recent-equivalent denominator means Value is unavailable.
type ReliabilityMetric struct {
	Value            float64 `json:"value"`
	Denominator      int64   `json:"denominator"`
	RecentEquivalent float64 `json:"recent_equivalent"`
}

// ReliabilityCohort groups measurements by workload and recorded runner profile.
// An empty RunnerProfile denotes a run whose profile is unknown.
type ReliabilityCohort struct {
	Workload       ReliabilityWorkload `json:"workload"`
	RunnerProfile  string              `json:"runner_profile"`
	FirstPassYield ReliabilityMetric   `json:"first_pass_yield"`
	MeanTurns      ReliabilityMetric   `json:"mean_turns"`
	RetryIncidence ReliabilityMetric   `json:"retry_incidence"`
	LoopIncidence  ReliabilityMetric   `json:"loop_incidence"`
	ToolErrorRate  ReliabilityMetric   `json:"tool_error_rate"`
	MedianWallMS   ReliabilityMetric   `json:"median_wall_ms"`
}

type reliabilityCohortKey struct {
	workload ReliabilityWorkload
	profile  string
}

// AggregateHedwigReliability computes a deterministic snapshot of worker
// history. First-pass yield ages from the review decision. The other metrics
// age from the worker record. An as-of time of zero yields an empty snapshot.
func AggregateHedwigReliability(asOf time.Time, observations []ReliabilityObservation) []ReliabilityCohort {
	rows := uniqueReliabilityObservations(asOf, observations)
	accumulators := make(map[reliabilityCohortKey]*reliabilityAccumulator)
	// Fix accumulation order so floating-point results survive a shuffled input.
	for _, id := range slices.Sorted(maps.Keys(rows)) {
		row := rows[id]
		key := reliabilityCohortKey{workload: row.Workload, profile: row.RunnerProfile}
		acc := accumulators[key]
		if acc == nil {
			acc = &reliabilityAccumulator{}
			accumulators[key] = acc
		}
		acc.add(asOf, row)
	}

	cohorts := make([]ReliabilityCohort, 0, len(accumulators))
	for key, acc := range accumulators {
		cohorts = append(cohorts, acc.cohort(key))
	}
	slices.SortFunc(cohorts, compareReliabilityCohorts)
	return cohorts
}

// Duplicate records collapse by run ID. Conflicting records for the same ID
// are discarded, so ordering cannot select a more favorable result.
func uniqueReliabilityObservations(asOf time.Time, observations []ReliabilityObservation) map[string]ReliabilityObservation {
	rows := make(map[string]ReliabilityObservation)
	conflicts := make(map[string]bool)
	for _, row := range observations {
		if asOf.IsZero() || strings.TrimSpace(row.ID) == "" || row.RecordedAt.IsZero() || row.RecordedAt.After(asOf) {
			continue
		}
		row.Workload = row.Workload.normalized()
		row.RunnerProfile = strings.TrimSpace(row.RunnerProfile)
		row.RecordedAt = row.RecordedAt.UTC()
		if decision := row.FirstDecision; decision != nil {
			row.FirstDecision = nil
			if !decision.At.IsZero() && !decision.At.After(asOf) {
				row.FirstDecision = &ReliabilityDecision{At: decision.At.UTC(), Approved: decision.Approved}
			}
		}
		if conflicts[row.ID] {
			continue
		}
		if existing, ok := rows[row.ID]; ok && !reflect.DeepEqual(existing, row) {
			delete(rows, row.ID)
			conflicts[row.ID] = true
			continue
		}
		rows[row.ID] = row
	}
	return rows
}

func compareReliabilityCohorts(a, b ReliabilityCohort) int {
	return cmp.Or(
		cmp.Compare(a.Workload.Subsystem, b.Workload.Subsystem),
		cmp.Compare(a.Workload.Language, b.Workload.Language),
		cmp.Compare(a.Workload.TaskKind, b.Workload.TaskKind),
		cmp.Compare(a.Workload.DiffSize, b.Workload.DiffSize),
		cmp.Compare(a.RunnerProfile, b.RunnerProfile),
	)
}

type reliabilityRatio struct {
	total       float64
	denominator int64
	recent      float64
}

func (r *reliabilityRatio) add(num, den int64, weight float64) {
	r.total += float64(num) * weight
	r.denominator += den
	r.recent += float64(den) * weight
}

func (r *reliabilityRatio) addBool(value bool, weight float64) {
	var n int64
	if value {
		n = 1
	}
	r.add(n, 1, weight)
}

func (r reliabilityRatio) metric() ReliabilityMetric {
	m := ReliabilityMetric{Denominator: r.denominator, RecentEquivalent: r.recent}
	if r.recent > 0 {
		m.Value = r.total / r.recent
	}
	return m
}

type reliabilityWallSample struct {
	ms     int64
	weight float64
}

type reliabilityAccumulator struct {
	firstPass, turns, retries, loops, tools reliabilityRatio
	wall                                    []reliabilityWallSample
}

func reliabilityWeight(asOf, at time.Time) float64 {
	return math.Exp2(-float64(asOf.Sub(at)) / float64(HedwigReliabilityHalfLife))
}

func (a *reliabilityAccumulator) add(asOf time.Time, row ReliabilityObservation) {
	if d := row.FirstDecision; d != nil {
		a.firstPass.addBool(d.Approved, reliabilityWeight(asOf, d.At))
	}
	weight := reliabilityWeight(asOf, row.RecordedAt)
	if row.RecordedTurns != nil && *row.RecordedTurns >= 0 {
		a.turns.add(int64(*row.RecordedTurns), 1, weight)
	}
	if row.Retry != nil {
		a.retries.addBool(*row.Retry, weight)
	}
	if row.Loop != nil {
		a.loops.addBool(*row.Loop, weight)
	}
	if t := row.Tools; t != nil && t.Calls > 0 && t.Errors >= 0 && t.Errors <= t.Calls {
		a.tools.add(t.Errors, t.Calls, weight)
	}
	if row.WallTimeMS != nil && *row.WallTimeMS >= 0 {
		a.wall = append(a.wall, reliabilityWallSample{ms: *row.WallTimeMS, weight: weight})
	}
}

func (a *reliabilityAccumulator) cohort(key reliabilityCohortKey) ReliabilityCohort {
	return ReliabilityCohort{
		Workload:       key.workload,
		RunnerProfile:  key.profile,
		FirstPassYield: a.firstPass.metric(),
		MeanTurns:      a.turns.metric(),
		RetryIncidence: a.retries.metric(),
		LoopIncidence:  a.loops.metric(),
		ToolErrorRate:  a.tools.metric(),
		MedianWallMS:   reliabilityWallMedian(a.wall),
	}
}

func reliabilityWallMedian(samples []reliabilityWallSample) ReliabilityMetric {
	m := ReliabilityMetric{Denominator: int64(len(samples))}
	for _, sample := range samples {
		m.RecentEquivalent += sample.weight
	}
	if m.RecentEquivalent == 0 {
		return m
	}

	slices.SortStableFunc(samples, func(a, b reliabilityWallSample) int { return cmp.Compare(a.ms, b.ms) })
	half := m.RecentEquivalent / 2
	var cumulative float64
	for i, sample := range samples {
		if sample.weight == 0 {
			continue
		}
		cumulative += sample.weight
		if cumulative >= half {
			m.Value = float64(sample.ms)
			if cumulative == half {
				for _, next := range samples[i+1:] {
					if next.weight > 0 {
						m.Value = m.Value/2 + float64(next.ms)/2
						break
					}
				}
			}
			break
		}
	}
	return m
}
