package transaction

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/openspec"
)

func (w Work) evaluatePlanPreflightForTask(repoKey, branch, taskID string, rows []Criteria) ([]openspec.PlanPreflightWarning, error) {
	if w.Services == nil || len(rows) == 0 {
		return nil, nil
	}
	repoKey = strings.TrimSpace(repoKey)
	if repoKey == "" {
		repoKey = w.Services.Project
	}
	if repoKey == "" {
		return nil, nil
	}
	repo, ok := w.Services.Repos[repoKey]
	if !ok || strings.TrimSpace(repo.Path) == "" {
		return nil, nil
	}
	branch = strings.TrimSpace(branch)
	if branch == "" {
		branch = repo.Branch
		if activeRepo, activeOK := w.Services.ActiveRepo(); activeOK && activeRepo.Key == repoKey && strings.TrimSpace(activeRepo.Branch) != "" {
			branch = activeRepo.Branch
		}
	}
	policy := reviewpolicy.LoadRepoPolicy(repo.Path)
	existing := w.loadActiveBranchCheckScenarios(repoKey, branch, taskID)
	return runDeskPlanPreflightWithChecks(w.Context, repo.Path, policy, branch, taskID, rows, existing)
}

func (w Work) evaluateProposalPreflight(c Command) ([]openspec.PlanPreflightWarning, error) {
	rows := c.Rows
	if len(rows) == 0 && strings.Contains(c.Body, "vrn-plan") {
		extracted, found, err := ExtractProposalPlanDraft(c.Body)
		if err == nil && found {
			rows = extracted
		}
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return w.evaluatePlanPreflightForTask(c.Repo, c.Branch, c.Task, rows)
}

func RunDeskPlanPreflight(ctx context.Context, repoPath string, policy reviewpolicy.RiskPolicy, rows []Criteria) ([]openspec.PlanPreflightWarning, error) {
	return runDeskPlanPreflightWithChecks(ctx, repoPath, policy, "", "", rows, nil)
}

func runDeskPlanPreflightWithChecks(
	ctx context.Context,
	repoPath string,
	policy reviewpolicy.RiskPolicy,
	branch string,
	excludeTaskID string,
	rows []Criteria,
	existing []planning.CheckEntry,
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
		_, opts, err := policy.Erosion.Resolve()
		if err != nil {
			return nil, err
		}
		warnings = openspec.RunPlanPreflight(repoPath, parts, opts)
		for _, part := range parts {
			policyWarnings := reviewpolicy.EvaluatePolicyCoupling(policy.PlanCoupling, part.Part, part.Paths)
			warnings = append(warnings, policyWarnings...)
			warnings = append(warnings, reviewpolicy.GitPreflightWarnings(ctx, repoPath, part, policyWarnings)...)
		}
	}
	warnings = append(warnings, planning.SharedCheckWarnings(branch, excludeTaskID, rows, existing)...)
	if policy.EffectivePlanPreflight() == reviewpolicy.PlanPreflightModeBlock {
		var blockers []openspec.PlanPreflightWarning
		for _, warning := range warnings {
			if warning.Code != reviewpolicy.GitHistoryUnavailable && warning.Code != planning.SharedCheckScenarioCode {
				blockers = append(blockers, warning)
			}
		}
		if len(blockers) > 0 {
			return warnings, problem(planning.FormatBlockError(blockers))
		}
	}
	return warnings, nil
}

func (w Work) loadActiveBranchCheckScenarios(repoKey, branch, excludeTaskID string) []planning.CheckEntry {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return nil
	}
	var raw json.RawMessage
	var err error
	switch {
	case w.Tx != nil:
		err = w.Tx.QueryRow(w.Context, w.Services.StateQuery).Scan(&raw)
	case w.Services != nil && w.Services.DB != nil:
		err = w.Services.DB.QueryRow(w.Context, w.Services.StateQuery).Scan(&raw)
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
	out := make([]planning.CheckEntry, 0)
	for _, task := range snap.Tasks {
		if task.ID == excludeTaskID || !planning.IsActiveTask(task.State, task.ClosedStatus) {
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
			out = append(out, planning.CheckEntry{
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
