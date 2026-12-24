package coordination

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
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
	q := dbgen.New(e.app.DB)
	scope, ok := loadChiefIntentDriftScope(ctx, q, target)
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
	if len(eval.Advisories) == 0 || !chiefIntentScopeCurrent(ctx, q, scope, target.requestID) {
		return nil
	}
	var out []coordinator.ChiefIntentDriftAdvisory
	for _, a := range eval.Advisories {
		out = append(out, coordinator.ChiefIntentDriftAdvisory{
			TaskKey: target.taskKey, PlanVersion: int(scope.planRev), RequestID: target.requestID, IntakeJobID: target.intakeID,
			Code: a.Code, Part: a.Part, Path: a.Path, Components: a.Components, Candidates: a.Candidates, Factors: a.Factors,
			Score: a.Score, SampleTasks: a.SampleTasks, AffectedTasks: a.AffectedTasks, TotalSamples: a.TotalSamples,
			RevisionTasks: a.RevisionTasks, ResultReworkTasks: a.ResultReworkTasks, EvalFailureTasks: a.EvalFailureTasks,
			EvalFailureTotal: a.EvalFailureTotal, FrictionTasks: a.FrictionTasks,
		})
	}
	return out
}

func chiefIntentScopeCurrent(ctx context.Context, q *dbgen.Queries, scope chiefIntentDriftScope, requestID int64) bool {
	// The history read can overlap a decision, replanning, or task closure.
	current, err := q.CoordinatorChiefIsIntentDriftScopeCurrent(ctx, dbgen.CoordinatorChiefIsIntentDriftScopeCurrentParams{
		TaskID: scope.taskID, PlanRev: scope.planRev, RequestID: requestID,
	})
	return err == nil && current
}

type chiefIntentDriftScope struct {
	taskID, repo string
	planRev      int32
	rows         []Criteria
}

func loadChiefIntentDriftScope(ctx context.Context, q *dbgen.Queries, target chiefIntentDriftTarget) (chiefIntentDriftScope, bool) {
	rows, err := q.CoordinatorChiefListIntentDriftScope(ctx, dbgen.CoordinatorChiefListIntentDriftScopeParams{
		TaskNumber: target.taskNumber, RequestID: target.requestID, RowLimit: maxChiefIntentPlanParts + 1,
	})
	if err != nil || len(rows) == 0 || len(rows) > maxChiefIntentPlanParts {
		return chiefIntentDriftScope{}, false
	}
	scope := chiefIntentDriftScope{taskID: rows[0].TaskID, repo: rows[0].Repo, planRev: rows[0].PlanRev}
	hasPaths := false
	for i, row := range rows {
		if row.Part != "R"+strconv.Itoa(i+1) {
			return chiefIntentDriftScope{}, false
		}
		c := Criteria{RequiredChecks: row.RequiredChecks}
		if c.RequiredChecks == nil || json.Unmarshal(row.Paths, &c.Paths) != nil {
			return chiefIntentDriftScope{}, false
		}
		hasPaths = hasPaths || len(c.Paths) > 0
		scope.rows = append(scope.rows, c)
	}
	return scope, hasPaths
}
