package desk

import (
	"encoding/json"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/schedule"
)

func (c *deskCoordinator) executionConfig() coordinator.CoordinatorConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.coordCfg
}

func (c *deskCoordinator) applyTaskPriorities(snap *schedule.Snapshot) {
	coord.ApplyPriorities(snap, c.executionConfig().TaskPriorities)
}

func (c *deskCoordinator) annotateTaskPriorities(raw json.RawMessage) (json.RawMessage, error) {
	return coord.AnnotatePriorities(raw, c.executionConfig().TaskPriorities)
}

func synchronousIntakeJobBudget(operationTimeout time.Duration) time.Duration {
	return max(longRunningWriteTimeout, coord.IntakeJobBudget(operationTimeout))
}
