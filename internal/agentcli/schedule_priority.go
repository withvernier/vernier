package agentcli

import "vernier/internal/schedule"

func schedulePriority(title string) int {
	return schedule.Priority(title)
}
