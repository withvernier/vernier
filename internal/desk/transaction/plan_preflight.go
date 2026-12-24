package transaction

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"vernier/internal/desk/core/planning"
	"vernier/internal/desk/dbgen"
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
	policy := reviewpolicy.LoadRepoPolicyForBranch(repo.Path, branch)
	existing := w.loadActiveBranchCheckScenarios(repoKey, branch, taskID)
	var migrations []planning.MigrationReservation
	if planning.PlansExtraMigration(rows) {
		var err error
		migrations, err = w.loadMigrationReservations(repoKey, taskID)
		if err != nil {
			return nil, err
		}
	}
	warnings, err := runDeskPlanPreflightCore(w.Context, repo.Path, policy, branch, taskID, rows, existing, migrations)
	if err != nil {
		return nil, err
	}
	warnings = append(warnings, w.evaluateIntentDriftWarnings(repoKey, taskID, rows, warnings)...)
	return finalizeDeskPlanPreflight(policy, warnings)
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
	warnings, err := runDeskPlanPreflightCore(ctx, repoPath, policy, "", "", rows, nil, nil)
	if err != nil {
		return nil, err
	}
	return finalizeDeskPlanPreflight(policy, warnings)
}

func runDeskPlanPreflightCore(
	ctx context.Context,
	repoPath string,
	policy reviewpolicy.RiskPolicy,
	branch string,
	excludeTaskID string,
	rows []Criteria,
	existing []planning.CheckEntry,
	migrations []planning.MigrationReservation,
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
	warnings = append(warnings, planning.MigrationPreflightWarnings(ctx, repoPath, branch, rows, migrations)...)
	return warnings, nil
}

func finalizeDeskPlanPreflight(policy reviewpolicy.RiskPolicy, warnings []openspec.PlanPreflightWarning) ([]openspec.PlanPreflightWarning, error) {
	if policy.EffectivePlanPreflight() == reviewpolicy.PlanPreflightModeBlock {
		var blockers []openspec.PlanPreflightWarning
		for _, warning := range warnings {
			if !planning.IsInformationalWarning(warning.Code) && warning.Code != reviewpolicy.GitHistoryUnavailable {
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
	var q *dbgen.Queries
	switch {
	case w.Tx != nil:
		q = dbgen.New(w.Tx)
	case w.Services != nil && w.Services.DB != nil:
		q = dbgen.New(w.Services.DB)
	default:
		return nil
	}
	rows, err := q.ListActiveBranchRequiredChecks(w.Context, dbgen.ListActiveBranchRequiredChecksParams{
		Branch:        branch,
		Repo:          strings.TrimSpace(repoKey),
		ExcludeTaskID: strings.TrimSpace(excludeTaskID),
	})
	if err != nil || len(rows) == 0 {
		return nil
	}
	out := make([]planning.CheckEntry, 0, len(rows))
	for _, row := range rows {
		if !planning.IsActiveTask(row.State, row.ClosedStatus) || len(row.RequiredChecks) == 0 {
			continue
		}
		taskLabel := row.TaskID
		if row.Number != nil && *row.Number > 0 {
			taskLabel = fmt.Sprintf("VRN-%d", *row.Number)
		}
		part := strings.TrimSpace(row.Part)
		label := taskLabel
		if part != "" {
			label = taskLabel + ":" + part
		}
		out = append(out, planning.CheckEntry{
			TaskID: row.TaskID,
			Label:  label,
			Repo:   strings.TrimSpace(row.Repo),
			Branch: strings.TrimSpace(row.Branch),
			Part:   part,
			Checks: row.RequiredChecks,
		})
	}
	return out
}

func (w Work) loadMigrationReservations(repoKey, excludeTaskID string) ([]planning.MigrationReservation, error) {
	var db dbgen.DBTX
	switch {
	case w.Tx != nil:
		db = w.Tx
	case w.Services != nil && w.Services.DB != nil:
		db = w.Services.DB
	default:
		return nil, nil
	}

	// An approved baseline still reserves paths while a replacement is open or returned.
	rows, err := db.Query(w.Context, `
		WITH live_plans AS (
			SELECT task_id, plan_rev FROM current_plan WHERE verdict IS NULL
			UNION ALL
			SELECT task_id, plan_rev FROM approved_plan
		)
		SELECT t.id::text, i.number, s.part, s.paths
		FROM item i
		JOIN task t ON t.id = i.task_id
		JOIN live_plans p ON p.task_id = t.id
		JOIN desk_scope s ON (s.task_id, s.plan_rev) = (p.task_id, p.plan_rev)
		LEFT JOIN work_progress w ON w.task_id = t.id
		WHERE btrim(i.repo) = $1 AND t.id::text <> $2
		  AND t.closed_status IS NULL
		  AND COALESCE(w.state, '') NOT IN ('evidence_complete', 'cancelled', 'superseded', 'closed', 'done', 'merged')
		  AND jsonb_typeof(s.paths) = 'array'
	`, repoKey, strings.TrimSpace(excludeTaskID))
	if err != nil {
		return nil, fmt.Errorf("load migration reservations: %w", err)
	}
	defer rows.Close()

	var reservations []planning.MigrationReservation
	for rows.Next() {
		var taskID, part string
		var number *int32
		var paths []string
		if err := rows.Scan(&taskID, &number, &part, &paths); err != nil {
			return nil, fmt.Errorf("read migration reservation: %w", err)
		}
		label := taskID
		if number != nil && *number > 0 {
			label = fmt.Sprintf("VRN-%d", *number)
		}
		reservations = append(reservations, planning.MigrationReservation{Label: label + ":" + part, Paths: paths})
	}
	return reservations, rows.Err()
}
