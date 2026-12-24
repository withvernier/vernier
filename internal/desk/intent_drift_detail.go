package desk

import (
	"context"
	"encoding/json"
	"strconv"

	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/deskkit"
)

type taskIntentDriftAdvisory struct {
	TaskID  string `json:"task_id"`
	PlanRev int    `json:"plan_rev"`
	planning.IntentDriftAdvisory
}

func (m mailAdapter) addIntentDriftAdvisories(ctx context.Context, raw json.RawMessage) json.RawMessage {
	if !deskkit.PrincipalFromContext(ctx).CanReviewOrMerge() {
		return raw
	}
	var task struct {
		ID, Kind, Repo, State, Verdict string
		Plan                           int
		ClosedStatus                   string `json:"closed_status"`
		Parts                          []struct {
			Key, State     string
			Paths          []string
			RequiredChecks []string `json:"required_checks"`
		}
	}
	if json.Unmarshal(raw, &task) != nil || !deskkit.IsUUID(task.ID) || task.Repo == "" ||
		task.Kind != "work" || task.ClosedStatus != "" || task.State != "results_due" ||
		task.Plan <= 0 || task.Verdict != "approve" {
		return raw
	}

	var rows []Criteria
	parts := make(map[string]string)
	seen := make(map[string]bool)
	for _, part := range task.Parts {
		switch part.State {
		case "missing", "returned", "resubmit":
		default:
			continue
		}
		if part.Key == "" || len(part.Paths) == 0 || seen[part.Key] {
			continue
		}
		seen[part.Key] = true
		rows = append(rows, Criteria{Paths: part.Paths, RequiredChecks: part.RequiredChecks})
		// The shared evaluator numbers its input rows from R1.
		parts["R"+strconv.Itoa(len(rows))] = part.Key
	}
	if len(rows) == 0 {
		return raw
	}

	evaluation := m.app.transactions().EvaluateIntentDrift(ctx, task.Repo, task.ID, rows, nil)
	if evaluation.Degraded || len(evaluation.Advisories) == 0 {
		return raw
	}
	advisories := make([]taskIntentDriftAdvisory, 0, len(evaluation.Advisories))
	for _, advisory := range evaluation.Advisories {
		part, ok := parts[advisory.Part]
		if !ok {
			continue
		}
		advisory.Part = part
		advisories = append(advisories, taskIntentDriftAdvisory{
			TaskID: task.ID, PlanRev: task.Plan, IntentDriftAdvisory: advisory,
		})
	}
	if len(advisories) == 0 {
		return raw
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return raw
	}
	encoded, err := json.Marshal(advisories)
	if err != nil {
		return raw
	}
	fields["intent_drift_advisories"] = encoded
	enriched, err := json.Marshal(fields)
	if err != nil {
		return raw
	}
	return enriched
}
