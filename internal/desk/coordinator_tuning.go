package desk

import (
	"encoding/json"
	"fmt"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/schedule"
)

func (c *deskCoordinator) executionConfig() coordinator.CoordinatorConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.coordCfg
}

func (c *deskCoordinator) applyTaskPriorities(snap *schedule.Snapshot) {
	priorities := c.executionConfig().TaskPriorities
	for i := range snap.Tasks {
		if priority, ok := priorities[snap.Tasks[i].Key()]; ok {
			snap.Tasks[i].Priority = priority
		}
	}
}

// Annotate only the tasks in the caller's state projection. Agent projections
// have already removed any tasks that the caller cannot see.
func (c *deskCoordinator) annotateTaskPriorities(raw json.RawMessage) (json.RawMessage, error) {
	priorities := c.executionConfig().TaskPriorities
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
		if priority, ok := priorities[fmt.Sprintf("VRN-%d", number)]; ok {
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

func chiefRecoveryBudget(cfg coordinator.CoordinatorConfig) time.Duration {
	// The recovered operator wake can use a fresh session if --resume fails.
	return 2*cfg.ChiefDeepExecutionTimeout() + 15*time.Second
}

func intakeJobBudget(operationTimeout time.Duration) time.Duration {
	// Preserve the two-minute queued-job cap with the default per-call budget.
	return 2*operationTimeout + 30*time.Second
}

func synchronousIntakeJobBudget(operationTimeout time.Duration) time.Duration {
	return max(longRunningWriteTimeout, intakeJobBudget(operationTimeout))
}
