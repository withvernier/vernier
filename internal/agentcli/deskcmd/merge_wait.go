package deskcmd

import (
	"slices"
	"strings"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"

	"vernier/internal/schedule"
)

// This is a task-level diagnostic, not a per-part merge gate. The Desk state
// remains the only source of readiness for A4.
type MergeWait struct {
	Readiness   string              `json:"readiness"`
	Accepted    []WaitingResult     `json:"accepted"`
	Unfinished  map[string]string   `json:"unfinished_parts,omitempty"`
	Depends     map[string][]string `json:"depends,omitempty"`
	Unmet       map[string][]string `json:"unmet_dependencies,omitempty"`
	ChecksDue   map[string][]string `json:"checks_due,omitempty"`
	CheckCounts map[string]int      `json:"checks_due_count,omitempty"`
}

type WaitingResult struct {
	Part       string `json:"part"`
	Request    int64  `json:"request,omitempty"`
	ApprovedAt string `json:"approved_at,omitempty"`
	SHA        string `json:"sha"`
}

func ProjectMergeWait(s state, t task) *MergeWait {
	if t.Kind == "group" || t.Repo == "" || t.Verdict != "approve" {
		return nil
	}
	wait := &MergeWait{Readiness: t.State}
	switch t.State {
	case "results_due", "checks_due":
	case "merge_due":
		wait.Readiness = "ready_for_a4"
	default:
		return nil
	}

	// Match by current request, including an unchanged part carried forward
	// from an earlier plan. An old approval or proof must not mask a resubmit.
	for _, p := range t.Parts {
		sha := p.Commits[t.Repo]
		if p.State != "accepted" || sha == "" || !slices.Contains(p.Due, t.Repo) {
			continue
		}
		result := WaitingResult{Part: p.Key, Request: p.Request, SHA: sha}
		var proved bool
		for _, r := range t.History {
			if r.ID == p.Request && r.Key == p.Key && r.Decision == "approve" && t.Current(r) {
				result.ApprovedAt = r.When
				proved = strings.TrimSpace(r.Proof) != ""
				break
			}
		}
		if !proved {
			wait.Accepted = append(wait.Accepted, result)
		}
	}
	if len(wait.Accepted) == 0 {
		return nil
	}

	wait.Unfinished = make(map[string]string)
	wait.ChecksDue = make(map[string][]string)
	wait.Depends = make(map[string][]string)
	wait.Unmet = make(map[string][]string)
	current := workflow.ToScheduleTask(t)
	byKey := map[string]schedule.Task{t.Key(): current}
	for _, p := range t.Parts {
		if p.State != "accepted" {
			wait.Unfinished[p.Key] = p.State
		}
		if len(p.ChecksDue) > 0 {
			wait.ChecksDue[p.Key] = p.ChecksDue
		}
		if len(p.Depends) == 0 {
			continue
		}
		// Record both directions as declared, never infer an edge from order,
		// overlapping paths, or the presence of an unfinished neighbour.
		wait.Depends[p.Key] = p.Depends
		for _, dep := range p.Depends {
			key, _, _ := strings.Cut(dep, ":")
			if _, ok := byKey[key]; !ok && deskclient.TaskKey.MatchString(key) {
				if other, err := s.Lookup(key); err == nil {
					byKey[key] = workflow.ToScheduleTask(other)
				}
			}
		}
		for _, reason := range schedule.UnmetDependencies(current, workflow.ToSchedulePartSpec(p), byKey) {
			wait.Unmet[p.Key] = append(wait.Unmet[p.Key], reason.Depends...)
		}
	}
	return wait
}
