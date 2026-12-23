package coord

import (
	"strings"

	"vernier/internal/coordinator"
	"vernier/internal/schedule"
)

// CollectNeedsPlanParts returns planning dispatch candidates for the given project.
func CollectNeedsPlanParts(tasks []schedule.Task, project string) []schedule.Part {
	project = strings.TrimSpace(project)
	if project == "" {
		return nil
	}

	var parts []schedule.Part
	for _, task := range tasks {
		// Desk snapshots use the closed status as State when a task is closed.
		if task.Kind == "group" || task.State != "needs_plan" || task.Request != 0 {
			continue
		}
		if strings.TrimSpace(task.Repo) != project {
			continue
		}
		parts = append(parts, schedule.Part{
			Task:     task.Key(),
			Title:    task.Title,
			Priority: task.Priority,
			Part:     coordinator.PlanDispatchPartKey,
			Plan:     task.Plan,
			Repo:     project,
			Branch:   task.Branch,
			State:    task.State,
		})
	}
	return parts
}
