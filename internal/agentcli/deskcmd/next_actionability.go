package deskcmd

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/agentcli/workflow"
)

const nextActionabilityPageSize = 100

type nextActionabilityOwner struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
}

type nextActionabilityCompletion struct {
	Accepted            bool `json:"accepted"`
	MergeVerified       bool `json:"merge_verified"`
	DeploymentConfirmed bool `json:"deployment_confirmed"`
}

type nextActionabilityStep struct {
	Phase            string                 `json:"phase"`
	Group            string                 `json:"group"`
	Owner            nextActionabilityOwner `json:"owner"`
	PrimaryAction    string                 `json:"primary_action,omitempty"`
	AvailableActions []string               `json:"available_actions,omitempty"`
	Reason           string                 `json:"reason"`
	DecisionOrigin   string                 `json:"decision_origin,omitempty"`
	ActionScope      string                 `json:"action_scope,omitempty"`
	BlockedByTask    string                 `json:"blocked_by_task,omitempty"`
	BlockedByPart    string                 `json:"blocked_by_part,omitempty"`
	BlockedHint      string                 `json:"blocked_hint,omitempty"`
}

type nextPartActionability struct {
	Part string `json:"part"`
	nextActionabilityStep
	Completion nextActionabilityCompletion `json:"completion"`
}

type nextTaskActionability struct {
	TaskID      string `json:"task_id"`
	Number      int32  `json:"number,omitempty"`
	Code        string `json:"code,omitempty"`
	Title       string `json:"title,omitempty"`
	Lifecycle   string `json:"lifecycle"`
	PrimaryPart string `json:"primary_part,omitempty"`
	nextActionabilityStep
	SecondaryParts []nextPartActionability     `json:"secondary_parts,omitempty"`
	Completion     nextActionabilityCompletion `json:"completion"`
}

type nextActionabilityCounts struct {
	Mine  int `json:"mine"`
	Other int `json:"other"`
	Past  int `json:"past"`
}

type nextActionabilityPage struct {
	Items  []nextTaskActionability `json:"items"`
	Counts nextActionabilityCounts `json:"counts"`
	Rev    int64                   `json:"rev"`
}

type nextActionabilityProjection struct {
	rev  int64
	step nextTaskActionability
}

func readNextActionabilityPage(ctx context.Context, c *deskclient.Client, path string, rev int64) (nextActionabilityPage, bool) {
	var page nextActionabilityPage
	if err := c.RequestWithProblem(ctx, http.MethodGet, path, nil, &page); err != nil {
		return page, false
	}
	if page.Items == nil || page.Rev <= 0 || (rev != 0 && page.Rev != rev) {
		return page, false
	}
	if page.Counts.Mine < 0 || page.Counts.Other < 0 || page.Counts.Past < 0 {
		return page, false
	}
	return page, true
}

func buildNextActionabilityPath(repo string, past bool, limit, offset int) string {
	q := url.Values{}
	if past {
		q.Set("group", "past")
	} else {
		q.Set("include_closed", "false")
	}
	if repo != "" {
		q.Set("repo", repo)
	}
	q.Set("limit", strconv.Itoa(limit))
	q.Set("offset", strconv.Itoa(offset))
	return "/api/actionability?" + q.Encode()
}

func validTaskActionability(item nextTaskActionability) bool {
	switch item.Group {
	case "mine", "other", "past":
	default:
		return false
	}
	switch item.Lifecycle {
	case "", "open", "cancelled", "superseded":
	default:
		return false
	}
	switch item.Phase {
	case "plan", "review", "running", "rework", "ready", "merge", "blocked", "done":
		return true
	default:
		return false
	}
}

func scanNextActionabilityBucket(ctx context.Context, c *deskclient.Client, repo, taskID string, past bool, rev int64) (*nextTaskActionability, int64, nextActionabilityCounts, bool) {
	var counts nextActionabilityCounts
	for offset := 0; ; {
		path := buildNextActionabilityPath(repo, past, nextActionabilityPageSize, offset)
		page, ok := readNextActionabilityPage(ctx, c, path, rev)
		if !ok {
			return nil, 0, counts, false
		}
		rev = page.Rev
		counts = page.Counts
		for i := range page.Items {
			item := page.Items[i]
			if past && item.Group != "past" {
				return nil, 0, counts, false
			}
			if !past && item.Group != "mine" && item.Group != "other" {
				return nil, 0, counts, false
			}
			if item.TaskID == taskID {
				if !validTaskActionability(item) {
					return nil, 0, counts, false
				}
				return &item, rev, counts, true
			}
		}
		offset += len(page.Items)
		total := page.Counts.Mine + page.Counts.Other
		if past {
			total = page.Counts.Past
		}
		if offset >= total {
			return nil, rev, counts, true
		}
		if len(page.Items) == 0 {
			return nil, 0, counts, false
		}
	}
}

func readTaskActionability(ctx context.Context, c *deskclient.Client, t task) (*nextActionabilityProjection, bool) {
	if t.Kind == "group" || strings.TrimSpace(t.ID) == "" || strings.TrimSpace(c.EffectiveBaseURL()) == "" {
		return nil, false
	}
	preferPast := t.Closed() || t.State == "evidence_complete"
	item, rev, counts, ok := scanNextActionabilityBucket(ctx, c, t.Repo, t.ID, preferPast, 0)
	if !ok {
		return nil, false
	}
	if item != nil {
		return &nextActionabilityProjection{rev: rev, step: *item}, true
	}
	otherTotal := counts.Past
	if preferPast {
		otherTotal = counts.Mine + counts.Other
	}
	if otherTotal <= 0 {
		return nil, false
	}
	item, rev, _, ok = scanNextActionabilityBucket(ctx, c, t.Repo, t.ID, !preferPast, rev)
	if !ok || item == nil {
		return nil, false
	}
	return &nextActionabilityProjection{rev: rev, step: *item}, true
}

func applyNextActionability(ctx context.Context, origin string, s state, t task, checkout object, hasQuestions bool, step nextTaskActionability, out object) error {
	if step.Lifecycle == "cancelled" || step.Lifecycle == "superseded" {
		out["next"] = "done"
		return nil
	}
	var progress resultProgress
	hasProgress := false
	if t.State == "results_due" && t.Verdict == "approve" {
		var err error
		progress, err = taskResultProgress(t, checkout)
		if err != nil {
			return err
		}
		hasProgress = true
		out["parts_due"], out["reviews"] = progress.ready, progress.reviews
	}

	resumeRun := matchingRunForStep(t, step, checkout, progress.resume)
	if resumeRun != nil {
		out["resume"] = resumeRun.ID
		if resumeRun.Holder != "" {
			out["holder"] = resumeRun.Holder
		}
	}

	out["next"] = nextStepFromActionability(t, step, resumeRun != nil, hasQuestions)
	if hasProgress {
		enrichNextPreflight(ctx, origin, s, t, progress.ready, out)
	}
	return nil
}

func matchingRunForStep(t task, step nextTaskActionability, checkout object, fallback *binding) *binding {
	if checkout == nil {
		return nil
	}
	if step.Reason == "active_run" || step.Phase == "running" {
		if step.PrimaryPart == "" {
			return fallback
		}
		for i := range t.Runs {
			run := &t.Runs[i]
			if run.Part == step.PrimaryPart && checkout["root"] == run.Root && checkout["branch"] == run.Branch {
				return run
			}
		}
		return nil
	}
	return fallback
}

func nextStepFromActionability(t task, step nextTaskActionability, hasResume, hasQuestions bool) string {
	switch step.Reason {
	case "cancelled", "superseded", "evidence_complete":
		return "done"
	case "plan_due", "plan_returned":
		return "plan"
	case "plan_review_due":
		return "wait_plan"
	case "result_review_due":
		return "wait_result"
	case "critical_review_due":
		return "wait_critical"
	case "critical_returned", "critical_renewal_due":
		return "request_critical"
	case "critical_unavailable":
		return partCriticalStep(t, step.PrimaryPart)
	case "checks_due":
		return "checks"
	case "merge_due":
		return "developer_merge"
	case "active_run":
		if hasQuestions {
			return "review_questions"
		}
		if hasResume {
			return "resume"
		}
		return "locate_checkout"
	case "part_ready", "part_rework_due":
		if hasQuestions {
			return "review_questions"
		}
		return "prepare_result"
	case "dependency_due":
		if hasQuestions {
			return "review_questions"
		}
		return "inspect"
	case "unknown_task_state", "unknown_part_state", "part_facts_missing", "task_not_ready_to_merge":
		return "inspect"
	}

	switch step.Phase {
	case "plan":
		return "plan"
	case "review":
		if step.PrimaryPart == "" {
			return "wait_plan"
		}
		return "wait_result"
	case "running":
		if hasQuestions {
			return "review_questions"
		}
		if hasResume {
			return "resume"
		}
		return "locate_checkout"
	case "ready", "rework":
		if step.PrimaryPart == "" {
			return "plan"
		}
		if hasQuestions {
			return "review_questions"
		}
		return "prepare_result"
	case "merge":
		return "developer_merge"
	case "done":
		return "done"
	default:
		return "inspect"
	}
}

func partCriticalStep(t task, partKey string) string {
	if partKey == "" {
		return "inspect"
	}
	p := workflow.LookupPart(t, partKey)
	if step := p.CriticalStep(); step != "" {
		return step
	}
	return "inspect"
}
