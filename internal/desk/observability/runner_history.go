package observability

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen/metricsdb"
	"vernier/internal/desk/reviewpolicy"
)

const (
	maxRunnerHistoryRows = 5000
	maxRunnerHistoryAge  = 365 * 24 * time.Hour
)

// RunnerHistory loads worker observations newest first, from an inclusive
// project-scoped window capped at 365 days and 5,000 observations.
func (reports Reports) RunnerHistory(ctx context.Context, project string, since, asOf time.Time, limit int) ([]coord.ReliabilityObservation, error) {
	project = strings.TrimSpace(project)
	if project == "" || since.IsZero() || asOf.IsZero() || since.After(asOf) || limit <= 0 {
		return nil, fmt.Errorf("runner history requires a project, ordered time bounds, and a positive limit")
	}
	observations := []coord.ReliabilityObservation{}
	if reports.mq == nil {
		return observations, nil
	}
	if oldest := asOf.Add(-maxRunnerHistoryAge); since.Before(oldest) {
		since = oldest
	}
	rows, err := reports.mq.MetricsRunnerHistory(ctx, metricsdb.MetricsRunnerHistoryParams{
		Project: project, Since: since, AsOf: asOf, RowLimit: int32(min(limit, maxRunnerHistoryRows)),
	})
	if err != nil {
		return nil, fmt.Errorf("load runner history: %w", err)
	}
	for _, row := range rows {
		observations = append(observations, runnerHistoryObservation(row))
	}
	return observations, nil
}

func runnerHistoryObservation(row metricsdb.MetricsRunnerHistoryRow) coord.ReliabilityObservation {
	id := "telemetry:" + strconv.FormatInt(row.TelemetryID, 10)
	if row.WorkRunID != 0 {
		id = "work-run:" + strconv.FormatInt(row.WorkRunID, 10)
	}
	paths := reviewpolicy.JSONPathsToStrings(row.ScopePaths)
	observation := coord.ReliabilityObservation{
		ID: id, RecordedAt: row.CreatedAt.UTC(),
		RunnerProfile: strings.TrimSpace(row.RunnerProfile), SkillSHA: strings.TrimSpace(row.SkillSha),
		Workload:      coord.ClassifyReliabilityWorkload(paths, row.TaskTitle, historyCounter(row.DiffLines)),
		RecordedTurns: historyCounter(row.RecordedTurns),
	}
	if row.FirstDecided && row.DecidedAt != nil {
		observation.FirstDecision = &coord.ReliabilityDecision{At: row.DecidedAt.UTC(), Approved: row.Verdict == "approve"}
	}
	if row.TriggerEvent != "" {
		observation.Retry = new(row.TriggerEvent == "retry" || row.TriggerEvent == "resume" || row.TriggerEvent == "auto_resume")
	}
	if aborts := historyCounter(row.RotAborts); aborts != nil && *aborts > 0 {
		observation.Loop = new(true)
	} else if loops := historyCounter(row.EditFailLoops); loops != nil {
		observation.Loop = new(*loops > 0)
	}
	calls, errors := historyCounter(row.ToolCalls), historyCounter(row.ToolErrors)
	if calls != nil && errors != nil && *errors <= *calls {
		observation.Tools = &coord.ReliabilityTools{Calls: int64(*calls), Errors: int64(*errors)}
	}
	// Older rows use zero as the default when no worker duration was saved.
	if row.DurationMs > 0 {
		observation.WallTimeMS = &row.DurationMs
	}
	return observation
}

func historyCounter(raw json.RawMessage) *int {
	var value *int
	if json.Unmarshal(raw, &value) != nil || value == nil || *value < 0 {
		return nil
	}
	return value
}
