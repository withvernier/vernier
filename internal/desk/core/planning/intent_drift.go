package planning

import (
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/desk/core/action"
	"vernier/internal/openspec"
	"vernier/internal/openspec/erosion"
)

const (
	IntentDriftCompanionPathCode = "intent_drift_companion_path"
	IntentDriftCheckGapCode      = "intent_drift_check_gap"
	IntentDriftRiskCode          = "intent_drift_risk"

	DefaultMinIntentCohortTasks = 3
	maxIntentDriftCandidates    = 5
	largeIntentPartPathCount    = MinLargePartProdPaths
)

// IntentHistorySample is one deduplicated historical observation for a
// (task, plan_rev, part) tuple from Desk history.
type IntentHistorySample struct {
	TaskID                    string
	PlanRev, PreviousPlanRev  int
	Part, PlanVerdict         string
	PlannedPaths, AddedPaths  []string
	RequiredCheckCount        int
	PrimaryRunCount           int
	TelemetryRunCount         int
	TokensIn, TokensOut       int64
	DurationMs                int64
	ResultCount               int
	ResultApprovals           int
	ResultReturns             int
	EvaluatorFailureCount     int
	CorroboratedFrictionCount int
}

// IntentDriftInput supplies candidate plan rows, historical Desk observations,
// optional C4 architecture metadata, and already emitted preflight warnings.
type IntentDriftInput struct {
	Rows             []action.Criteria
	History          []IntentHistorySample
	Architecture     openspec.Architecture
	ExistingWarnings []openspec.PlanPreflightWarning
	ComponentChecks  map[string][]string
	MinCohortTasks   int
}

// IntentDriftAdvisory is a stable, count-backed advisory produced from Desk
// plan/session history for a specific plan part.
type IntentDriftAdvisory struct {
	Code              string   `json:"code"`
	Part              string   `json:"part"`
	Path              string   `json:"path,omitempty"`
	Components        []string `json:"components,omitempty"`
	Candidates        []string `json:"candidates,omitempty"`
	Factors           []string `json:"factors,omitempty"`
	Score             int      `json:"score"`
	SampleTasks       int      `json:"sample_tasks"`
	AffectedTasks     int      `json:"affected_tasks"`
	TotalSamples      int      `json:"total_samples"`
	RevisionTasks     int      `json:"revision_tasks,omitempty"`
	ResultReworkTasks int      `json:"result_rework_tasks,omitempty"`
	EvalFailureTasks  int      `json:"eval_failure_tasks,omitempty"`
	EvalFailureTotal  int      `json:"eval_failure_total,omitempty"`
	FrictionTasks     int      `json:"friction_tasks,omitempty"`
	Message           string   `json:"message"`
	Suggestion        string   `json:"suggestion,omitempty"`
}

// ToPreflightWarning projects the advisory into the shared preflight format.
func (a IntentDriftAdvisory) ToPreflightWarning() openspec.PlanPreflightWarning {
	return openspec.PlanPreflightWarning{
		Code: a.Code, Part: a.Part, Path: a.Path,
		Message: a.Message, Suggestion: a.Suggestion,
		Candidates: slices.Clone(a.Candidates), FileCount: a.SampleTasks,
	}
}

// EvaluateIntentDrift compares candidate plan parts against historical Desk
// revisions, rework, evaluator failures, recurring scope additions, and
// corroborated friction, returning deterministic ranked advisories.
func EvaluateIntentDrift(in IntentDriftInput) []IntentDriftAdvisory {
	if len(in.Rows) == 0 || len(in.History) == 0 {
		return nil
	}
	minCohort := in.MinCohortTasks
	if minCohort <= 0 {
		minCohort = DefaultMinIntentCohortTasks
	}
	preparedHistory := prepareHistorySamples(in.History, in.Architecture)
	if len(preparedHistory) == 0 {
		return nil
	}
	coveredCoupling := extractCoveredCouplingByPart(in.ExistingWarnings)
	minSupport := max(2, (minCohort+1)/2)

	var advisories []IntentDriftAdvisory
	for i, row := range in.Rows {
		partKey := "R" + strconv.Itoa(i+1)
		cand := prepareCandidatePart(partKey, row, in.Architecture, in.ComponentChecks, coveredCoupling[partKey])
		if len(cand.plannedPaths) == 0 {
			continue
		}
		cohort := buildCohortSummary(cand, preparedHistory)
		if cohort.taskCount < minCohort {
			continue
		}
		if adv, ok := companionPathAdvisory(cand, cohort, minSupport); ok {
			advisories = append(advisories, adv)
		}
		if adv, ok := checkCoverageAdvisory(cand, cohort, minSupport); ok {
			advisories = append(advisories, adv)
		}
		if adv, ok := elevatedRiskAdvisory(cand, cohort); ok {
			advisories = append(advisories, adv)
		}
	}
	sortIntentDriftAdvisories(advisories)
	return advisories
}

// IntentDriftPreflightWarnings converts structured advisories into preflight warnings.
func IntentDriftPreflightWarnings(advisories []IntentDriftAdvisory) []openspec.PlanPreflightWarning {
	if len(advisories) == 0 {
		return nil
	}
	out := make([]openspec.PlanPreflightWarning, len(advisories))
	for i, adv := range advisories {
		out[i] = adv.ToPreflightWarning()
	}
	return out
}

type preparedCandidate struct {
	partKey, primaryPath             string
	plannedPaths, components         []string
	scopeKeys, existingChecks        []string
	checkCandidates, coveredCoupling []string
	prodPathCount                    int
}

type preparedSample struct {
	sample                   IntentHistorySample
	plannedPaths, addedPaths []string
	components, scopeKeys    []string
}

type cohortTaskStats struct {
	hasRevision, hadZeroChecks          bool
	resultReturns, maxPathCount         int
	evalFailures, frictionCount         int
	addedPaths                          map[string]struct{}
}

type cohortSummary struct {
	taskCount, totalSamples           int
	revisionTasks, resultReworkTasks  int
	reworkTasks, scopeAdditionTasks   int
	evalFailureTasks, evalFailureTotal int
	frictionTasks                     int
	noCheckTasks, noCheckReworkTasks  int
	largeReworkTasks                  int
	addedPathTasks, addedPathRework   map[string]int
}

func prepareCandidatePart(
	partKey string,
	row action.Criteria,
	arch openspec.Architecture,
	extraChecks map[string][]string,
	coveredCoupling []string,
) preparedCandidate {
	planned := normalizeIntentPaths(row.Paths)
	if len(planned) == 0 {
		return preparedCandidate{partKey: partKey}
	}
	prodCount := 0
	for _, p := range planned {
		if erosion.ClassifyScope(strings.TrimSuffix(p, "/")) != "test" {
			prodCount++
		}
	}
	components, traceChecks := resolveComponentsAndChecks(arch, planned, extraChecks)
	return preparedCandidate{
		partKey: partKey, primaryPath: planned[0], plannedPaths: planned,
		prodPathCount: prodCount, components: components,
		scopeKeys: resolveScopeKeys(planned, components),
		existingChecks: normalizeIntentStrings(row.RequiredChecks),
		checkCandidates: traceChecks, coveredCoupling: coveredCoupling,
	}
}

func prepareHistorySamples(samples []IntentHistorySample, arch openspec.Architecture) []preparedSample {
	type sampleKey struct {
		taskID  string
		planRev int
		part    string
	}
	dedup := make(map[sampleKey]IntentHistorySample, len(samples))
	keys := make([]sampleKey, 0, len(samples))
	for _, raw := range samples {
		taskID, part := strings.TrimSpace(raw.TaskID), strings.TrimSpace(raw.Part)
		if taskID == "" {
			continue
		}
		k := sampleKey{taskID: taskID, planRev: raw.PlanRev, part: part}
		if _, exists := dedup[k]; exists {
			continue
		}
		raw.TaskID, raw.Part = taskID, part
		dedup[k] = raw
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b sampleKey) int {
		if c := strings.Compare(a.taskID, b.taskID); c != 0 {
			return c
		}
		if a.planRev != b.planRev {
			return a.planRev - b.planRev
		}
		return strings.Compare(a.part, b.part)
	})
	out := make([]preparedSample, 0, len(keys))
	for _, k := range keys {
		s := dedup[k]
		planned := normalizeIntentPaths(s.PlannedPaths)
		if len(planned) == 0 {
			continue
		}
		components, _ := resolveComponentsAndChecks(arch, planned, nil)
		out = append(out, preparedSample{
			sample: s, plannedPaths: planned, addedPaths: normalizeIntentPaths(s.AddedPaths),
			components: components, scopeKeys: resolveScopeKeys(planned, components),
		})
	}
	return out
}

func buildCohortSummary(cand preparedCandidate, history []preparedSample) cohortSummary {
	byTask := make(map[string]*cohortTaskStats)
	totalSamples := 0
	for _, item := range history {
		if !sampleMatchesCandidate(cand, item) {
			continue
		}
		totalSamples++
		s := item.sample
		st := byTask[s.TaskID]
		if st == nil {
			st = &cohortTaskStats{addedPaths: make(map[string]struct{})}
			byTask[s.TaskID] = st
		}
		if s.PlanRev > 1 || s.PreviousPlanRev > 0 || strings.EqualFold(strings.TrimSpace(s.PlanVerdict), "return") {
			st.hasRevision = true
		}
		st.resultReturns += max(0, s.ResultReturns)
		st.maxPathCount = max(st.maxPathCount, len(item.plannedPaths))
		st.hadZeroChecks = st.hadZeroChecks || s.RequiredCheckCount <= 0
		st.evalFailures += max(0, s.EvaluatorFailureCount)
		st.frictionCount += max(0, s.CorroboratedFrictionCount)
		for _, p := range item.addedPaths {
			st.addedPaths[p] = struct{}{}
		}
	}
	summary := cohortSummary{
		taskCount: len(byTask), totalSamples: totalSamples,
		addedPathTasks: make(map[string]int), addedPathRework: make(map[string]int),
	}
	for _, st := range byTask {
		hasRework := st.hasRevision || st.resultReturns > 0
		if st.hasRevision {
			summary.revisionTasks++
		}
		if st.resultReturns > 0 {
			summary.resultReworkTasks++
		}
		if hasRework {
			summary.reworkTasks++
		}
		if len(st.addedPaths) > 0 {
			summary.scopeAdditionTasks++
			for p := range st.addedPaths {
				summary.addedPathTasks[p]++
				if hasRework {
					summary.addedPathRework[p]++
				}
			}
		}
		if st.evalFailures > 0 {
			summary.evalFailureTasks++
			summary.evalFailureTotal += st.evalFailures
		}
		if st.frictionCount > 0 {
			summary.frictionTasks++
		}
		if st.hadZeroChecks {
			summary.noCheckTasks++
			if hasRework {
				summary.noCheckReworkTasks++
			}
		}
		if st.maxPathCount >= largeIntentPartPathCount && hasRework {
			summary.largeReworkTasks++
		}
	}
	return summary
}

func sampleMatchesCandidate(cand preparedCandidate, item preparedSample) bool {
	for _, c := range cand.components {
		if slices.Contains(item.components, c) {
			return true
		}
	}
	for _, key := range cand.scopeKeys {
		if slices.Contains(item.scopeKeys, key) {
			return true
		}
	}
	for _, p := range item.plannedPaths {
		if pathCoveredByScope(cand.plannedPaths, p) {
			return true
		}
	}
	return false
}

func companionPathAdvisory(cand preparedCandidate, cohort cohortSummary, minSupport int) (IntentDriftAdvisory, bool) {
	type companionRank struct {
		path                   string
		taskCount, reworkCount int
	}
	var ranked []companionRank
	for p, count := range cohort.addedPathTasks {
		if count < minSupport || count*4 < cohort.taskCount {
			continue
		}
		if pathCoveredByScope(cand.plannedPaths, p) || pathCoveredByScope(cand.coveredCoupling, p) {
			continue
		}
		ranked = append(ranked, companionRank{p, count, cohort.addedPathRework[p]})
	}
	if len(ranked) == 0 {
		return IntentDriftAdvisory{}, false
	}
	slices.SortFunc(ranked, func(a, b companionRank) int {
		if a.taskCount != b.taskCount {
			return b.taskCount - a.taskCount
		}
		if a.reworkCount != b.reworkCount {
			return b.reworkCount - a.reworkCount
		}
		return strings.Compare(a.path, b.path)
	})
	if len(ranked) > maxIntentDriftCandidates {
		ranked = ranked[:maxIntentDriftCandidates]
	}
	candidates := make([]string, len(ranked))
	details := make([]string, len(ranked))
	for i, r := range ranked {
		candidates[i] = r.path
		details[i] = fmt.Sprintf("%s (%d/%d задач)", r.path, r.taskCount, cohort.taskCount)
	}
	top := ranked[0]
	scopeLabel := formatScopeLabel(cand)
	return IntentDriftAdvisory{
		Code: IntentDriftCompanionPathCode, Part: cand.partKey, Path: cand.primaryPath,
		Components: slices.Clone(cand.components), Candidates: candidates,
		Factors: []string{"recurring_scope_additions"},
		Score: min(95, (top.taskCount*100)/cohort.taskCount),
		SampleTasks: cohort.taskCount, AffectedTasks: top.taskCount, TotalSamples: cohort.totalSamples,
		Message: fmt.Sprintf("История Intent Drift (%s, выборка %d задач): в последующих ревизиях часто добавлялись сопутствующие пути: %s",
			scopeLabel, cohort.taskCount, strings.Join(details, ", ")),
		Suggestion: fmt.Sprintf("проверьте, нужно ли сразу добавить в -path: %s", strings.Join(candidates, ", ")),
	}, true
}

func checkCoverageAdvisory(cand preparedCandidate, cohort cohortSummary, minSupport int) (IntentDriftAdvisory, bool) {
	hasEvalFailures := cohort.evalFailureTasks >= minSupport && cohort.evalFailureTasks*4 >= cohort.taskCount
	hasNoCheckRework := len(cand.existingChecks) == 0 && cohort.noCheckReworkTasks >= minSupport && cohort.noCheckReworkTasks*2 >= max(1, cohort.noCheckTasks)
	if !hasEvalFailures && !hasNoCheckRework {
		return IntentDriftAdvisory{}, false
	}
	scopeLabel := formatScopeLabel(cand)
	if len(cand.checkCandidates) > 0 {
		var uncovered []string
		for _, check := range cand.checkCandidates {
			if !checkCoveredByRequired(check, cand.existingChecks) {
				uncovered = append(uncovered, check)
			}
		}
		if len(uncovered) == 0 {
			return IntentDriftAdvisory{}, false
		}
		if len(uncovered) > maxIntentDriftCandidates {
			uncovered = uncovered[:maxIntentDriftCandidates]
		}
		affected := cohort.evalFailureTasks
		if affected == 0 {
			affected = cohort.noCheckReworkTasks
		}
		return IntentDriftAdvisory{
			Code: IntentDriftCheckGapCode, Part: cand.partKey, Path: cand.primaryPath,
			Components: slices.Clone(cand.components), Candidates: uncovered,
			Factors: []string{"component_eval_failures"}, Score: min(90, (affected*100)/cohort.taskCount),
			SampleTasks: cohort.taskCount, AffectedTasks: affected, TotalSamples: cohort.totalSamples,
			EvalFailureTasks: cohort.evalFailureTasks, EvalFailureTotal: cohort.evalFailureTotal,
			Message: fmt.Sprintf("История Intent Drift (%s, %d/%d задач, %d сбоев Evaluator): проверки компонента ранее ловили регрессии; добавьте покрытие -check для: %s",
				scopeLabel, affected, cohort.taskCount, cohort.evalFailureTotal, strings.Join(uncovered, ", ")),
			Suggestion: fmt.Sprintf("укажите проверяемые -check для компонента %s (%s)", scopeLabel, strings.Join(uncovered, ", ")),
		}, true
	}
	if len(cand.existingChecks) > 0 {
		return IntentDriftAdvisory{}, false
	}
	affected := max(cohort.evalFailureTasks, cohort.noCheckReworkTasks)
	return IntentDriftAdvisory{
		Code: IntentDriftCheckGapCode, Part: cand.partKey, Path: cand.primaryPath,
		Components: slices.Clone(cand.components), Factors: []string{"missing_check_coverage"},
		Score: min(85, (affected*100)/cohort.taskCount), SampleTasks: cohort.taskCount,
		AffectedTasks: affected, TotalSamples: cohort.totalSamples,
		EvalFailureTasks: cohort.evalFailureTasks, EvalFailureTotal: cohort.evalFailureTotal,
		Message: fmt.Sprintf("История Intent Drift (%s, %d/%d задач, %d сбоев Evaluator): часть без -check совпадает с когортой, где проверки ловили регрессии или были возвраты",
			scopeLabel, affected, cohort.taskCount, cohort.evalFailureTotal),
		Suggestion: "добавьте конкретные проверяемые сценарии -check до запуска волны",
	}, true
}

func elevatedRiskAdvisory(cand preparedCandidate, cohort cohortSummary) (IntentDriftAdvisory, bool) {
	if cohort.reworkTasks < 2 || cohort.reworkTasks*2 < cohort.taskCount {
		return IntentDriftAdvisory{}, false
	}
	score := 25
	factors := []string{"c4_components"}
	summaries := []string{fmt.Sprintf("компонент %s (%d/%d задач с ревизиями/возвратами)", formatScopeLabel(cand), cohort.reworkTasks, cohort.taskCount)}
	if len(cand.components) >= 2 {
		score += 10
		summaries[0] = fmt.Sprintf("несколько C4-компонентов (%s)", strings.Join(cand.components, ", "))
	}
	if cohort.resultReworkTasks >= 2 && cohort.resultReworkTasks*2 >= cohort.taskCount {
		score += 20
		factors = append(factors, "result_rework")
		summaries = append(summaries, fmt.Sprintf("возвраты результата в %d/%d задач", cohort.resultReworkTasks, cohort.taskCount))
	}
	if cohort.scopeAdditionTasks >= 2 && cohort.scopeAdditionTasks*2 >= cohort.taskCount {
		score += 20
		factors = append(factors, "scope_additions")
		summaries = append(summaries, fmt.Sprintf("расширение -path в %d/%d задач", cohort.scopeAdditionTasks, cohort.taskCount))
	}
	if cohort.frictionTasks >= 2 && cohort.frictionTasks*3 >= cohort.taskCount {
		score += 20
		factors = append(factors, "corroborated_friction")
		summaries = append(summaries, fmt.Sprintf("подтверждённый friction в %d/%d задач", cohort.frictionTasks, cohort.taskCount))
	}
	if len(cand.existingChecks) == 0 && (cohort.noCheckReworkTasks >= 2 || cohort.evalFailureTasks >= 2) {
		score += 20
		factors = append(factors, "check_coverage")
		summaries = append(summaries, fmt.Sprintf("нет -check при сбоях/возвратах (%d/%d задач)", max(cohort.evalFailureTasks, cohort.noCheckReworkTasks), cohort.taskCount))
	}
	if len(cand.plannedPaths) >= largeIntentPartPathCount || cand.prodPathCount >= largeIntentPartPathCount {
		score += 15
		factors = append(factors, "path_count")
		summaries = append(summaries, fmt.Sprintf("объём %d путей (крупных доработок: %d)", len(cand.plannedPaths), cohort.largeReworkTasks))
	}
	if score < 45 {
		return IntentDriftAdvisory{}, false
	}
	score = min(100, score)
	scopeLabel := formatScopeLabel(cand)
	return IntentDriftAdvisory{
		Code: IntentDriftRiskCode, Part: cand.partKey, Path: cand.primaryPath,
		Components: slices.Clone(cand.components), Factors: factors, Score: score,
		SampleTasks: cohort.taskCount, AffectedTasks: cohort.reworkTasks, TotalSamples: cohort.totalSamples,
		RevisionTasks: cohort.revisionTasks, ResultReworkTasks: cohort.resultReworkTasks,
		EvalFailureTasks: cohort.evalFailureTasks, EvalFailureTotal: cohort.evalFailureTotal, FrictionTasks: cohort.frictionTasks,
		Message: fmt.Sprintf("История Intent Drift (%s, риск %d/100): %d/%d задач потребовали ревизий плана (%d) или возвратов результата (%d); факторы: %s",
			scopeLabel, score, cohort.reworkTasks, cohort.taskCount, cohort.revisionTasks, cohort.resultReworkTasks, strings.Join(summaries, "; ")),
		Suggestion: "уточните границы -path, добавьте проверяемые -check и при необходимости разбейте часть на меньшие R1..Rk",
	}, true
}

func sortIntentDriftAdvisories(advisories []IntentDriftAdvisory) {
	slices.SortFunc(advisories, func(a, b IntentDriftAdvisory) int {
		if a.Score != b.Score {
			return b.Score - a.Score
		}
		if a.AffectedTasks != b.AffectedTasks {
			return b.AffectedTasks - a.AffectedTasks
		}
		if a.SampleTasks != b.SampleTasks {
			return b.SampleTasks - a.SampleTasks
		}
		if ap, bp := partNumber(a.Part), partNumber(b.Part); ap != bp {
			return ap - bp
		}
		if c := strings.Compare(a.Code, b.Code); c != 0 {
			return c
		}
		return strings.Compare(a.Path, b.Path)
	})
}

func resolveComponentsAndChecks(arch openspec.Architecture, paths []string, extraChecks map[string][]string) ([]string, []string) {
	if len(arch.Components) == 0 || len(paths) == 0 {
		return nil, nil
	}
	hints := openspec.ResolvePathHints(arch, paths)
	if len(hints) == 0 {
		return nil, nil
	}
	components := make([]string, 0, len(hints))
	var checks []string
	for _, h := range hints {
		if h.Component == "" {
			continue
		}
		components = append(components, h.Component)
		for _, t := range h.Tests {
			if norm := normalizeIntentPath(t); norm != "" {
				checks = append(checks, norm)
			}
		}
		for _, extra := range extraChecks[h.Component] {
			if trimmed := strings.TrimSpace(extra); trimmed != "" {
				checks = append(checks, trimmed)
			}
		}
	}
	slices.Sort(components)
	slices.Sort(checks)
	return slices.Compact(components), slices.Compact(checks)
}

func resolveScopeKeys(paths, components []string) []string {
	if len(components) > 0 {
		return slices.Clone(components)
	}
	keys := make([]string, 0, len(paths))
	for _, p := range paths {
		clean := strings.TrimSuffix(p, "/")
		dir := path.Dir(clean)
		if dir == "." || dir == "/" || dir == "" {
			keys = append(keys, clean)
		} else {
			keys = append(keys, dir)
		}
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

func formatScopeLabel(cand preparedCandidate) string {
	if len(cand.components) > 0 {
		return strings.Join(cand.components, ", ")
	}
	if len(cand.scopeKeys) > 0 {
		return strings.Join(cand.scopeKeys, ", ")
	}
	return cand.partKey
}
