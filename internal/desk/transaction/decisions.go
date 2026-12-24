package transaction

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/core/action"
	"vernier/internal/desk/core/review"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/desk/reviewpolicy"
)

type PartDecision = action.PartDecision

type DecideBatchRequest struct {
	CommandID string         `json:"command_id,omitempty" required:"false"`
	Rev       int64          `json:"rev" required:"false"`
	Publish   bool           `json:"publish,omitempty" required:"false"`
	Issue     string         `json:"issue,omitempty" required:"false"`
	JiraBody  string         `json:"jira_body,omitempty" required:"false"`
	Decisions []PartDecision `json:"decisions" required:"false"`
}

type DecideBatchResponse struct {
	Rev      int64    `json:"rev"`
	Decided  int      `json:"decided"`
	Approved int      `json:"approved"`
	Returned int      `json:"returned"`
	Tasks    []string `json:"tasks"`
}

// The single-review path has already validated its revision, including the
// compatibility rule for revisions changed by unrelated tasks.
func (w Work) decideWithOrigin(requestID int64, verdict, reason string) error {
	var isPlan bool
	if err := w.Tx.QueryRow(w.Context, "SELECT part IS NULL FROM review_request WHERE id = $1", requestID).Scan(&isPlan); err != nil {
		return err
	}
	kind := ActionResultReview
	if isPlan {
		kind = ActionPlanReview
	}
	rev, err := dbgen.New(w.Tx).GetDeskRev(w.Context)
	if err != nil {
		return err
	}
	bound, err := AuthorizeAndLockAction(w.Context, w.Tx, ActionRequest{
		Kind: kind, Rev: rev, RequestID: requestID, Verdict: verdict,
	}, w.actionPrincipal())
	if err != nil {
		return decisionActionError(err)
	}
	return w.recordReviewDecision(bound, reason)
}

func (w Work) recordReviewDecision(bound ExecutionContext, reason string) error {
	if bound.Verdict == "return" && strings.TrimSpace(reason) == "" {
		return problem("Укажите, что доработать")
	}
	if err := dbgen.New(w.Tx).WorkInsertDecision(w.Context, dbgen.WorkInsertDecisionParams{
		RequestID: bound.RequestID, Verdict: bound.Verdict, Reason: &reason, ActorID: bound.ActorID,
	}); err != nil {
		return err
	}
	_, err := w.Tx.Exec(w.Context,
		"INSERT INTO decision_origin (request_id, origin) VALUES ($1, $2)",
		bound.RequestID, bound.DecisionOrigin,
	)
	return err
}

func (w Work) decideParts(c Command) ([]string, error) {
	if c.Task == "" {
		return w.decideBatch(c)
	}
	if len(c.Decisions) == 0 || len(c.Decisions) > review.MaxBatchDecisions {
		return nil, problem("Выберите результаты одной задачи")
	}
	if c.Publish || c.Issue != "" || c.JiraBody != "" {
		return nil, problem("Публикацию в Jira нужно подтвердить отдельно")
	}
	if c.SHA != "" || c.Branch != "" || c.Repo != "" {
		return nil, problem("Слияние в Git выполняется отдельным действием")
	}
	ids := make([]int64, 0, len(c.Decisions))
	cleaned := make([]PartDecision, 0, len(c.Decisions))
	for _, d := range c.Decisions {
		if d.Publish {
			return nil, problem("Публикацию в Jira нужно подтвердить отдельно")
		}
		if d.Task != "" && d.Task != c.Task {
			return nil, stale
		}
		if d.ID <= 0 || (d.Verdict != "approve" && d.Verdict != "return") {
			return nil, problem("Проверьте решение по каждой части")
		}
		reason := ""
		var diffComments []DiffCommentInput
		if d.Verdict != "return" && len(d.DiffComments) > 0 {
			return nil, problem("Построчные комментарии к diff указываются только при возврате результата")
		}
		if d.Verdict == "return" {
			reason = strings.TrimSpace(d.Reason)
			if len(d.DiffComments) > 0 {
				fallbackSHA, shaErr := w.reviewFallbackCommitSHA(d.ID)
				if shaErr != nil {
					return nil, shaErr
				}
				var normErr error
				diffComments, normErr = normalizeDiffComments(w.Context, d.DiffComments, fallbackSHA)
				if normErr != nil {
					return nil, normErr
				}
				if reason == "" {
					reason = formatDiffCommentsSummary(diffComments)
				}
			}
			if reason == "" {
				return nil, problem("Укажите, что доработать")
			}
		}
		ids = append(ids, d.ID)
		cleaned = append(cleaned, PartDecision{
			ID:           d.ID,
			Task:         c.Task,
			Verdict:      d.Verdict,
			Reason:       reason,
			DiffComments: diffComments,
		})
	}

	bindings, err := w.authorizeResultDecisions(c.Rev, cleaned)
	if err != nil {
		return nil, err
	}
	// Preserve the separate publication restriction and reject duplicate IDs.
	eligible, err := w.countEligibleOpenParts(c.Task, ids)
	if err != nil {
		return nil, err
	}
	if eligible != int64(len(ids)) {
		return nil, stale
	}
	var approved []int64
	for i, d := range cleaned {
		if err := w.recordReviewDecision(bindings[i], d.Reason); err != nil {
			return nil, err
		}
		if err := w.saveDiffComments(d.ID, d.DiffComments, c.Sender); err != nil {
			return nil, err
		}
		if d.Verdict == "approve" {
			approved = append(approved, d.ID)
		}
	}
	if err := w.afterApproveBatch(approved); err != nil {
		return nil, err
	}
	return []string{c.Task}, nil
}

func (w Work) authorizeResultDecisions(rev int64, decisions []PartDecision) ([]ExecutionContext, error) {
	principal := w.actionPrincipal()
	bindings := make([]ExecutionContext, 0, len(decisions))
	for _, d := range decisions {
		bound, err := AuthorizeAndLockAction(w.Context, w.Tx, ActionRequest{
			Kind: ActionResultReview, Rev: rev, RequestID: d.ID, TaskID: d.Task, Verdict: d.Verdict,
		}, principal)
		if err != nil {
			return nil, decisionActionError(err)
		}
		bindings = append(bindings, bound)
	}
	return bindings, nil
}

// decideBatch atomically applies decisions across multiple tasks inside one locked transaction.
// Fail-closed: rejects the entire batch if any element involves critical_l3, Jira publication,
// RiskHigh, unknown risk source, or a stale/obsolete request_id.
func (w Work) decideBatch(c Command) ([]string, error) {
	cleaned, err := review.PrepareBatch(c)
	if err != nil {
		return nil, err
	}
	q := dbgen.New(w.Tx)
	reqIDs := make([]int64, 0, len(cleaned))
	for _, d := range cleaned {
		reqIDs = append(reqIDs, d.ID)
	}
	raw, err := w.openBatchSnapshot(reqIDs)
	if err != nil {
		return nil, err
	}
	batch, err := review.ParseBatch(raw)
	if err != nil {
		return nil, err
	}
	risks := reviewpolicy.ComputeRisksWithPolicy(raw, w.Services.LoadActivePolicy())

	byTask := make(map[string]struct{})
	for i, d := range cleaned {
		target, err := batch.Target(d)
		if err != nil {
			return nil, err
		}
		gateStatus, gateErr := q.CriticalGetGateStatus(w.Context, dbgen.CriticalGetGateStatusParams{
			TaskID: target.TaskID,
			Part:   target.Part,
		})
		if gateErr != nil && !errors.Is(gateErr, pgx.ErrNoRows) {
			return nil, gateErr
		}
		if gateErr == nil && gateStatus != "" {
			return nil, problem("Элемент с критическим изменением A3 нельзя принять в пакете")
		}
		if err := validateBatchItemRisk(target.Repo, d.ID, risks); err != nil {
			return nil, err
		}
		byTask[target.TaskID] = struct{}{}
		cleaned[i].Task = target.TaskID
	}

	bindings, err := w.authorizeResultDecisions(c.Rev, cleaned)
	if err != nil {
		return nil, err
	}
	taskIDs := make([]string, 0, len(byTask))
	for taskID := range byTask {
		taskIDs = append(taskIDs, taskID)
	}
	slices.Sort(taskIDs)

	var approved []int64
	for i, d := range cleaned {
		reason := d.Reason
		var diffComments []DiffCommentInput
		if d.Verdict == "return" && len(d.DiffComments) > 0 {
			fallbackSHA, shaErr := w.reviewFallbackCommitSHA(d.ID)
			if shaErr != nil {
				return nil, shaErr
			}
			var normErr error
			diffComments, normErr = normalizeDiffComments(w.Context, d.DiffComments, fallbackSHA)
			if normErr != nil {
				return nil, normErr
			}
			if reason == "" {
				reason = formatDiffCommentsSummary(diffComments)
			}
		}
		if err := w.recordReviewDecision(bindings[i], reason); err != nil {
			return nil, err
		}
		if err := w.saveDiffComments(d.ID, diffComments, c.Sender); err != nil {
			return nil, err
		}
		if d.Verdict == "approve" {
			approved = append(approved, d.ID)
		}
	}
	if err := w.afterApproveBatch(approved); err != nil {
		return nil, err
	}
	return taskIDs, nil
}

func validateBatchItemRisk(repo string, requestID int64, risks map[string]reviewpolicy.RiskProfile) error {
	profile, hasRisk := risks["review:"+strconv.FormatInt(requestID, 10)]
	if hasRisk {
		if profile.Tier == reviewpolicy.RiskHigh {
			return problem("Элемент высокого риска (high) требует отдельного решения")
		}
		if profile.Source == "unknown" {
			return problem("Элемент с неизвестным объёмом изменений требует отдельного решения")
		}
		return nil
	}
	if repo != "" {
		return problem("Элемент без подтверждённого профиля риска требует отдельного решения")
	}
	return nil
}

func (a *Services) ResolveBatchDecisionTaskIDs(ctx context.Context, decisions []PartDecision) []string {
	if len(decisions) == 0 {
		return nil
	}
	q := dbgen.New(a.DB)
	seen := make(map[string]struct{}, len(decisions))
	out := make([]string, 0, len(decisions))
	add := func(id string) {
		id = strings.TrimSpace(id)
		if !deskkit.IsUUID(id) {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, d := range decisions {
		if d.Task != "" {
			add(d.Task)
		}
		if d.ID > 0 {
			if id, err := q.SubmitGetInboxTaskID(ctx, d.ID); err == nil {
				add(id)
			}
		}
	}
	slices.Sort(out)
	return out
}

func (a *Services) ExecuteDecideBatch(ctx context.Context, input DecideBatchRequest) (DecideBatchResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := Command{
		Action:    "decide_batch",
		Rev:       input.Rev,
		Publish:   input.Publish,
		Issue:     input.Issue,
		JiraBody:  input.JiraBody,
		Decisions: input.Decisions,
	}
	preLockTasks := a.ResolveBatchDecisionTaskIDs(ctx, input.Decisions)
	var resp DecideBatchResponse
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		q := dbgen.New(tx)
		lockedTasks := make(map[string]bool, len(preLockTasks))
		for _, taskID := range preLockTasks {
			if _, err := q.LockItemRevForUpdate(ctx, taskID); err == nil {
				lockedTasks[taskID] = true
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		rev, err := q.LockDeskRevForUpdate(ctx)
		if err != nil {
			return err
		}
		if rev != cmd.Rev {
			return stale
		}
		tasks, err := (Work{ctx, tx, a}).decideBatch(cmd)
		if err != nil {
			return err
		}
		for _, taskID := range tasks {
			if !lockedTasks[taskID] {
				return stale
			}
		}
		nextRev, err := q.BumpDeskRev(ctx)
		if err != nil {
			return err
		}
		for _, taskID := range tasks {
			if _, err := q.BumpItemRev(ctx, dbgen.BumpItemRevParams{
				TaskID:    taskID,
				GlobalRev: nextRev,
			}); err != nil {
				return err
			}
		}
		approved, returned := 0, 0
		for _, d := range input.Decisions {
			if d.Verdict == "approve" {
				approved++
			} else if d.Verdict == "return" {
				returned++
			}
		}
		resp = DecideBatchResponse{
			Rev:      nextRev,
			Decided:  len(input.Decisions),
			Approved: approved,
			Returned: returned,
			Tasks:    tasks,
		}
		return nil
	})
	if err == nil {
		a.PublishEvent(StreamEvent{Rev: resp.Rev, Kind: "decision"})
		a.TriggerMergePrewarm("decide_batch", "")
	}
	return resp, err
}
