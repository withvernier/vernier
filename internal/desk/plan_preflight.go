package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/openspec"
)

const sharedCheckScenarioCode = "shared_check_scenario"

type preflightTaskCheckEntry struct {
	TaskID string
	Label  string
	Repo   string
	Branch string
	Part   string
	Checks []string
}

func (w work) evaluatePlanPreflightForRepo(repoKey string, rows []Criteria) ([]openspec.PlanPreflightWarning, error) {
	return w.evaluatePlanPreflightForTask(repoKey, "", "", rows)
}

func (w work) evaluatePlanPreflightForTask(repoKey, branch, taskID string, rows []Criteria) ([]openspec.PlanPreflightWarning, error) {
	if w.app == nil || len(rows) == 0 {
		return nil, nil
	}
	repoKey = strings.TrimSpace(repoKey)
	if repoKey == "" {
		repoKey = w.app.project
	}
	if repoKey == "" {
		return nil, nil
	}
	repo, ok := w.app.repos[repoKey]
	if !ok || strings.TrimSpace(repo.Path) == "" {
		return nil, nil
	}
	branch = strings.TrimSpace(branch)
	if branch == "" {
		branch = repo.Branch
		if activeRepo, activeOK := w.app.activeRepo(); activeOK && activeRepo.Key == repoKey && strings.TrimSpace(activeRepo.Branch) != "" {
			branch = activeRepo.Branch
		}
	}
	policy := LoadRepoPolicy(repo.Path)
	existing := w.loadActiveBranchCheckScenarios(repoKey, branch, taskID)
	return runDeskPlanPreflightWithChecks(w.Context, repo.Path, policy, branch, taskID, rows, existing)
}

func (w work) evaluateProposalPreflight(c Command) ([]openspec.PlanPreflightWarning, error) {
	rows := c.Rows
	if len(rows) == 0 && strings.Contains(c.Body, "vrn-plan") {
		extracted, found, err := extractProposalPlanDraft(c.Body)
		if err == nil && found {
			rows = extracted
		}
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return w.evaluatePlanPreflightForTask(c.Repo, c.Branch, c.Task, rows)
}

func runDeskPlanPreflight(ctx context.Context, repoPath string, policy RiskPolicy, rows []Criteria) ([]openspec.PlanPreflightWarning, error) {
	return runDeskPlanPreflightWithChecks(ctx, repoPath, policy, "", "", rows, nil)
}

func runDeskPlanPreflightWithChecks(
	ctx context.Context,
	repoPath string,
	policy RiskPolicy,
	branch string,
	excludeTaskID string,
	rows []Criteria,
	existing []preflightTaskCheckEntry,
) ([]openspec.PlanPreflightWarning, error) {
	if strings.TrimSpace(repoPath) == "" || len(rows) == 0 {
		return nil, nil
	}
	parts := make([]openspec.PlanPreflightPart, 0, len(rows))
	for i, row := range rows {
		if len(row.Paths) == 0 {
			continue
		}
		parts = append(parts, openspec.PlanPreflightPart{
			Part:  "R" + strconv.Itoa(i+1),
			Paths: row.Paths,
		})
	}
	var warnings []openspec.PlanPreflightWarning
	if len(parts) > 0 {
		warnings = openspec.RunPlanPreflight(repoPath, parts, openspec.PlanPreflightOptions{})
		for _, part := range parts {
			policyWarnings := EvaluatePolicyCoupling(policy.PlanCoupling, part.Part, part.Paths)
			warnings = append(warnings, policyWarnings...)
			warnings = append(warnings, gitPreflightWarnings(ctx, repoPath, part, policyWarnings)...)
		}
	}
	warnings = append(warnings, sharedCheckScenarioWarnings(branch, excludeTaskID, rows, existing)...)
	if policy.EffectivePlanPreflight() == PlanPreflightModeBlock {
		var blockers []openspec.PlanPreflightWarning
		for _, warning := range warnings {
			if warning.Code != gitHistoryUnavailable && warning.Code != sharedCheckScenarioCode {
				blockers = append(blockers, warning)
			}
		}
		if len(blockers) > 0 {
			return warnings, problem(formatPlanPreflightBlockError(blockers))
		}
	}
	return warnings, nil
}

func (w work) loadActiveBranchCheckScenarios(repoKey, branch, excludeTaskID string) []preflightTaskCheckEntry {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return nil
	}
	var raw json.RawMessage
	var err error
	switch {
	case w.Tx != nil:
		err = w.Tx.QueryRow(w.Context, stateQuery).Scan(&raw)
	case w.app != nil && w.app.db != nil:
		err = w.app.db.QueryRow(w.Context, stateQuery).Scan(&raw)
	default:
		return nil
	}
	if err != nil || len(raw) == 0 {
		return nil
	}
	var snap struct {
		Tasks []struct {
			ID           string `json:"id"`
			Number       int    `json:"number"`
			Repo         string `json:"repo"`
			Branch       string `json:"branch"`
			State        string `json:"state"`
			ClosedStatus string `json:"closed_status"`
			Parts        []struct {
				Key            string   `json:"key"`
				RequiredChecks []string `json:"required_checks"`
			} `json:"parts"`
		} `json:"tasks"`
	}
	if json.Unmarshal(raw, &snap) != nil {
		return nil
	}
	out := make([]preflightTaskCheckEntry, 0)
	for _, task := range snap.Tasks {
		if task.ID == excludeTaskID || !isActivePreflightTask(task.State, task.ClosedStatus) {
			continue
		}
		if repoKey != "" && strings.TrimSpace(task.Repo) != repoKey {
			continue
		}
		if strings.TrimSpace(task.Branch) != branch {
			continue
		}
		taskLabel := task.ID
		if task.Number > 0 {
			taskLabel = fmt.Sprintf("VRN-%d", task.Number)
		}
		for _, part := range task.Parts {
			if len(part.RequiredChecks) == 0 {
				continue
			}
			label := taskLabel
			if strings.TrimSpace(part.Key) != "" {
				label = taskLabel + ":" + strings.TrimSpace(part.Key)
			}
			out = append(out, preflightTaskCheckEntry{
				TaskID: task.ID,
				Label:  label,
				Repo:   strings.TrimSpace(task.Repo),
				Branch: strings.TrimSpace(task.Branch),
				Part:   strings.TrimSpace(part.Key),
				Checks: part.RequiredChecks,
			})
		}
	}
	return out
}

func isActivePreflightTask(state, closedStatus string) bool {
	if strings.TrimSpace(closedStatus) != "" {
		return false
	}
	switch strings.TrimSpace(state) {
	case "evidence_complete", "cancelled", "superseded", "closed", "done", "merged":
		return false
	default:
		return true
	}
}

func sharedCheckScenarioWarnings(branch, excludeTaskID string, rows []Criteria, existing []preflightTaskCheckEntry) []openspec.PlanPreflightWarning {
	branch = strings.TrimSpace(branch)
	if branch == "" || len(rows) == 0 || len(existing) == 0 {
		return nil
	}
	byCheck := make(map[string][]string)
	for _, entry := range existing {
		if strings.TrimSpace(entry.Branch) != branch {
			continue
		}
		if excludeTaskID != "" && entry.TaskID == excludeTaskID {
			continue
		}
		label := strings.TrimSpace(entry.Label)
		if label == "" {
			label = strings.TrimSpace(entry.TaskID)
		}
		for _, raw := range entry.Checks {
			check := strings.TrimSpace(raw)
			if check == "" {
				continue
			}
			if !slices.Contains(byCheck[check], label) {
				byCheck[check] = append(byCheck[check], label)
			}
		}
	}
	if len(byCheck) == 0 {
		return nil
	}
	for check := range byCheck {
		slices.Sort(byCheck[check])
	}
	var warnings []openspec.PlanPreflightWarning
	for i, row := range rows {
		partKey := "R" + strconv.Itoa(i+1)
		seen := make(map[string]bool, len(row.RequiredChecks))
		for _, raw := range row.RequiredChecks {
			check := strings.TrimSpace(raw)
			if check == "" || seen[check] {
				continue
			}
			seen[check] = true
			peers := byCheck[check]
			if len(peers) == 0 {
				continue
			}
			warnings = append(warnings, openspec.PlanPreflightWarning{
				Code:       sharedCheckScenarioCode,
				Part:       partKey,
				Path:       check,
				Overlaps:   slices.Clone(peers),
				Message:    fmt.Sprintf("Сценарий -check «%s» на ветке %s уже используется в активных/запланированных задачах: %s", check, branch, strings.Join(peers, ", ")),
				Suggestion: "Разведите имена сценариев -check или выполняйте задачи последовательно, чтобы избежать коллизий проверок на ветке.",
			})
		}
	}
	return warnings
}

func formatPlanPreflightBlockError(warnings []openspec.PlanPreflightWarning) string {
	var b strings.Builder
	b.WriteString("Plan Preflight (режим block) отклонил план:")
	for _, w := range warnings {
		fmt.Fprintf(&b, "\n- [%s] %s (%s): %s", w.Code, w.Part, w.Path, w.Message)
	}
	return b.String()
}
