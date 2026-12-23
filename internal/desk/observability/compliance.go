package observability

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/metricsdb"
)

const complianceQueryRowLimit = 5000

// ComplianceMetrics aggregates Desk workflow compliance signals across a time window.
type ComplianceMetrics struct {
	RepeatedStartParts    int64   `json:"repeated_start_parts" doc:"Количество частей (task, part) с более чем одним запуском (повторный start)"`
	TotalReturns          int64   `json:"total_returns" doc:"Общее число возвратов частей на доработку (включая возвраты A4)"`
	ReturnsWithFriction   int64   `json:"returns_with_friction" doc:"Число возвратов, покрытых зафиксированным отчётом friction"`
	FrictionCoverageRatio float64 `json:"friction_coverage_ratio" doc:"Доля возвратов с зафиксированным отчётом friction (0..1)"`
}

// ComplianceRunFact represents one observed start/run attempt for a task part.
type ComplianceRunFact struct {
	TaskKey   string
	PartKey   string
	RunID     int64
	StartedAt time.Time
}

// ComplianceReturnFact represents one observed part return (review return or A4 failure).
type ComplianceReturnFact struct {
	TaskKey    string
	PartKey    string
	RunID      int64
	RequestID  int64
	ReturnedAt time.Time
}

// ComplianceFrictionFact represents one recorded agent friction report.
type ComplianceFrictionFact struct {
	TaskKey   string
	PartKey   string
	RunID     int64
	Category  string
	CreatedAt time.Time
}

type compliancePartKey struct {
	task string
	part string
}

type complianceStateSnap struct {
	Tasks []complianceStateTask `json:"tasks"`
}

type complianceStateTask struct {
	Number  int                         `json:"number"`
	Runs    []complianceStateActiveRun  `json:"runs"`
	History []complianceStateHistoryRow `json:"history"`
}

type complianceStateActiveRun struct {
	ID   int64  `json:"id"`
	Part string `json:"part"`
}

type complianceStateHistoryRow struct {
	ID       int64                    `json:"id"`
	Key      string                   `json:"key"`
	At       *time.Time               `json:"at"`
	Decision string                   `json:"decision"`
	When     *time.Time               `json:"when"`
	Checkout *complianceStateCheckout `json:"checkout"`
}

type complianceStateCheckout struct {
	Run int64 `json:"run"`
}

// ComputeComplianceMetrics computes repeated starts per part and return friction coverage
// from trustworthy Desk facts within the optional time window [since, +inf).
func ComputeComplianceMetrics(
	runs []ComplianceRunFact,
	returns []ComplianceReturnFact,
	frictions []ComplianceFrictionFact,
	since time.Time,
) ComplianceMetrics {
	repeatedParts := countRepeatedStartParts(runs, since)
	totalReturns, returnsWithFriction := countReturnFrictionCoverage(returns, frictions, since)

	ratio := 0.0
	if totalReturns > 0 {
		ratio = math.Round((float64(returnsWithFriction)/float64(totalReturns))*10000) / 10000
		if ratio > 1 {
			ratio = 1
		}
	}
	return ComplianceMetrics{
		RepeatedStartParts:    repeatedParts,
		TotalReturns:          totalReturns,
		ReturnsWithFriction:   returnsWithFriction,
		FrictionCoverageRatio: ratio,
	}
}

func countRepeatedStartParts(runs []ComplianceRunFact, since time.Time) int64 {
	earliestStartByRunID := make(map[int64]time.Time)
	for _, r := range runs {
		if r.RunID <= 0 || r.StartedAt.IsZero() {
			continue
		}
		ts := r.StartedAt.UTC()
		if prev, ok := earliestStartByRunID[r.RunID]; !ok || ts.Before(prev) {
			earliestStartByRunID[r.RunID] = ts
		}
	}

	type partStarts struct {
		runIDs    map[int64]struct{}
		anonymous int
	}
	byPart := make(map[compliancePartKey]*partStarts)
	for _, r := range runs {
		startedAt := r.StartedAt
		if r.RunID > 0 {
			if knownStart, ok := earliestStartByRunID[r.RunID]; ok {
				startedAt = knownStart
			}
		}
		if !startedAt.IsZero() && !withinStatsWindow(startedAt, since) {
			continue
		}
		pk, ok := normalizeCompliancePartKey(r.TaskKey, r.PartKey)
		if !ok {
			continue
		}
		acc := byPart[pk]
		if acc == nil {
			acc = &partStarts{runIDs: make(map[int64]struct{})}
			byPart[pk] = acc
		}
		if r.RunID > 0 {
			acc.runIDs[r.RunID] = struct{}{}
		} else {
			acc.anonymous++
		}
	}
	var repeated int64
	for _, acc := range byPart {
		if len(acc.runIDs)+acc.anonymous >= 2 {
			repeated++
		}
	}
	return repeated
}

func countReturnFrictionCoverage(
	returns []ComplianceReturnFact,
	frictions []ComplianceFrictionFact,
	since time.Time,
) (int64, int64) {
	byRunID := make(map[int64]bool)
	byPart := make(map[compliancePartKey]bool)
	byTaskOnly := make(map[string]bool)

	for _, f := range frictions {
		cat := strings.ToLower(strings.TrimSpace(f.Category))
		if cat == "none" {
			continue
		}
		if !f.CreatedAt.IsZero() && !withinStatsWindow(f.CreatedAt, since) {
			continue
		}
		if f.RunID > 0 {
			byRunID[f.RunID] = true
		}
		taskKey := normalizeComplianceTaskKey(f.TaskKey)
		partKey := normalizeCompliancePartName(f.PartKey)
		if taskKey == "" {
			continue
		}
		if partKey != "" {
			byPart[compliancePartKey{task: taskKey, part: partKey}] = true
		} else {
			byTaskOnly[taskKey] = true
		}
	}

	seenReqs := make(map[int64]bool)
	var total, covered int64
	for _, ret := range returns {
		if !ret.ReturnedAt.IsZero() && !withinStatsWindow(ret.ReturnedAt, since) {
			continue
		}
		pk, ok := normalizeCompliancePartKey(ret.TaskKey, ret.PartKey)
		if !ok {
			continue
		}
		if ret.RequestID > 0 {
			if seenReqs[ret.RequestID] {
				continue
			}
			seenReqs[ret.RequestID] = true
		}
		total++
		if (ret.RunID > 0 && byRunID[ret.RunID]) || byPart[pk] || byTaskOnly[pk.task] {
			covered++
		}
	}
	return total, covered
}

// Compliance measures repeated starts and coverage of returns by friction reports.
func (reports Reports) Compliance(ctx context.Context, since time.Time) (ComplianceMetrics, error) {
	if reports.q == nil {
		return ComplianceMetrics{}, nil
	}

	runs, returns, err := reports.loadComplianceStateFacts(ctx)
	if err != nil {
		return ComplianceMetrics{}, err
	}
	windowStart := time.Unix(0, 0).UTC()
	if !since.IsZero() {
		windowStart = since.UTC()
	}

	runs, err = reports.appendComplianceRunSources(ctx, runs, windowStart)
	if err != nil {
		return ComplianceMetrics{}, err
	}
	q := reports.q
	if a4Rows, a4Err := q.AutonomyListRecentA4(ctx, 500); a4Err == nil {
		for _, r := range a4Rows {
			if r.Status != "failed" || strings.TrimSpace(r.PartKey) == "" {
				continue
			}
			if reports.codes.Classify(r.Reason) != ReviewReturn {
				returns = append(returns, ComplianceReturnFact{
					TaskKey:    r.TaskKey,
					PartKey:    r.PartKey,
					RequestID:  r.RequestID,
					ReturnedAt: r.CreatedAt,
				})
			}
		}
	}

	frRows, err := q.FrictionListReports(ctx, dbgen.FrictionListReportsParams{
		RowLimit: complianceQueryRowLimit,
	})
	if err != nil {
		return ComplianceMetrics{}, err
	}
	frictions := make([]ComplianceFrictionFact, 0, len(frRows))
	for _, fr := range frRows {
		frictions = append(frictions, ComplianceFrictionFact{
			TaskKey:   fr.TaskKey,
			PartKey:   fr.PartKey,
			RunID:     fr.RunID,
			Category:  fr.Category,
			CreatedAt: fr.CreatedAt,
		})
	}
	return ComputeComplianceMetrics(runs, returns, frictions, since), nil
}

func (reports Reports) loadComplianceStateFacts(ctx context.Context) ([]ComplianceRunFact, []ComplianceReturnFact, error) {
	raw, err := reports.readState(ctx)
	if err != nil {
		return nil, nil, err
	}
	var snap complianceStateSnap
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, nil, err
	}
	var runs []ComplianceRunFact
	var returns []ComplianceReturnFact
	for _, t := range snap.Tasks {
		taskKey := fmt.Sprintf("VRN-%d", t.Number)
		for _, r := range t.Runs {
			if strings.TrimSpace(r.Part) == "" {
				continue
			}
			runs = append(runs, ComplianceRunFact{
				TaskKey: taskKey,
				PartKey: r.Part,
				RunID:   r.ID,
			})
		}
		for _, h := range t.History {
			if strings.TrimSpace(h.Key) == "" {
				continue
			}
			var runID int64
			if h.Checkout != nil && h.Checkout.Run > 0 {
				runID = h.Checkout.Run
				runs = append(runs, ComplianceRunFact{
					TaskKey:   taskKey,
					PartKey:   h.Key,
					RunID:     runID,
					StartedAt: derefTimeValue(h.At),
				})
			}
			if h.Decision == "return" {
				retAt := derefTimeValue(h.When)
				if retAt.IsZero() {
					retAt = derefTimeValue(h.At)
				}
				returns = append(returns, ComplianceReturnFact{
					TaskKey:    taskKey,
					PartKey:    h.Key,
					RunID:      runID,
					RequestID:  h.ID,
					ReturnedAt: retAt,
				})
			}
		}
	}
	return runs, returns, nil
}

func (reports Reports) appendComplianceRunSources(
	ctx context.Context,
	runs []ComplianceRunFact,
	windowStart time.Time,
) ([]ComplianceRunFact, error) {
	q := reports.q
	dispatches, err := q.CoordinatorListDispatches(ctx, complianceQueryRowLimit)
	if err != nil {
		return nil, err
	}
	for _, d := range dispatches {
		if d.WorkRunID <= 0 {
			continue
		}
		ts := d.CreatedAt
		if d.StartedAt != nil && !d.StartedAt.IsZero() {
			ts = *d.StartedAt
		}
		runs = append(runs, ComplianceRunFact{
			TaskKey:   d.TaskKey,
			PartKey:   d.PartKey,
			RunID:     d.WorkRunID,
			StartedAt: ts,
		})
	}

	mq := reports.mq
	telRows, err := mq.MetricsListRunTelemetryWindow(ctx, metricsdb.MetricsListRunTelemetryWindowParams{
		Since:    windowStart,
		RowLimit: complianceQueryRowLimit,
	})
	if err != nil {
		return nil, err
	}
	for _, tr := range telRows {
		if tr.RunID <= 0 {
			continue
		}
		runs = append(runs, ComplianceRunFact{
			TaskKey:   tr.TaskID,
			PartKey:   tr.Part,
			RunID:     tr.RunID,
			StartedAt: tr.CreatedAt,
		})
	}

	evRows, err := mq.MetricsListHarnessEventsWindow(ctx, metricsdb.MetricsListHarnessEventsWindowParams{
		Since:    windowStart,
		RowLimit: complianceQueryRowLimit,
	})
	if err != nil {
		return nil, err
	}
	for _, ev := range evRows {
		if ev.RunID <= 0 {
			continue
		}
		runs = append(runs, ComplianceRunFact{
			TaskKey:   ev.TaskKey,
			PartKey:   ev.PartKey,
			RunID:     ev.RunID,
			StartedAt: ev.OccurredAt,
		})
	}
	return runs, nil
}

func normalizeComplianceTaskKey(raw string) string {
	return strings.ToUpper(strings.TrimSpace(raw))
}

func normalizeCompliancePartName(raw string) string {
	return strings.ToUpper(strings.TrimSpace(raw))
}

func normalizeCompliancePartKey(taskRaw, partRaw string) (compliancePartKey, bool) {
	t := normalizeComplianceTaskKey(taskRaw)
	p := normalizeCompliancePartName(partRaw)
	if t == "" || p == "" {
		return compliancePartKey{}, false
	}
	return compliancePartKey{task: t, part: p}, true
}

func derefTimeValue(ts *time.Time) time.Time {
	if ts == nil {
		return time.Time{}
	}
	return ts.UTC()
}
