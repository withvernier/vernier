package coord

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"time"

	"vernier/internal/coordinator"
)

const (
	dispatchHistoryAge           = 3 * HedwigReliabilityHalfLife
	dispatchHistoryMaxRows       = 5000
	dispatchHistoryTimeout       = 2 * time.Second
	dispatchSkillMismatchPenalty = HedwigReliabilityHalfLife
)

type dispatchHistorySource interface {
	CurrentSkillSHA() string
	LoadRunnerHistory(ctx context.Context, project string, since, asOf time.Time, limit int) ([]ReliabilityObservation, error)
}

type dispatchRecommendation struct {
	id      string
	profile coordinator.RunnerProfile
}

// Dispatches lack a measured diff. Pool observations with the same subsystem
// and task kind before applying the recent-equivalent sample floor.
func dispatchReliabilityWorkload(workload ReliabilityWorkload) ReliabilityWorkload {
	return ReliabilityWorkload{Subsystem: workload.Subsystem, TaskKind: workload.TaskKind}.normalized()
}

func (c Dispatcher) dispatchRecommendations(ctx context.Context, project, preferred string) map[ReliabilityWorkload]dispatchRecommendation {
	source, ok := c.Runtime.(dispatchHistorySource)
	if !ok || project == "" || ctx.Err() != nil {
		return nil
	}
	skill := strings.TrimSpace(source.CurrentSkillSHA())
	if skill == "" {
		return nil
	}
	asOf := time.Now().UTC()
	since := asOf.Add(-dispatchHistoryAge)
	readCtx, cancel := context.WithTimeout(ctx, dispatchHistoryTimeout)
	rows, err := source.LoadRunnerHistory(readCtx, project, since, asOf, dispatchHistoryMaxRows)
	cancel()
	if err != nil {
		c.reportErr("coordinator.runner_history", err)
		return nil
	}
	current := make([]ReliabilityObservation, 0, len(rows))
	for _, row := range rows {
		if row.RecordedAt.Before(since) {
			continue
		}
		row.Workload = dispatchReliabilityWorkload(row.Workload)
		if row.Workload.Subsystem == ReliabilityUnknown || row.Workload.TaskKind == ReliabilityUnknown {
			continue
		}
		if row.FirstDecision != nil && row.FirstDecision.At.Before(since) {
			row.FirstDecision = nil
		}
		row = applySkillSHADecay(row, skill)
		current = append(current, row)
	}
	return c.rankDispatchRecommendations(AggregateHedwigReliability(asOf, current), preferred)
}

func applySkillSHADecay(row ReliabilityObservation, currentSkill string) ReliabilityObservation {
	if strings.TrimSpace(row.SkillSHA) == currentSkill {
		return row
	}
	row.RecordedAt = row.RecordedAt.Add(-dispatchSkillMismatchPenalty)
	if row.FirstDecision != nil {
		dec := *row.FirstDecision
		dec.At = dec.At.Add(-dispatchSkillMismatchPenalty)
		row.FirstDecision = &dec
	}
	return row
}

func (c Dispatcher) rankDispatchRecommendations(cohorts []ReliabilityCohort, preferred string) map[ReliabilityWorkload]dispatchRecommendation {
	byWorkload := make(map[ReliabilityWorkload][]ReliabilityCohort)
	for _, cohort := range cohorts {
		if cohort.RunnerProfile != "" && cohort.FirstPassYield.RecentEquivalent >= HedwigMinRecentDecidedParts {
			byWorkload[cohort.Workload] = append(byWorkload[cohort.Workload], cohort)
		}
	}
	if len(byWorkload) == 0 {
		return nil
	}
	profiles := coordinator.MergeProfiles(c.Runners)
	lookPath := c.lookPathFn()
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	installed := make(map[string]bool)
	recommendations := make(map[ReliabilityWorkload]dispatchRecommendation, len(byWorkload))
	for workload, group := range byWorkload {
		ids := make([]string, 0, len(group))
		for _, cohort := range group {
			id := cohort.RunnerProfile
			if available, checked := installed[id]; !checked {
				if prof, ok := profiles[id]; ok && prof.IsEnabled() {
					_, err := lookPath(prof.Binary)
					available = err == nil
				}
				installed[id] = available
			}
			if !installed[id] {
				continue
			}
			if id == preferred {
				ids = slices.Insert(ids, 0, id)
			} else {
				ids = append(ids, id)
			}
		}
		if ranked := RankHedwigProfiles(workload, group, ids); len(ranked) > 0 {
			id := ranked[0]
			recommendations[workload] = dispatchRecommendation{id: id, profile: profiles[id]}
		}
	}
	return recommendations
}
