package coordination

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/reviewpolicy"
	"vernier/internal/desk/riskpath"
	"vernier/internal/desk/transaction"
)

const (
	chiefIntentDriftTimeout = 2 * time.Second
	maxChiefIntentPlanParts = 24
)

type chiefIntentDriftTarget struct {
	taskKey             string
	taskNumber          int64
	requestID, intakeID int64
}

func (e *ChiefEngine) chiefPlanIntentDrift(ctx context.Context, pending []coordinator.ChiefPendingDecision) []coordinator.ChiefIntentDriftAdvisory {
	var targets []chiefIntentDriftTarget
	for _, d := range pending {
		if d.Gate != "A2" || d.Kind != "plan" || d.Integrity != "trusted" || d.RequestID <= 0 {
			continue
		}
		// PendingDecisionsFromState uses the Desk VRN key for A2.
		if n, ok := riskpath.ParseTaskKey(riskpath.DefaultTaskPrefix, d.TaskKey); ok {
			targets = append(targets, chiefIntentDriftTarget{taskKey: d.TaskKey, taskNumber: n, requestID: d.RequestID})
		}
	}
	return e.chiefIntentDrift(ctx, targets)
}

func (e *ChiefEngine) chiefIntakeIntentDrift(ctx context.Context, items []coordinator.ChiefIntakeBrief) []coordinator.ChiefIntentDriftAdvisory {
	prefix := effectiveTaskPrefix(e.app)
	var targets []chiefIntentDriftTarget
	for _, item := range items {
		b := item.Brief
		if item.JobID <= 0 || !strings.EqualFold(strings.TrimSpace(b.Confidentiality), coordinator.IntakeConfidentialityPublic) ||
			!strings.EqualFold(strings.TrimSpace(b.Integrity), coordinator.IntakeIntegrityUntrusted) {
			continue
		}
		if n, ok := riskpath.ParseTaskKey(prefix, b.SuggestedTaskKey); ok {
			targets = append(targets, chiefIntentDriftTarget{
				taskKey: riskpath.FormatTaskKey(prefix, n), taskNumber: n, intakeID: item.JobID,
			})
		}
	}
	return e.chiefIntentDrift(ctx, targets)
}

func (e *ChiefEngine) chiefIntentDrift(ctx context.Context, targets []chiefIntentDriftTarget) []coordinator.ChiefIntentDriftAdvisory {
	if len(targets) == 0 || e.app == nil || e.app.DB == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, chiefIntentDriftTimeout)
	defer cancel()
	var out []coordinator.ChiefIntentDriftAdvisory
	for _, target := range targets {
		if ctx.Err() != nil {
			break
		}
		out = append(out, e.evaluateChiefIntentDrift(ctx, target)...)
	}
	return out
}

func (e *ChiefEngine) evaluateChiefIntentDrift(ctx context.Context, target chiefIntentDriftTarget) []coordinator.ChiefIntentDriftAdvisory {
	scope, ok := e.loadChiefIntentDriftScope(ctx, target)
	if !ok {
		return nil
	}
	repo, configured := e.app.Repos[scope.repo]
	if !configured && scope.repo != e.ProjectKey() {
		return nil
	}
	prefix := effectiveTaskPrefix(e.app)
	if repo.Path != "" {
		prefix = reviewpolicy.LoadRepoPolicy(repo.Path).EffectiveTaskPrefix()
	}
	eval := transaction.EvaluateIntentDriftFromPool(ctx, e.app.DB, transaction.IntentDriftQuery{
		ProjectKey: e.ProjectKey(), RepoKey: scope.repo, RepoPath: repo.Path, TaskPrefix: prefix,
		ExcludeTaskID: scope.taskID, Rows: scope.rows,
	})
	if len(eval.Advisories) == 0 || !e.chiefIntentScopeCurrent(ctx, scope, target.requestID) {
		return nil
	}
	var out []coordinator.ChiefIntentDriftAdvisory
	for _, a := range eval.Advisories {
		out = append(out, coordinator.ChiefIntentDriftAdvisory{
			TaskKey: target.taskKey, PlanVersion: scope.planRev, RequestID: target.requestID, IntakeJobID: target.intakeID,
			Code: a.Code, Part: a.Part, Path: a.Path, Components: a.Components, Candidates: a.Candidates, Factors: a.Factors,
			Score: a.Score, SampleTasks: a.SampleTasks, AffectedTasks: a.AffectedTasks, TotalSamples: a.TotalSamples,
			RevisionTasks: a.RevisionTasks, ResultReworkTasks: a.ResultReworkTasks, EvalFailureTasks: a.EvalFailureTasks,
			EvalFailureTotal: a.EvalFailureTotal, FrictionTasks: a.FrictionTasks,
		})
	}
	return out
}

func (e *ChiefEngine) chiefIntentScopeCurrent(ctx context.Context, scope chiefIntentDriftScope, requestID int64) bool {
	// The history read can overlap a decision, replanning, or task closure.
	const query = `
SELECT EXISTS (
    SELECT FROM current_plan p JOIN task t ON t.id = p.task_id
    WHERE p.task_id = $1::text::uuid AND p.plan_rev = $2 AND t.closed_status IS NULL
      AND ($3::bigint = 0 OR (p.request_id = $3 AND p.verdict IS NULL))
)`
	var current bool
	err := e.app.DB.QueryRow(ctx, query, scope.taskID, scope.planRev, requestID).Scan(&current)
	return err == nil && current
}

type chiefIntentDriftScope struct {
	taskID, repo string
	planRev      int
	rows         []Criteria
}

// Use the latest presented revision. For A2, that revision must still have
// the exact pending request. Only persisted paths and required checks leave SQL.
const chiefIntentDriftScopeSQL = `
SELECT i.task_id::text, i.repo, p.plan_rev, pp.part,
       CASE WHEN ds.paths IS NULL THEN '[]'::jsonb
            WHEN octet_length(ds.paths::text) <= 8192 THEN ds.paths END,
       CASE WHEN octet_length(pp.required_checks::text) <= 8192 THEN pp.required_checks END
FROM item i
JOIN task t ON t.id = i.task_id
JOIN current_plan p ON p.task_id = i.task_id
JOIN plan_part pp ON (pp.task_id, pp.plan_rev) = (p.task_id, p.plan_rev)
LEFT JOIN desk_scope ds ON (ds.task_id, ds.plan_rev, ds.part) = (pp.task_id, pp.plan_rev, pp.part)
  AND pp.target_branches ? i.repo
WHERE i.number = $1 AND i.repo <> '' AND t.kind = 'work' AND t.closed_status IS NULL
  AND ($2::bigint = 0 OR (p.request_id = $2 AND p.verdict IS NULL))
ORDER BY length(pp.part), pp.part
LIMIT $3`

func (e *ChiefEngine) loadChiefIntentDriftScope(ctx context.Context, target chiefIntentDriftTarget) (chiefIntentDriftScope, bool) {
	rows, err := e.app.DB.Query(ctx, chiefIntentDriftScopeSQL, target.taskNumber, target.requestID, maxChiefIntentPlanParts+1)
	if err != nil {
		return chiefIntentDriftScope{}, false
	}
	defer rows.Close()
	var scope chiefIntentDriftScope
	hasPaths := false
	for rows.Next() {
		var part string
		var pathsJSON []byte
		var c Criteria
		if err := rows.Scan(&scope.taskID, &scope.repo, &scope.planRev, &part, &pathsJSON, &c.RequiredChecks); err != nil {
			return chiefIntentDriftScope{}, false
		}
		if len(scope.rows) == maxChiefIntentPlanParts || part != "R"+strconv.Itoa(len(scope.rows)+1) {
			return chiefIntentDriftScope{}, false
		}
		if c.RequiredChecks == nil || json.Unmarshal(pathsJSON, &c.Paths) != nil {
			return chiefIntentDriftScope{}, false
		}
		hasPaths = hasPaths || len(c.Paths) > 0
		scope.rows = append(scope.rows, c)
	}
	return scope, rows.Err() == nil && hasPaths
}
