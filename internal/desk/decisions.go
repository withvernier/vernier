package desk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

const maxBatchDecisions = 24

type PartDecision struct {
	ID           int64              `json:"id"`
	Task         string             `json:"task,omitempty" required:"false"`
	Verdict      string             `json:"verdict"`
	Reason       string             `json:"reason,omitempty"`
	Publish      bool               `json:"publish,omitempty" required:"false"`
	DiffComments []DiffCommentInput `json:"diff_comments,omitempty" required:"false"`
}

type decideBatchRequest struct {
	CommandID string         `json:"command_id,omitempty" required:"false"`
	Rev       int64          `json:"rev" required:"false"`
	Publish   bool           `json:"publish,omitempty" required:"false"`
	Issue     string         `json:"issue,omitempty" required:"false"`
	JiraBody  string         `json:"jira_body,omitempty" required:"false"`
	Decisions []PartDecision `json:"decisions" required:"false"`
}

type decideBatchResponse struct {
	Rev      int64    `json:"rev"`
	Decided  int      `json:"decided"`
	Approved int      `json:"approved"`
	Returned int      `json:"returned"`
	Tasks    []string `json:"tasks"`
}

func (w work) decideParts(c Command) ([]string, error) {
	if c.Task == "" {
		return w.decideBatch(c)
	}
	if len(c.Decisions) == 0 || len(c.Decisions) > maxBatchDecisions {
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
			Verdict:      d.Verdict,
			Reason:       reason,
			DiffComments: diffComments,
		})
	}

	// Each inbox row has a unique ID, so repeated IDs also fail the count check.
	eligible, err := dbgen.New(w.Tx).DecisionsCountEligibleParts(w.Context, dbgen.DecisionsCountEligiblePartsParams{
		TaskID:     c.Task,
		RequestIds: ids,
	})
	if err != nil {
		return nil, err
	}
	if eligible != int64(len(ids)) {
		return nil, stale
	}
	var approved []int64
	for _, d := range cleaned {
		if err := w.decide(d.ID, d.Verdict, d.Reason); err != nil {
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

type batchSnapshot struct {
	Tasks   []batchSnapshotTask   `json:"tasks"`
	Letters []batchSnapshotLetter `json:"letters"`
}

type batchSnapshotTask struct {
	ID           string                `json:"id"`
	Repo         string                `json:"repo"`
	ClosedStatus string                `json:"closed_status"`
	Parts        []batchSnapshotPart   `json:"parts"`
	History      []batchSnapshotReview `json:"history"`
}

type batchSnapshotPart struct {
	Key      string                 `json:"key"`
	State    string                 `json:"state"`
	Request  int64                  `json:"request"`
	Critical *batchSnapshotCritical `json:"critical"`
}

type batchSnapshotCritical struct {
	Letter int64  `json:"letter"`
	Status string `json:"status"`
}

type batchSnapshotReview struct {
	ID          int64           `json:"id"`
	Key         string          `json:"key"`
	Decision    string          `json:"decision"`
	Publication json.RawMessage `json:"publication"`
}

type batchSnapshotLetter struct {
	ID       int64           `json:"id"`
	Critical json.RawMessage `json:"critical"`
}

type batchReviewCandidate struct {
	task                batchSnapshotTask
	part                batchSnapshotPart
	review              *batchSnapshotReview
	taskHasOpenCritical bool
}

func validateBatchCommandItems(c Command) ([]PartDecision, error) {
	if len(c.Decisions) == 0 || len(c.Decisions) > maxBatchDecisions {
		return nil, problem("Выберите от 1 до 24 результатов для пакетного решения")
	}
	if c.Publish || c.Issue != "" || c.JiraBody != "" {
		return nil, problem("Публикацию в Jira нужно подтвердить отдельно")
	}
	if c.SHA != "" || c.Branch != "" || c.Repo != "" {
		return nil, problem("Слияние в Git выполняется отдельным действием")
	}
	seen := make(map[int64]struct{}, len(c.Decisions))
	cleaned := make([]PartDecision, 0, len(c.Decisions))
	for _, d := range c.Decisions {
		if d.Publish {
			return nil, problem("Публикацию в Jira нужно подтвердить отдельно")
		}
		if d.ID <= 0 || (d.Verdict != "approve" && d.Verdict != "return") {
			return nil, problem("Проверьте решение по каждой части")
		}
		if _, dup := seen[d.ID]; dup {
			return nil, stale
		}
		seen[d.ID] = struct{}{}
		if d.Verdict != "return" && len(d.DiffComments) > 0 {
			return nil, problem("Построчные комментарии к diff указываются только при возврате результата")
		}
		reason := ""
		if d.Verdict == "return" {
			reason = strings.TrimSpace(d.Reason)
			if reason == "" && len(d.DiffComments) == 0 {
				return nil, problem("Укажите, что доработать")
			}
		}
		cleaned = append(cleaned, PartDecision{
			ID:           d.ID,
			Task:         strings.TrimSpace(d.Task),
			Verdict:      d.Verdict,
			Reason:       reason,
			DiffComments: d.DiffComments,
		})
	}
	return cleaned, nil
}

func indexBatchCandidates(snap batchSnapshot) (map[int64]batchReviewCandidate, map[int64]bool) {
	criticalLetters := make(map[int64]bool)
	for _, l := range snap.Letters {
		if len(l.Critical) > 0 && string(l.Critical) != "null" {
			criticalLetters[l.ID] = true
		}
	}
	candidates := make(map[int64]batchReviewCandidate)
	for _, t := range snap.Tasks {
		taskHasOpenCritical := false
		for _, p := range t.Parts {
			if p.Critical != nil && (p.Critical.Status == "pending" || p.Critical.Status == "unauthorized") {
				taskHasOpenCritical = true
				break
			}
		}
		reviewByID := make(map[int64]*batchSnapshotReview, len(t.History))
		for i := range t.History {
			reviewByID[t.History[i].ID] = &t.History[i]
		}
		for _, p := range t.Parts {
			if p.Request <= 0 {
				continue
			}
			candidates[p.Request] = batchReviewCandidate{
				task:                t,
				part:                p,
				review:              reviewByID[p.Request],
				taskHasOpenCritical: taskHasOpenCritical,
			}
		}
	}
	return candidates, criticalLetters
}

// decideBatch atomically applies decisions across multiple tasks inside one locked transaction.
// Fail-closed: rejects the entire batch if any element involves critical_l3, Jira publication,
// RiskHigh, unknown risk source, or a stale/obsolete request_id.
func (w work) decideBatch(c Command) ([]string, error) {
	cleaned, err := validateBatchCommandItems(c)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if err := w.QueryRow(w.Context, stateQuery).Scan(&raw); err != nil {
		return nil, err
	}
	var snap batchSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, err
	}
	risks := computeRisksWithPolicy(raw, w.app.loadActivePolicy())
	candidates, criticalLetters := indexBatchCandidates(snap)

	q := dbgen.New(w.Tx)
	byTask := make(map[string][]int64)
	for _, d := range cleaned {
		if criticalLetters[d.ID] {
			return nil, problem("Критическое изменение L3 нельзя принять в пакете")
		}
		cand, ok := candidates[d.ID]
		if !ok || cand.task.ClosedStatus != "" || cand.part.State != "review" {
			return nil, stale
		}
		if cand.review == nil || cand.review.Key != cand.part.Key || cand.review.Decision != "" {
			return nil, stale
		}
		if d.Task != "" && d.Task != cand.task.ID {
			return nil, stale
		}
		if len(cand.review.Publication) > 0 && string(cand.review.Publication) != "null" {
			return nil, problem("Публикацию в Jira нужно подтвердить отдельно")
		}
		if cand.part.Critical != nil || cand.taskHasOpenCritical {
			return nil, problem("Элемент с критическим изменением L3 нельзя принять в пакете")
		}
		gateStatus, gateErr := q.CriticalGetGateStatus(w.Context, dbgen.CriticalGetGateStatusParams{
			TaskID: cand.task.ID,
			Part:   cand.part.Key,
		})
		if gateErr != nil && !errors.Is(gateErr, pgx.ErrNoRows) {
			return nil, gateErr
		}
		if gateErr == nil && gateStatus != "" {
			return nil, problem("Элемент с критическим изменением L3 нельзя принять в пакете")
		}
		if err := validateBatchItemRisk(cand.task.Repo, d.ID, risks); err != nil {
			return nil, err
		}
		byTask[cand.task.ID] = append(byTask[cand.task.ID], d.ID)
	}

	taskIDs := make([]string, 0, len(byTask))
	for taskID := range byTask {
		taskIDs = append(taskIDs, taskID)
	}
	slices.Sort(taskIDs)
	for _, taskID := range taskIDs {
		reqIDs := byTask[taskID]
		eligible, err := q.DecisionsCountEligibleParts(w.Context, dbgen.DecisionsCountEligiblePartsParams{
			TaskID:     taskID,
			RequestIds: reqIDs,
		})
		if err != nil {
			return nil, err
		}
		if eligible != int64(len(reqIDs)) {
			return nil, stale
		}
	}

	var approved []int64
	for _, d := range cleaned {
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
		if err := w.decide(d.ID, d.Verdict, reason); err != nil {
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

func validateBatchItemRisk(repo string, requestID int64, risks map[string]RiskProfile) error {
	profile, hasRisk := risks["review:"+strconv.FormatInt(requestID, 10)]
	if hasRisk {
		if profile.Tier == RiskHigh {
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

func (a *App) resolveBatchDecisionTaskIDs(ctx context.Context, decisions []PartDecision) []string {
	if len(decisions) == 0 {
		return nil
	}
	q := dbgen.New(a.db)
	seen := make(map[string]struct{}, len(decisions))
	out := make([]string, 0, len(decisions))
	add := func(id string) {
		id = strings.TrimSpace(id)
		if !uuidPattern.MatchString(id) {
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

func (a *App) executeDecideBatch(ctx context.Context, input decideBatchRequest) (decideBatchResponse, error) {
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
	preLockTasks := a.resolveBatchDecisionTaskIDs(ctx, input.Decisions)
	var resp decideBatchResponse
	err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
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
		tasks, err := (work{ctx, tx, a}).decideBatch(cmd)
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
		resp = decideBatchResponse{
			Rev:      nextRev,
			Decided:  len(input.Decisions),
			Approved: approved,
			Returned: returned,
			Tasks:    tasks,
		}
		return nil
	})
	if err == nil {
		a.publishEvent(StreamEvent{Rev: resp.Rev, Kind: "decision"})
		a.triggerMergePrewarm("decide_batch", "")
	}
	return resp, err
}
