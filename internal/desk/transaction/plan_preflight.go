package transaction

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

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

func (w Work) queryActiveBranchRequiredChecks(params dbgen.ListActiveBranchRequiredChecksParams) ([]dbgen.ListActiveBranchRequiredChecksRow, error) {
	ctx := w.Context
	if ctx == nil {
		ctx = context.Background()
	}
	if w.Services != nil && w.Services.DB != nil {
		return dbgen.New(w.Services.DB).ListActiveBranchRequiredChecks(ctx, params)
	}
	if w.Tx == nil {
		return nil, nil
	}
	sp, err := w.Tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := dbgen.New(sp).ListActiveBranchRequiredChecks(ctx, params)
	if err != nil {
		rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = sp.Rollback(rbCtx)
		return nil, err
	}
	if commitErr := sp.Commit(ctx); commitErr != nil {
		rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = sp.Rollback(rbCtx)
		return nil, commitErr
	}
	return rows, nil
}

func (w Work) loadActiveBranchCheckScenarios(repoKey, branch, excludeTaskID string) []planning.CheckEntry {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return nil
	}
	rows, err := w.queryActiveBranchRequiredChecks(dbgen.ListActiveBranchRequiredChecksParams{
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
	rows, err := dbgen.New(db).LoadMigrationReservations(w.Context, dbgen.LoadMigrationReservationsParams{
		Repo:          repoKey,
		ExcludeTaskID: strings.TrimSpace(excludeTaskID),
	})
	if err != nil {
		return nil, fmt.Errorf("load migration reservations: %w", err)
	}

	reservations := make([]planning.MigrationReservation, 0, len(rows))
	for _, row := range rows {
		var paths []string
		if err := json.Unmarshal(row.Paths, &paths); err != nil {
			return nil, fmt.Errorf("read migration reservation: %w", err)
		}
		label := row.TaskID
		if row.Number != nil && *row.Number > 0 {
			label = fmt.Sprintf("VRN-%d", *row.Number)
		}
		reservations = append(reservations, planning.MigrationReservation{Label: label + ":" + row.Part, Paths: paths})
	}
	return reservations, nil
}
