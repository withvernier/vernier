package coordination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/riskpath"
)

const (
	attentionMaxDeliveryAttempts = 5
	attentionRetryBaseSeconds    = 5
	attentionRetryCardKind       = "task_attention_retry"
)

type AttentionDeliveryFailure string

const (
	AttentionDeliveryFailed   AttentionDeliveryFailure = "delivery_failed"
	AttentionWorkerStopped    AttentionDeliveryFailure = "worker_stopped"
	AttentionDeliveryRefused  AttentionDeliveryFailure = "delivery_refused"
	attentionRecoveryDeclined AttentionDeliveryFailure = "recovery_declined"
	attentionRecoveryExpired  AttentionDeliveryFailure = "recovery_expired"
)

// AttentionRetryScope identifies the exact run a scheduler can recover.
type AttentionRetryScope struct {
	ProjectID     string `json:"project_id"`
	TaskID        string `json:"task_id"`
	PartKey       string `json:"part_key"`
	PlanRev       int32  `json:"plan_rev"`
	TaskRev       int64  `json:"task_rev"`
	OriginalRunID int64  `json:"original_run_id"`
}

type attentionRecoveryAction struct {
	AttentionRetryScope
	Kind        string                   `json:"kind"`
	AttentionID int64                    `json:"attention_id"`
	Attempt     int32                    `json:"attempt"`
	Reason      AttentionDeliveryFailure `json:"reason"`
}

// RecordAttentionDeliveryFailure handles one worker assignment. The assigned
// run and attempt number fence duplicate callbacks and late worker results.
// The caller obtains both from the delivery it handled.
func (c *Engine) RecordAttentionDeliveryFailure(ctx context.Context, taskID string, attentionID, runID int64, attempt int32, reason AttentionDeliveryFailure) error {
	switch reason {
	case AttentionDeliveryFailed, AttentionWorkerStopped, AttentionDeliveryRefused:
	default:
		return fmt.Errorf("unknown Task Attention delivery failure %q", reason)
	}
	return c.attentionRetryTransaction(ctx, taskID, func(tx pgx.Tx, projectID, taskKey string, taskRev int64) (StreamEvent, error) {
		q := dbgen.New(tx)
		row, err := q.LockAttentionForDeliveryFailure(ctx, dbgen.LockAttentionForDeliveryFailureParams{
			ProjectID:     projectID,
			TaskID:        taskID,
			ID:            attentionID,
			AssignedRunID: &runID,
			AttemptCount:  attempt,
			Reason:        string(reason),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return StreamEvent{}, nil
		}
		if err != nil {
			return StreamEvent{}, err
		}
		if reason != AttentionDeliveryRefused && attempt < attentionMaxDeliveryAttempts {
			delay := int64(attentionRetryBaseSeconds) << (attempt - 1)
			outcomeKind := string(reason)
			err := q.DeferTaskAttentionDelivery(ctx, dbgen.DeferTaskAttentionDeliveryParams{
				OutcomeKind:  &outcomeKind,
				DelaySeconds: delay,
				ID:           attentionID,
			})
			return StreamEvent{}, err
		}

		action := attentionRecoveryAction{
			AttentionRetryScope: AttentionRetryScope{
				ProjectID: projectID, TaskID: taskID, PartKey: row.Part, PlanRev: row.PlanRev, TaskRev: taskRev, OriginalRunID: runID,
			},
			Kind: attentionRetryCardKind, AttentionID: attentionID, Attempt: attempt, Reason: reason,
		}
		if reason != AttentionDeliveryRefused {
			if err := checkAttentionRetryRun(ctx, tx, action.AttentionRetryScope); err == nil {
				return retryAttentionCard(ctx, tx, c.app.Project, taskKey, action, true)
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return StreamEvent{}, err
			}
		}
		return retryAttentionCard(ctx, tx, c.app.Project, taskKey, action, false)
	})
}

// ResolveAttentionRetry applies an existing operator card decision. Repeated
// reads of an accepted decision return the originally issued grant ID.
func (c *Engine) ResolveAttentionRetry(ctx context.Context, taskID string, attentionID int64) (int64, error) {
	var grantID int64
	err := c.attentionRetryTransaction(ctx, taskID, func(tx pgx.Tx, projectID, taskKey string, taskRev int64) (StreamEvent, error) {
		q := dbgen.New(tx)
		row, err := q.LockAttentionForRetryResolve(ctx, dbgen.LockAttentionForRetryResolveParams{
			ProjectID: projectID,
			TaskID:    taskID,
			ID:        attentionID,
		})
		if err != nil {
			return StreamEvent{}, err
		}
		if row.ActionCardID == nil {
			return StreamEvent{}, pgx.ErrNoRows
		}
		cardID := *row.ActionCardID
		if row.Status == "completed" {
			grantID, err = q.GetAttentionRetryGrantByCard(ctx, cardID)
			return StreamEvent{}, err
		}
		if row.Status != "waiting_approval" {
			return StreamEvent{}, pgx.ErrNoRows
		}
		card, err := q.LockAttentionEscalationCard(ctx, dbgen.LockAttentionEscalationCardParams{
			ID:   cardID,
			Kind: coordinator.CardKindEscalationA3,
		})
		if err != nil {
			return StreamEvent{}, err
		}
		if card.Status == coordinator.CardStatusPending && card.CardLive {
			return StreamEvent{}, nil
		}
		scope := AttentionRetryScope{ProjectID: projectID, TaskID: taskID, PartKey: row.Part, PlanRev: row.PlanRev, TaskRev: taskRev, OriginalRunID: row.RunID}
		var action attentionRecoveryAction
		if card.Status == coordinator.CardStatusAccepted && card.CardLive && json.Unmarshal(card.ProposedAction, &action) == nil &&
			action.Kind == attentionRetryCardKind && action.AttentionID == attentionID && action.AttentionRetryScope == scope &&
			action.Attempt == row.AttemptCount && row.AttemptCount >= attentionMaxDeliveryAttempts &&
			(action.Reason == AttentionWorkerStopped || action.Reason == AttentionDeliveryFailed) {
			grantID, err = issueAttentionRetryGrant(ctx, tx, action, cardID, card.DecidedBy)
			if !errors.Is(err, pgx.ErrNoRows) {
				return StreamEvent{}, err
			}
		}
		if card.Status == coordinator.CardStatusPending {
			if _, err := q.CoordinatorCardMarkExpired(ctx, cardID); err != nil {
				return StreamEvent{}, err
			}
		}
		fallback := attentionRecoveryAction{AttentionRetryScope: scope, AttentionID: attentionID, Attempt: row.AttemptCount}
		switch {
		case card.Status == coordinator.CardStatusRejected:
			fallback.Reason = attentionRecoveryDeclined
		case !card.CardLive || card.Status == coordinator.CardStatusExpired:
			fallback.Reason = attentionRecoveryExpired
		}
		return retryAttentionCard(ctx, tx, c.app.Project, taskKey, fallback, false)
	})
	if err != nil {
		return 0, err
	}
	return grantID, nil
}

func (c *Engine) attentionRetryTransaction(ctx context.Context, taskID string, fn func(pgx.Tx, string, string, int64) (StreamEvent, error)) error {
	var event StreamEvent
	err := pgx.BeginFunc(ctx, c.app.DB, func(tx pgx.Tx) error {
		project, err := dbgen.New(tx).GetProjectIdentity(ctx, c.app.Project)
		if err != nil {
			return err
		}
		number, taskRev, err := lockAttentionRetryTask(ctx, tx, taskID)
		if err != nil {
			return err
		}
		taskKey := riskpath.FormatTaskKey(effectiveTaskPrefix(c.app), number)
		event, err = fn(tx, project.ProjectID, taskKey, taskRev)
		return err
	})
	if err == nil && event.Kind != "" {
		c.app.PublishEvent(event)
	}
	return err
}

func lockAttentionRetryTask(ctx context.Context, tx pgx.Tx, taskID string) (number, taskRev int64, err error) {
	row, err := dbgen.New(tx).LockAttentionRetryTask(ctx, taskID)
	if err != nil {
		return 0, 0, err
	}
	if row.Number != nil {
		number = int64(*row.Number)
	}
	return number, row.TaskRev, nil
}

func checkAttentionRetryRun(ctx context.Context, tx pgx.Tx, s AttentionRetryScope) error {
	_, err := dbgen.New(tx).CheckAttentionRetryRun(ctx, dbgen.CheckAttentionRetryRunParams{
		ID:       s.OriginalRunID,
		TaskID:   s.TaskID,
		TaskID_2: strconv.FormatInt(int64(s.PlanRev), 10),
		TaskID_3: s.PartKey,
	})
	return err
}

func retryAttentionCard(ctx context.Context, tx pgx.Tx, projectKey, taskKey string, action attentionRecoveryAction, recovery bool) (StreamEvent, error) {
	q := dbgen.New(tx)
	claim := attentionClaim{taskID: action.TaskID, ids: []int64{action.AttentionID}}
	sources, err := loadAttentionSources(ctx, tx, action.ProjectID, claim, false)
	if err != nil {
		return StreamEvent{}, err
	}
	refs := make([]string, 0, len(sources))
	for _, source := range sources {
		refs = append(refs, source.URI)
	}
	rationale, err := json.Marshal(refs)
	if err != nil {
		return StreamEvent{}, err
	}
	status, kind := "escalated", "operator_escalation"
	title := "Task Attention delivery needs a decision"
	summary := "Review the task thread and decide how to follow up."
	switch action.Reason {
	case AttentionDeliveryRefused:
		summary = "The worker declined delivery. Review the task thread and decide how to follow up."
	case attentionRecoveryDeclined:
		summary = "The operator declined a recovery attempt. Review the task thread and decide how to follow up."
	case attentionRecoveryExpired:
		summary = "The recovery approval window expired. Review the task thread and decide how to follow up."
	}
	payload := json.RawMessage(`{}`)
	var deadline *time.Time
	if recovery && len(sources) > 0 {
		status, kind = "waiting_approval", "retry_approval"
		title = "Approve one Task Attention recovery attempt"
		summary = "Automatic delivery attempts are exhausted. Approve one attempt on the existing part or decline recovery."
		payload, err = json.Marshal(action)
		if err != nil {
			return StreamEvent{}, err
		}
		d, err := q.GetAttentionRetryDeadline(ctx)
		if err != nil {
			return StreamEvent{}, err
		}
		deadline = &d
	}
	rev, err := q.BumpDeskRev(ctx)
	if err != nil {
		return StreamEvent{}, err
	}
	key := fmt.Sprintf("task_attention_retry:%s:%d:%s", action.ProjectID, action.AttentionID, kind)
	digest := fmt.Sprintf("%s:%d:%d:%d", key, action.TaskRev, action.OriginalRunID, action.Attempt)
	turnID, err := insertAttentionServiceTurn(ctx, tx, projectKey, key, digest, rev)
	if err != nil {
		return StreamEvent{}, err
	}
	card, err := q.CoordinatorCardInsert(ctx, dbgen.CoordinatorCardInsertParams{
		TurnID: turnID, Kind: coordinator.CardKindEscalationA3, Priority: 2, RiskLevel: coordinator.RiskLow,
		Confidentiality: coordinator.IntakeConfidentialityPrivate, DedupeKey: key, StateDigest: digest,
		TaskKey: taskKey, PartKey: action.PartKey, Title: title, Summary: summary, Rationale: rationale,
		ProposedAction: payload, ExpiresAt: deadline,
	})
	if err != nil {
		return StreamEvent{}, err
	}
	ref := fmt.Sprintf("card:%d", card.ID)
	err = q.SetTaskAttentionOutcomeCard(ctx, dbgen.SetTaskAttentionOutcomeCardParams{
		Status:       status,
		OutcomeKind:  &kind,
		OutcomeRef:   &ref,
		ActionCardID: &card.ID,
		ID:           action.AttentionID,
	})
	return StreamEvent{Rev: rev, Kind: "coordinator_card", Task: taskKey, Request: card.ID, Private: true}, err
}

func issueAttentionRetryGrant(ctx context.Context, tx pgx.Tx, a attentionRecoveryAction, cardID int64, actor string) (int64, error) {
	if err := checkAttentionRetryRun(ctx, tx, a.AttentionRetryScope); err != nil {
		return 0, err
	}
	sources, err := loadAttentionSources(ctx, tx, a.ProjectID, attentionClaim{taskID: a.TaskID, ids: []int64{a.AttentionID}}, false)
	if err != nil {
		return 0, err
	}
	if len(sources) == 0 {
		return 0, pgx.ErrNoRows
	}
	return dbgen.New(tx).IssueAttentionRetryGrant(ctx, dbgen.IssueAttentionRetryGrantParams{
		AttentionID:    a.AttentionID,
		ProjectID:      a.ProjectID,
		TaskID:         a.TaskID,
		PartKey:        a.PartKey,
		PlanRev:        a.PlanRev,
		TaskRev:        a.TaskRev,
		OriginalRunID:  a.OriginalRunID,
		Attempt:        a.Attempt,
		MaxAttempts:    attentionMaxDeliveryAttempts,
		GrantedByActor: actor,
		Reason:         string(a.Reason),
		ActionCardID:   cardID,
	})
}

// ConsumeAttentionRetryGrant is called after the scheduler's admission gates
// and before inserting the new run. Both writes belong to the same transaction.
// ErrNoRows means the grant cannot be used for this admission, including replay.
func ConsumeAttentionRetryGrant(ctx context.Context, tx pgx.Tx, grantID int64, scope AttentionRetryScope) error {
	_, taskRev, err := lockAttentionRetryTask(ctx, tx, scope.TaskID)
	if err != nil {
		return err
	}
	if taskRev != scope.TaskRev {
		return pgx.ErrNoRows
	}
	if err := checkAttentionRetryRun(ctx, tx, scope); err != nil {
		return err
	}
	_, err = dbgen.New(tx).ConsumeAttentionRetryGrant(ctx, dbgen.ConsumeAttentionRetryGrantParams{
		ID:          grantID,
		ProjectID:   scope.ProjectID,
		ProjectID_2: scope.TaskID,
		ProjectID_3: scope.PartKey,
		ProjectID_4: strconv.FormatInt(int64(scope.PlanRev), 10),
		ProjectID_5: strconv.FormatInt(scope.TaskRev, 10),
		ProjectID_6: strconv.FormatInt(scope.OriginalRunID, 10),
	})
	return err
}
