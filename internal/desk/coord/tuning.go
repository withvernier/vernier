// Package coord contains Desk coordinator policy independent of HTTP and storage.
package coord

import (
	"encoding/json"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/schedule"
)

// ApplyPriorities updates only the tasks already present in the schedule.
func ApplyPriorities(snap *schedule.Snapshot, priorities map[string]string) {
	for i := range snap.Tasks {
		if priority, ok := priorities[snap.Tasks[i].Key()]; ok {
			snap.Tasks[i].Priority = priority
		}
	}
}

// AnnotatePriorities updates only the tasks in the caller's state projection. Agent projections
// have already removed any tasks that the caller cannot see.
func AnnotatePriorities(raw json.RawMessage, priorities map[string]string) (json.RawMessage, error) {
	if len(priorities) == 0 {
		return raw, nil
	}
	var state map[string]json.RawMessage
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, err
	}
	if len(state["tasks"]) == 0 {
		return raw, nil
	}
	var tasks []map[string]json.RawMessage
	if err := json.Unmarshal(state["tasks"], &tasks); err != nil {
		return nil, err
	}
	changed := false
	for _, task := range tasks {
		var number int64
		if err := json.Unmarshal(task["number"], &number); err != nil {
			return nil, err
		}
		if priority, ok := priorities[(schedule.Task{Number: number}).Key()]; ok {
			task["priority"], _ = json.Marshal(priority)
			changed = true
		}
	}
	if !changed {
		return raw, nil
	}
	encodedTasks, err := json.Marshal(tasks)
	if err != nil {
		return nil, err
	}
	state["tasks"] = encodedTasks
	return json.Marshal(state)
}

// ChiefRecoveryBudget allows a fresh session if the resume attempt fails.
func ChiefRecoveryBudget(cfg coordinator.CoordinatorConfig) time.Duration {
	return 2*cfg.ChiefDeepExecutionTimeout() + 15*time.Second
}

// IntakeJobBudget covers both attempts and keeps the default cap at two minutes.
func IntakeJobBudget(operationTimeout time.Duration) time.Duration {
	return 2*operationTimeout + 30*time.Second
}
